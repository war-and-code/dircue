package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestProgressProfilesAndStats(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0600)
	outDir := t.TempDir()
	stats := filepath.Join(outDir, "stats.json")
	trace := filepath.Join(outDir, "trace.out")
	block := filepath.Join(outDir, "block.out")
	mutex := filepath.Join(outDir, "mutex.out")
	out, errout, err := invoke("map", "--source", "directory", "--json", "--stats-json", stats, "--trace", trace, "--blockprofile", block, "--mutexprofile", mutex, "--progress=json", root)
	if err != nil {
		t.Fatalf("%v %s", err, errout)
	}
	if !json.Valid([]byte(out)) {
		t.Fatal("stdout is not map JSON")
	}
	lines := strings.Split(strings.TrimSpace(errout), "\n")
	if len(lines) < 2 || lines[0] != `{"event":"start","files":0,"bytes":0}` || !strings.Contains(lines[len(lines)-1], `"event":"complete"`) {
		t.Fatal(errout)
	}
	for _, line := range lines {
		if !json.Valid([]byte(line)) {
			t.Fatalf("non-JSON progress: %q", line)
		}
	}
	for _, p := range []string{stats, trace, block, mutex} {
		i, e := os.Stat(p)
		if e != nil || i.Size() == 0 {
			t.Fatalf("%s: %v", p, e)
		}
	}
	raw, _ := os.ReadFile(stats)
	if !strings.Contains(string(raw), `"object_reads"`) || !strings.Contains(string(raw), `"tasks_started"`) {
		t.Fatal(string(raw))
	}
}
func TestEnforcementFallbackAndStrict(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0600)
	out, stderr, err := invoke("map", "--source", "directory", "--json", "--enforce-limits", "--memory-limit", "64MiB", "--cpu-limit", "0.5", root)
	if err != nil || !strings.Contains(stderr, "enforcement unavailable") || !strings.Contains(out, "\"enforcement_backend\": \"gomemlimit\"") {
		t.Fatalf("%s %s %v", out, stderr, err)
	}
	_, _, err = invoke("map", "--source", "directory", "--strict-limits", "--memory-limit", "64MiB", root)
	if err == nil {
		t.Fatal("strict unexpectedly succeeded")
	}
}

func TestDiagnosticsFractionalCPUSettings(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		args          []string
		quota         float64
		value, origin string
	}{
		{[]string{"--set", "runtime.cpu=0.5"}, 0.5, "0.5", "--set"},
		{[]string{"--set", "runtime.cpu=0.5", "--cpu-limit=1.25"}, 1.25, "1.25", "--cpu-limit"},
		{[]string{"--cpu-limit=1e-300"}, 1e-300, "1e-300", "--cpu-limit"},
	} {
		out, _, err := invoke(append([]string{"map", "--source=directory", "--enforce-limits", "--json", root}, tc.args...)...)
		if err != nil {
			t.Fatal(err)
		}
		d, err := mapdoc.UnmarshalStrict([]byte(out))
		if err != nil {
			t.Fatal(err)
		}
		if r := d.ResourceEnforcement; r == nil || r.Backend != "gomaxprocs" || r.CPUs != tc.quota {
			t.Fatalf("incorrect CPU fallback: %+v", r)
		}
		var cpu, backend bool
		for _, s := range d.EffectiveSettings {
			switch s.Name {
			case "runtime.cpu":
				cpu = s.Value == tc.value && s.Origin == tc.origin
			case "runtime.enforcement_backend":
				backend = s.Value == "gomaxprocs" && s.Origin == "--enforce-limits"
			}
		}
		if !cpu || !backend {
			t.Fatalf("incorrect settings for %v", tc.args)
		}
	}
	for _, v := range []string{"NaN", "+Inf", "-0.1", "1024.01"} {
		if _, _, err := invoke("map", "settings", "--set", "runtime.cpu="+v); err == nil {
			t.Fatalf("accepted runtime.cpu=%s", v)
		}
	}
}

func TestDiagnosticsDestinationsCheckedBeforeTruncation(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "report")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--trace", path, "--blockprofile", path},
		{"--stats-json", path, "--memprofile", path},
		{"--trace", path, "--attach", "syft-json=" + path},
		{"--forest", "--cpuprofile", path},
		{"--trace="}, {"--stats-json="}, {"--progress="},
	} {
		if _, _, err := invoke(append([]string{"map", root}, args...)...); err == nil {
			t.Fatalf("accepted %v", args)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != "original" {
			t.Fatalf("%v: output overwritten, %v", args, err)
		}
	}
}

func TestDiagnosticsFailedScanReportsFailure(t *testing.T) {
	_, stderr, err := invoke("map", "--progress=json", "--source=directory", filepath.Join(t.TempDir(), "missing"))
	if err == nil || !strings.Contains(stderr, `"event":"failed"`) || strings.Contains(stderr, `"event":"complete"`) {
		t.Fatalf("%v: %s", err, stderr)
	}
}

func TestDiagnosticsTraceWriteFailure(t *testing.T) {
	w := &traceWriter{out: capabilityShortWriter{}}
	if n, err := w.Write([]byte("trace")); n != 0 || err != io.ErrShortWrite {
		t.Fatalf("short trace write: %d %v", n, err)
	}
	w.out = io.Discard
	if n, err := w.Write([]byte("trace")); n != 0 || err != io.ErrShortWrite {
		t.Fatalf("failed trace writer did not retain error: %d %v", n, err)
	}
}

func TestDiagnosticsRunScopedStats(t *testing.T) {
	runtime.GC()
	rec := newStatsRecorder()
	runtime.GC()
	rec.endScan()
	rec.endBuild()
	m := buildStatsDoc("map", "directory", &profile.Report{}, nil, rec).Measurements
	if m.GCCount == 0 || m.GCCount != rec.samples[0].Value.Uint64()-rec.gcStart || rec.gcStart == 0 || m.PeakHeapInuseBytes == 0 || m.WallTimeNs != m.Phases.ScanNs+m.Phases.BuildNs {
		t.Fatalf("unexpected measurements: %+v", m)
	}
}
