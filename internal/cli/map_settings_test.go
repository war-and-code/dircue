package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestMapSettingsResolvesPresetAndOverride(t *testing.T) {
	out, stderr, err := invoke("map", "settings", "--preset", "balanced", "--set", "workers=8", "--set", "git.object_cache_bytes=128MiB", "--json")
	if err != nil || stderr != "" {
		t.Fatalf("stderr=%q err=%v", stderr, err)
	}
	var report mapSettingsReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	if report.Kind != "map_settings" || report.Preset != "balanced" || len(report.Settings) < 13 {
		t.Fatalf("unexpected report: %+v", report)
	}
	byName := map[string]mapEffectiveSetting{}
	for _, setting := range report.Settings {
		byName[setting.Name] = setting
	}
	if got := byName["workers"]; got.Value != "8" || got.Category != "performance-only" || got.Origin != "--set" {
		t.Fatalf("workers = %+v", got)
	}
	if got := byName["inventory.files"]; got.Value != "100000" || got.Category != "coverage-affecting" {
		t.Fatalf("inventory.files = %+v", got)
	}
	if got := byName["git.object_cache_bytes"]; got.Value != "134217728" || got.Category != "performance-only" || got.Origin != "--set" {
		t.Fatalf("custom Git cache = %+v", got)
	}
	if got := byName["source.digest"]; got.Value != "git" || got.Category != "coverage-affecting" || got.Origin != "default" {
		t.Fatalf("source.digest = %+v", got)
	}
	if got := byName["source.digest_bytes"]; got.Value != "17179869184" || got.Category != "coverage-affecting" {
		t.Fatalf("source.digest_bytes = %+v", got)
	}
	if got := byName["classification.prefix_bytes"]; got.Value != "131072" || got.Category != "conformance-locked" || got.Origin != "fixed:linguist-parity" {
		t.Fatalf("classifier window = %+v", got)
	}
	if got := byName["attachment.record_limit"]; got.Value != "100000" || got.Category != "coverage-affecting" || got.Origin != "default" {
		t.Fatalf("attachment.record_limit = %+v", got)
	}
	if got := byName["resolution.work"]; got.Value != "100000" || got.Minimum != "1" || got.Maximum != "1000000" || got.Category != "coverage-affecting" || got.Origin != "default" {
		t.Fatalf("resolution.work = %+v", got)
	}
	if !strings.Contains(strings.Join(report.Notes, " "), "not an RSS guarantee") {
		t.Fatalf("resource qualification missing: %+v", report.Notes)
	}
}

