package dircuemap_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/scanner"
	"github.com/war-and-code/dircue/v2/schema"
)

func TestSnapshotSharesSelectedTree(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"app/pom.xml":       "<project><artifactId>app</artifactId></project>",
		"app/src/Main.java": "class Main {}\n",
		"other/data.jsonl":  "{\"privateField\":42}\n",
		"go.mod":            "module example.org/app\ngo 1.24\n",
		"main.go":           "package main\nfunc main(){}\n",
	})
	check := func(source string) string {
		t.Helper()
		o := dircuemap.SnapshotOptions{Map: dircuemap.Options{Source: source, ResolutionUnits: true, Workers: 1}, Shapes: true, SuppressNames: true, Artifacts: true, Metrics: true, Assessment: true, Projects: true}
		r, err := dircuemap.Snapshot(t.Context(), root, o)
		if err != nil {
			t.Fatal(err)
		}
		if r.Kind != "snapshot" || r.SchemaVersion != "2.0.0" || r.Profile.Root != "." || r.Profile.Metrics == nil || r.Profile.Assessment == nil || r.Profile.Lockfiles == nil || r.Map.ResolutionUnits == nil || r.Profile.Projects == nil || r.Content == nil || r.Content.Total.Files != 5 {
			t.Fatalf("incomplete %s snapshot", source)
		}
		if r.Map.Source.Tree != r.Profile.Discovery.Source.Tree || r.Map.Source.Tree != r.Content.Tree || r.Content.Source != source {
			t.Fatal("section source mismatch")
		}
		content, err := scanner.Content(t.Context(), root, scanner.ContentOptions{Source: source, Shapes: true, SuppressNames: true, Artifacts: true})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(content, r.Content) {
			t.Fatalf("standalone content differs: %+v vs %+v", content, r.Content)
		}
		encode := func(v any) []byte {
			b, e := json.Marshal(v)
			if e != nil {
				t.Fatal(e)
			}
			return b
		}
		b := encode(r)
		if bytes.Contains(b, []byte("privateField")) || bytes.Contains(b, []byte(root)) {
			t.Fatal("suppressed name or host path exposed")
		}
		var decoded any
		if err := json.Unmarshal(b, &decoded); err != nil {
			t.Fatal(err)
		}
		if err := schema.ValidateSnapshot(decoded); err != nil {
			t.Fatal(err)
		}
		o.Map.Workers = 8
		other, err := dircuemap.Snapshot(t.Context(), root, o)
		if err != nil || !bytes.Equal(b, encode(other)) {
			t.Fatalf("worker parity %v", err)
		}
		return r.Map.Source.Tree
	}
	check("directory")
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git oracle unavailable")
	}
	for _, a := range [][]string{{"init", "-q"}, {"add", "."}, {"commit", "-qm", "fixture"}} {
		c := exec.Command("git", append([]string{"-C", root, "-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull, "-c", "user.name=Fixture", "-c", "user.email=t@example.invalid"}, a...)...)
		c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		if b, e := c.CombinedOutput(); e != nil {
			t.Fatalf("%v: %s", e, b)
		}
	}
	if err := os.Remove(filepath.Join(root, "other", "data.jsonl")); err != nil {
		t.Fatal(err)
	}
	writeInventoryFiles(t, root, map[string]string{"dirty.csproj": "<Project/>", "dirty.py": "print(1)"})
	tree := check("git")
	r, err := dircuemap.Snapshot(t.Context(), root, dircuemap.SnapshotOptions{
		Map: dircuemap.Options{Tree: tree, GitSharedReadBytes: -1}, Content: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Map.Source.Tree != tree || r.Map.Source.Commit != "" || r.Content.Tree != tree || r.Content.Total.Files != 5 {
		t.Fatal("explicit tree mixed in a commit or live content")
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateSnapshot(doc); err != nil {
		t.Fatal(err)
	}
	doc["content"].(map[string]any)["tree"] = "0123456789012345678901234567890123456789"
	if schema.ValidateSnapshot(doc) == nil {
		t.Fatal("accepted content from another tree")
	}
}

func TestSnapshotOptInAndLimits(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{"main.go": "package main", "other.go": "package main"})
	r, err := dircuemap.Snapshot(t.Context(), root, dircuemap.SnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Content != nil || r.Profile.Metrics != nil || r.Profile.Lockfiles != nil || r.Map.ResolutionUnits != nil || r.Map.Source.Digest != nil {
		t.Fatal("unexpected optional section")
	}
	r, err = dircuemap.Snapshot(t.Context(), root, dircuemap.SnapshotOptions{Content: true, Map: dircuemap.Options{MaxFiles: 1}})
	if err != nil || r.Content == nil || r.Content.Status != "partial" || r.Content.Omissions["tree_size_limit"] != 1 {
		t.Fatalf("limit: %+v %v", r.Content, err)
	}
	if _, err = dircuemap.Snapshot(t.Context(), root, dircuemap.SnapshotOptions{SuppressNames: true}); err == nil {
		t.Fatal("ignored field suppression")
	}
}

func TestLiveSnapshotCannotAssertAtomicDigest(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{"a.jsonl": "{\"AAAA\":1}\n"})
	for _, mode := range []string{"raw", "git"} {
		r, err := dircuemap.Snapshot(t.Context(), root, dircuemap.SnapshotOptions{Map: dircuemap.Options{Source: "directory", DigestScope: mode}, Shapes: true})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, q := range r.Map.Coverage {
			if q.Question == "source_binding" && q.Scope == "." && q.Status == "partial" && slices.Contains(q.Reasons, "live_directory_not_atomic") {
				found = true
			}
		}
		if !found || r.Map.Source.Digest == nil {
			t.Fatalf("missing qualification for %s digest", mode)
		}
	}
}
