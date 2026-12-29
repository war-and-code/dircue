package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/internal/scanner"
)

func TestDiagnosticsTraceFailuresAndCleanup(t *testing.T) {
	stop, e := startTrace("")
	if e != nil {
		t.Fatal(e)
	}
	if e = stop(); e != nil {
		t.Fatal(e)
	}
	missing := filepath.Join(t.TempDir(), "missing", "trace.out")
	if _, e := startTrace(missing); e == nil {
		t.Fatal("trace accepted nonexistent parent")
	}
	p := filepath.Join(t.TempDir(), "one.trace")
	stop, e = startTrace(p)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := startTrace(filepath.Join(t.TempDir(), "two.trace")); e == nil {
		stop()
		t.Fatal("second concurrent trace accepted")
	}
	if e = stop(); e != nil {
		t.Fatal(e)
	}
	if info, e := os.Stat(p); e != nil || info.Size() == 0 {
		t.Fatalf("%v", e)
	}
}
func TestDiagnosticsProfileWriteErrorsRestoreRuntime(t *testing.T) {
	stop := startContentionProfiles("", "")
	if e := stop(); e != nil {
		t.Fatal(e)
	}
	bad := filepath.Join(t.TempDir(), "missing", "block.out")
	stop = startContentionProfiles(bad, "")
	if e := stop(); e == nil || !strings.Contains(e.Error(), "blockprofile") {
		t.Fatalf("%v", e)
	}
	bad = filepath.Join(t.TempDir(), "missing", "mutex.out")
	stop = startContentionProfiles("", bad)
	if e := stop(); e == nil || !strings.Contains(e.Error(), "mutexprofile") {
		t.Fatalf("%v", e)
	}
}

type progressCapture struct {
	bytes.Buffer
	update chan struct{}
}

func (w *progressCapture) Write(p []byte) (int, error) {
	n, e := w.Buffer.Write(p)
	if bytes.Contains(p, []byte(`"event":"update"`)) {
		select {
		case w.update <- struct{}{}:
		default:
		}
	}
	return n, e
}
func TestDiagnosticsProgressModesAndStop(t *testing.T) {
	var b bytes.Buffer
	c := &scanner.RunCounters{}
	c.FilesContentRead.Store(4)
	c.BytesRequested.Store(37)
	stop := startProgress(&b, "text", c)
	stop("complete")
	stop("complete")
	if !strings.Contains(b.String(), "start files=4 bytes=37") || !strings.Contains(b.String(), "complete files=4 bytes=37") {
		t.Fatal(b.String())
	}
	w := &progressCapture{update: make(chan struct{}, 1)}
	stop = startProgress(w, "json", c)
	select {
	case <-w.update:
	case <-time.After(5 * time.Second):
		stop("complete")
		t.Fatal("progress update timed out")
	}
	stop("complete")
	lines := strings.Split(strings.TrimSpace(w.String()), "\n")
	if len(lines) < 3 {
		t.Fatalf("expected live update: %q", w.String())
	}
	for _, line := range lines {
		var v progressEvent
		if e := json.Unmarshal([]byte(line), &v); e != nil || v.Files != 4 || v.Bytes != 37 {
			t.Fatalf("%q: %+v %v", line, v, e)
		}
	}
	startProgress(&b, "", nil)("complete")
}
func TestDiagnosticsStatsCounterAndWriteErrors(t *testing.T) {
	report := &profile.Report{Summary: profile.Summary{ScannedFiles: 7}, Warnings: []profile.Warning{{Code: "tree_size_limit"}, {Code: "file_too_large"}, {Code: "other"}}}
	rec := newStatsRecorder()
	rec.endScan()
	rec.endBuild()
	c := &scanner.RunCounters{}
	c.FilesContentRead.Store(2)
	c.BytesRequested.Store(19)
	d := buildStatsDoc("map", "directory", report, c, rec)
	if d.DeterministicCosts.FilesEnumerated != 7 || d.DeterministicCosts.FilesContentRead != 2 || d.DeterministicCosts.BytesRequested != 19 || d.DeterministicCosts.LimitHits.TreeSize != 1 || d.DeterministicCosts.LimitHits.FileBytes != 1 || d.Measurements.Phases.BuildNs < 0 {
		t.Fatalf("%+v", d)
	}
	if e := writeStatsJSON(filepath.Join(t.TempDir(), "missing", "stats"), d); e == nil {
		t.Fatal("unwritable destination accepted")
	}
	d = buildStatsDoc("", "", report, nil, newStatsRecorder())
	if d.DeterministicCosts.FilesContentRead != 0 || d.Measurements.Phases.ScanNs != 0 {
		t.Fatalf("%+v", d)
	}
}
func TestDiagnosticsFlagsRejectInvalidCombinations(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"map", "--progress=invalid", root}, {"map", "--enforce-limits", root}, {"map", "--cgroup-parent=/unused", root}, {"map", "--cpu-limit=NaN", root}, {"map", "--cpu-limit=-1", root}, {"map", "--cpu-limit=1025", root}, {"map", "--forest", "--strict-limits", "--memory-limit=64MiB", root}} {
		_, _, e := invoke(args...)
		if e == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	_, stderr, e := invoke("map", "--source=directory", "--stats", "--progress=text", root)
	if e != nil || !strings.Contains(stderr, "stats: wall=") || !strings.Contains(stderr, "progress: complete") {
		t.Fatalf("%s %v", stderr, e)
	}
}