func TestMapSettingsPresetValuesAndValidation(t *testing.T) {
	for preset, workers := range map[string]string{"balanced": "0", "low-memory": "2", "thorough": "0"} {
		out, _, err := invoke("map", "settings", "--preset", preset, "--json")
		if err != nil {
			t.Fatalf("%s: %v", preset, err)
		}
		var report mapSettingsReport
		if err := json.Unmarshal([]byte(out), &report); err != nil {
			t.Fatal(err)
		}
		if report.Settings[0].Name != "workers" || report.Settings[0].Value != workers {
			t.Fatalf("%s: %+v", preset, report.Settings)
		}
		if preset == "low-memory" && (report.Settings[1].Name != "git.object_cache_bytes" || report.Settings[1].Value != "8388608") {
			t.Fatalf("low-memory retained Git cache is not reduced: %+v", report.Settings)
		}
		byName := map[string]mapEffectiveSetting{}
		for _, s := range report.Settings {
			byName[s.Name] = s
		}
		if preset == "low-memory" && (byName["git.shared_read_bytes"].Value != "1048576" || byName["git.shared_read_bytes"].Origin != "preset:low-memory") {
			t.Fatalf("unexpected low-memory shared read budget: %+v", byName["git.shared_read_bytes"])
		}
		if preset == "low-memory" {
			if byName["content.file_bytes"].Value != "524288" || byName["content.file_bytes"].Origin != "preset:low-memory" {
				t.Fatalf("low-memory file byte cap not set: %+v", byName["content.file_bytes"])
			}
			if byName["content.intent_observations"].Value != "2048" || byName["content.intent_observations"].Origin != "preset:low-memory" {
				t.Fatalf("low-memory intent observations not reduced: %+v", byName["content.intent_observations"])
			}
		}
		if preset == "thorough" {
			if byName["inventory.files"].Value != "250000" || byName["inventory.files"].Origin != "preset:thorough" {
				t.Fatalf("thorough file inventory not raised: %+v", byName["inventory.files"])
			}
			if byName["content.intent_observations"].Value != "16384" || byName["content.intent_observations"].Origin != "preset:thorough" {
				t.Fatalf("thorough intent observations not raised: %+v", byName["content.intent_observations"])
			}
		}
		if preset == "balanced" {
			if byName["content.intent_observations"].Value != "0" || byName["content.intent_observations"].Origin != "default" {
				t.Fatalf("balanced intent observations not default: %+v", byName["content.intent_observations"])
			}
		}
	}
	for _, args := range [][]string{
		{"map", "settings", "--preset", "turbo"},
		{"map", "settings", "--set", "git.shared_read_bytes=65MiB"},
		{"map", "settings", "--preset", "fast"},
		{"map", "settings", "--set", "workers=-1"},
		{"map", "settings", "--set", "invented=1"},
		{"map", "settings", "--set", "classification.prefix_bytes=65536"},
		{"map", "settings", "--set", "git.object_cache_bytes=0"},
		{"map", "settings", "--set", "git.object_cache_bytes=3GiB"},
		{"map", "settings", "--cpu-limit", "-1"},
		{"map", "settings", "--memory-limit", "nope"},
		{"map", "settings", "--memory-limit", "1"},
		{"map", "settings", "--set", "runtime.memory_bytes=-1"},
		{"map", "settings", "--set", "resolution.work=0"},
		{"map", "settings", "--set", "resolution.work=1000001"},
		{"map", "settings", "--set", "resolution.max_files=0"}, {"map", "settings", "--set", "resolution.max_files=16385"},
		{"map", "settings", "--set", "resolution.max_bytes=0"}, {"map", "settings", "--set", "resolution.max_bytes=65MiB"},
		{"map", "settings", "--set", "resolution.lockfile_bytes=0"}, {"map", "settings", "--set", "resolution.lockfile_bytes=33MiB"},
		{"map", "settings", "--set", "content.file_bytes=9223372036854775807"},
		{"map", "--max-file-bytes", "9223372036854775807"},
		{"map", "settings", "--source", "directory"},
	} {
		if _, _, err := invoke(args...); err == nil {
			t.Fatalf("invalid settings accepted: %v", args)
		}
	}
}

func TestMapResolutionWorkSetting(t *testing.T) {
	out, _, err := invoke("map", "settings", "--preset", "thorough", "--set", "resolution.work=1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var report mapSettingsReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	for _, s := range report.Settings {
		if s.Name == "resolution.work" {
			if s.Value != "1" || s.Origin != "--set" {
				t.Fatalf("setting = %+v", s)
			}
			return
		}
	}
	t.Fatal("resolution.work missing")
}

func TestMapResolutionWorkWithoutInventoryDoesNotChangeMap(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte("<project><artifactId>app</artifactId></project>"), 0600); err != nil {
		t.Fatal(err)
	}
	base, _, err := invoke("map", "--json", "--source", "directory", root)
	if err != nil {
		t.Fatal(err)
	}
	limited, _, err := invoke("map", "--json", "--source", "directory", "--set", "resolution.work=1", root)
	if err != nil || !sameMapAnswer(t, base, limited) {
		t.Fatalf("disabled inventory changed map: %v", err)
	}
}

