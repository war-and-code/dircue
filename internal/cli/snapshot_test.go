package cli

import (
	"encoding/json"
	"github.com/war-and-code/dircue/v2/dircuemap"
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshotControls(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	b, _, err := invoke("snapshot", "--metrics", "--metrics-scope", "text", "--files", "--metrics-max-file-bytes", "1024", "--lockfiles", "--lockfiles-per-ecosystem", "1", root)
	if err != nil {
		t.Fatal(err)
	}
	var r dircuemap.SnapshotReport
	if err = json.Unmarshal([]byte(b), &r); err != nil {
		t.Fatal(err)
	}
	m := r.Profile.Metrics
	if m == nil || m.Scope != "text" || m.Files == nil || m.MaxFileBytes != 1024 || r.Profile.Lockfiles == nil {
		t.Fatalf("ignored snapshot controls: %+v", m)
	}
	for _, args := range [][]string{{"--metrics-scope", "text"}, {"--files"}, {"--functions"}, {"--lockfile-bytes", "512"}, {"--suppress-names"}, {"--tree-size", "0"}, {"--assessment", "--lockfiles-per-ecosystem", "-1"}} {
		if got, _, err := invoke(append(append([]string{"snapshot"}, args...), root)...); err == nil || got != "" {
			t.Fatalf("accepted %v", args)
		}
	}
}
