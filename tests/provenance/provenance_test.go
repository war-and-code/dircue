package provenance_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMaintainedEnrySourceMatchesProvenance(t *testing.T) {
	root := filepath.Join("..", "..", "third_party")
	fork := filepath.Join(root, "..", "internal", "third_party", "go-enry")
	data, err := os.ReadFile(filepath.Join(fork, "PROVENANCE.json"))
	if err != nil {
		t.Fatal(err)
	}
	var provenance struct {
		Files           map[string]string `json:"files"`
		UpstreamFiles   map[string]string `json:"upstream_files"`
		RuntimeModule   string            `json:"runtime_module"`
		PatchHash       string            `json:"patch_sha256"`
		GeneratorHash   string            `json:"generator_script_sha256"`
		LinguistVersion string            `json:"linguist_version"`
		EnryVersion     string            `json:"enry_version"`
	}
	if err := json.Unmarshal(data, &provenance); err != nil {
		t.Fatal(err)
	}
	if provenance.LinguistVersion != "9.7.0" || provenance.EnryVersion != "v2.9.6" || len(provenance.Files) == 0 || len(provenance.UpstreamFiles) == 0 {
		t.Fatal("unexpected or empty source provenance")
	}
	if provenance.RuntimeModule != "github.com/war-and-code/dircue/v2/internal/third_party/go-enry" {
		t.Fatalf("unexpected embedded Enry import path %q", provenance.RuntimeModule)
	}
	check := func(filename, expected string) {
		t.Helper()
		content, err := os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
		actual := sha256.Sum256(content)
		if hex.EncodeToString(actual[:]) != expected {
			t.Errorf("unrecorded source change: %s; regenerate with third_party/update_enry.py", filename)
		}
	}
	for filename, expected := range provenance.Files {
		if !fs.ValidPath(filename) {
			t.Fatalf("unsafe provenance path %q", filename)
		}
		check(filepath.Join(fork, filepath.FromSlash(filename)), expected)
	}
	for upstream, retained := range map[string]string{"go.mod": "upstream.go.mod", "go.sum": "upstream.go.sum"} {
		digest, ok := provenance.UpstreamFiles[upstream]
		if !ok {
			t.Fatalf("upstream manifest omitted %s", upstream)
		}
		check(filepath.Join(fork, retained), digest)
	}
	if _, err := os.Stat(filepath.Join(fork, "go.mod")); !os.IsNotExist(err) {
		t.Fatal("embedded Enry snapshot unexpectedly has a nested go.mod")
	}
	check(filepath.Join(root, "patches", "enry-linguist-9.7.patch"), provenance.PatchHash)
	check(filepath.Join(root, "update_enry.py"), provenance.GeneratorHash)
	err = filepath.WalkDir(fork, func(filename string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(fork, filename)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if relative == "PROVENANCE.json" || relative == "GENERATOR_WARNINGS.txt" || relative == "README.md" {
			return nil
		}
		if _, exists := provenance.Files[relative]; !exists {
			t.Errorf("unrecorded file in maintained dependency: %s", relative)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRootModuleSupportsVersionedInstallShape(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "module github.com/war-and-code/dircue/v2\n") {
		t.Fatal("root module path does not match the published repository")
	}
	if strings.Contains(text, "replace ") {
		t.Fatal("root module still uses replace directives, which break versioned go install")
	}
}

func TestMaintainedPatchSizes(t *testing.T) {
	root := filepath.Join("..", "..", "third_party")
	for fork, name := range map[string]string{"go-git": "go-git-reader-delta.patch", "go-enry": "enry-linguist-9.7.patch"} {
		data, err := os.ReadFile(filepath.Join(root, "..", "internal", "third_party", fork, "PROVENANCE.json"))
		if err != nil {
			t.Fatal(err)
		}
		var recorded struct {
			Bytes int `json:"patch_bytes"`
			Lines int `json:"patch_lines"`
		}
		if err := json.Unmarshal(data, &recorded); err != nil {
			t.Fatal(err)
		}
		patch, err := os.ReadFile(filepath.Join(root, "patches", name))
		if err != nil {
			t.Fatal(err)
		}
		if recorded.Bytes != len(patch) || recorded.Lines != bytes.Count(patch, []byte{'\n'}) {
			t.Errorf("%s patch size differs from provenance", fork)
		}
	}
}