func TestMapPresetAndWorkerOverridePreserveAnswers(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	baseline, stderr, err := invoke("map", "--source", "directory", "--preset", "balanced", "--json", root)
	if err != nil || stderr != "" {
		t.Fatalf("baseline stderr=%q err=%v", stderr, err)
	}
	for _, flags := range [][]string{
		{"--preset", "low-memory"},
		{"--preset", "balanced", "--set", "workers=3"},
		{"--set", "workers=16", "--set", "git.object_cache_bytes=128MiB", "--workers", "1"},
		{"--set", "runtime.cpu=2", "--set", "runtime.memory_bytes=64MiB"},
		{"--cpu-limit", "1", "--memory-limit", "67108864"},
	} {
		args := append([]string{"map", "--source", "directory"}, flags...)
		args = append(args, "--json", root)
		got, gotStderr, gotErr := invoke(args...)
		if gotErr != nil || gotStderr != "" || !sameMapAnswer(t, baseline, got) {
			t.Fatalf("%v changed answer: stderr=%q err=%v\nbase=%s\ngot=%s", flags, gotStderr, gotErr, baseline, got)
		}
	}
}

func TestMapRuntimeLimitsPrecedenceProvenanceAndRestoration(t *testing.T) {
	out, stderr, err := invoke("map", "settings",
		"--set", "runtime.cpu=3", "--set", "runtime.memory_bytes=32MiB",
		"--cpu-limit", "2", "--memory-limit", "64MiB", "--json")
	if err != nil || stderr != "" {
		t.Fatalf("stderr=%q err=%v", stderr, err)
	}
	var report mapSettingsReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	byName := map[string]mapEffectiveSetting{}
	for _, setting := range report.Settings {
		byName[setting.Name] = setting
	}
	if got := byName["runtime.cpu"]; got.Value != "2" || got.Origin != "--cpu-limit" || got.Minimum != "0" || got.Maximum != "1024" {
		t.Fatalf("CPU setting = %+v", got)
	}
	if got := byName["runtime.memory_bytes"]; got.Value != "67108864" || got.Origin != "--memory-limit" || !strings.Contains(got.Description, "Cooperative") {
		t.Fatalf("memory setting = %+v", got)
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeCPU := runtime.GOMAXPROCS(0)
	beforeMemory := debug.SetMemoryLimit(-1)
	restore := applyMapRuntimeSettings(resolvedMapSettings{CPULimit: 1, MemoryLimit: 64 << 20})
	if got := runtime.GOMAXPROCS(0); got != 1 {
		restore()
		t.Fatalf("CPU limit was not applied: %d", got)
	}
	if got := debug.SetMemoryLimit(-1); got != 64<<20 {
		restore()
		t.Fatalf("memory limit was not applied: %d", got)
	}
	restore()
	if got := runtime.GOMAXPROCS(0); got != beforeCPU {
		t.Fatalf("direct GOMAXPROCS restore failed: %d", got)
	}
	if got := debug.SetMemoryLimit(-1); got != beforeMemory {
		t.Fatalf("direct memory restore failed: %d", got)
	}
	mapJSON, mapStderr, err := invoke("map", "--source", "directory", "--cpu-limit", "1", "--memory-limit", "64MiB", "--json", root)
	if err != nil || mapStderr != "" {
		t.Fatalf("stderr=%q err=%v", mapStderr, err)
	}
	if after := runtime.GOMAXPROCS(0); after != beforeCPU {
		t.Fatalf("GOMAXPROCS leaked: before=%d after=%d", beforeCPU, after)
	}
	if after := debug.SetMemoryLimit(-1); after != beforeMemory {
		t.Fatalf("memory limit leaked: before=%d after=%d", beforeMemory, after)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal([]byte(mapJSON), &document); err != nil {
		t.Fatal(err)
	}
	if _, exists := document["execution"]; exists {
		t.Fatal("execution settings must not alter the portable map document; inspect map settings instead")
	}
}

func sameMapAnswer(t *testing.T, left, right string) bool {
	t.Helper()
	return string(mapFacts(t, left)) == string(mapFacts(t, right))
}

func mapFacts(t *testing.T, raw string) []byte {
	t.Helper()
	doc, err := mapdoc.UnmarshalStrict([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.EffectiveSettings) == 0 {
		t.Fatal("missing effective settings")
	}
	doc.EffectiveSettings = nil
	b, err := mapdoc.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMapSettingsValidatesDigestOverrides(t *testing.T) {
	for _, tc := range []struct{ set, want string }{
		{"source.digest=raw", ""},
		{"source.digest=off", ""},
		{"source.digest_format=sha256", ""},
		{"source.digest_bytes=0", ""},
		{"source.digest_bytes=64MiB", ""},
		{"source.digest=sha1", "git, raw, or off"},
		{"source.digest_format=md5", "sha1 or sha256"},
		{"source.digest_bytes=12", "1MiB"},
	} {
		_, _, err := invoke("map", "settings", "--set", tc.set, "--json")
		if tc.want == "" && err != nil {
			t.Fatalf("%s: unexpected error %v", tc.set, err)
		}
		if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Fatalf("%s: error %v does not mention %q", tc.set, err, tc.want)
		}
	}
}

func TestMapResolutionLimitsSettings(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		want   map[string]string
		origin string
	}{
		{nil, map[string]string{"resolution.max_files": "4096", "resolution.max_bytes": "16777216", "resolution.lockfile_bytes": "16777216"}, "default"},
		{[]string{"--set", "resolution.max_files=8", "--set", "resolution.max_bytes=1KiB", "--set", "resolution.lockfile_bytes=1"}, map[string]string{"resolution.max_files": "8", "resolution.max_bytes": "1024", "resolution.lockfile_bytes": "1"}, "--set"},
	} {
		args := append([]string{"map", "settings", "--json"}, tc.args...)
		out, _, err := invoke(args...)
		if err != nil {
			t.Fatal(err)
		}
		var report mapSettingsReport
		if err := json.Unmarshal([]byte(out), &report); err != nil {
			t.Fatal(err)
		}
		found := map[string]bool{}
		for _, setting := range report.Settings {
			if want, ok := tc.want[setting.Name]; ok {
				found[setting.Name] = true
				if setting.Name != "resolution.lockfile_bytes" && !strings.Contains(setting.Description, "Bun") {
					t.Errorf("missing shared Bun limit: %+v", setting)
				}
				if setting.Value != want || setting.Origin != tc.origin || setting.Category != "coverage-affecting" || setting.Minimum != "1" {
					t.Errorf("unexpected setting: %+v", setting)
				}
			}
		}
		if len(found) != len(tc.want) {
			t.Fatalf("missing settings: %+v", found)
		}
	}
}

func TestMapHelpNamesResolutionFamilies(t *testing.T) {
	help, _, err := invoke("map", "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"Cargo", "Composer", "Bun", "Swift", "Mix", "sbt", "Terraform", "Helm", "dbt", "Flyway", "Liquibase", "cargo:acme-*", "cargo:acme.*"} {
		if !strings.Contains(help, word) {
			t.Errorf("map help missing %s", word)
		}
	}
}

func TestMapEffectiveSettingsMatchRegistry(t *testing.T) {
	args := []string{"--preset", "low-memory", "--set", "git.object_cache_bytes=16MiB", "--cpu-limit", "1", "--json"}
	registry, _, err := invoke(append([]string{"map", "settings"}, args...)...)
	if err != nil {
		t.Fatal(err)
	}
	var r mapSettingsReport
	if err = json.Unmarshal([]byte(registry), &r); err != nil {
		t.Fatal(err)
	}
	raw, _, err := invoke(append(append([]string{"map"}, args...), t.TempDir())...)
	if err != nil {
		t.Fatal(err)
	}
	d, err := mapdoc.UnmarshalStrict([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(d.EffectiveSettings) != len(r.Settings) {
		t.Fatal("settings inventory mismatch")
	}
	for i, s := range r.Settings {
		if d.EffectiveSettings[i] != (mapdoc.EffectiveSetting{Name: s.Name, Value: s.Value, Origin: s.Origin, Unit: s.Unit, Category: s.Category}) {
			t.Fatalf("setting mismatch %s", s.Name)
		}
	}
	d.EffectiveSettings = append(d.EffectiveSettings, d.EffectiveSettings[0])
	if mapdoc.Validate(d) == nil {
		t.Fatal("duplicate setting accepted")
	}
}
