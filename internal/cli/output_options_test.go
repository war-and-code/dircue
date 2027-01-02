package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestStatsGitFollowsResolvedSource(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run := historyGit(t, root)
	run("add", "main.go")
	run("commit", "-qm", "fixture")
	plain := t.TempDir()
	for _, tc := range []struct {
		name, source, path, want string
		git                      bool
	}{
		{"directory", "directory", root, "directory", false},
		{"git", "git", root, "git", true},
		{"auto git", "auto", root, "git", true},
		{"auto directory", "auto", plain, "directory", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "stats.json")
			_, stderr, err := invoke("map", "--source", tc.source, "--json", "--stats-json", file, tc.path)
			if err != nil {
				t.Fatalf("map: %v: %s", err, stderr)
			}
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				SourceMode   string                     `json:"source_mode"`
				Measurements map[string]json.RawMessage `json:"measurements"`
			}
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			if doc.SourceMode != tc.want {
				t.Errorf("source_mode = %q, want %q", doc.SourceMode, tc.want)
			}
			_, present := doc.Measurements["git"]
			if present != tc.git {
				t.Errorf("git present = %v, want %v", present, tc.git)
			}
			if _, present := doc.Measurements["workers"]; !present {
				t.Error("workers missing")
			}
		})
	}
}

func TestCPUQuotaNegativeZero(t *testing.T) {
	for _, command := range [][]string{{"map"}, {"map", "settings"}} {
		for _, value := range []string{"-0", "0", "0.5"} {
			for _, flag := range [][]string{{"--cpu-limit", value}, {"--set", "runtime.cpu=" + value}} {
				args := slices.Concat(command, flag, []string{"--json"})
				if len(command) == 1 {
					args = append(args, t.TempDir())
				}
				_, stderr, err := invoke(args...)
				if (err != nil) != (value == "-0") {
					t.Errorf("%v: %v: %s", args, err, stderr)
				}
			}
		}
	}
}

func TestSnapshotJSONFlag(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"snapshot", "--json=false", root}, {"--json=false", "snapshot", root}} {
		out, _, err := invoke(args...)
		if err == nil || !strings.Contains(err.Error(), "JSON only") || out != "" {
			t.Errorf("%v: out=%q err=%v", args, out, err)
		}
	}
	for _, args := range [][]string{{"snapshot", root}, {"snapshot", "--json", root}, {"--json=true", "snapshot", root}} {
		out, stderr, err := invoke(args...)
		if err != nil || !json.Valid([]byte(out)) {
			t.Errorf("%v: %v: %s", args, err, stderr)
		}
	}
}
