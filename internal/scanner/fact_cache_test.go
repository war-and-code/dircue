package scanner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/factcache"
)

func TestLanguageFactCacheMatchesFreshAndInvalidates(t *testing.T) {
	s := factcache.New(t.TempDir())
	data := []byte("package main\nfunc main() {}\n")
	want, strategy := DetectLanguage("x.go", data)
	got, gs := detectCached(s, "src/x.go", data)
	if got != want || gs != strategy {
		t.Fatal(got, gs)
	}
	got, gs = detectCached(s, "src/x.go", data)
	if got != want || gs != strategy || s.Hits.Load() != 1 {
		t.Fatal(got, gs, s.Hits.Load())
	}
	detectCached(s, "src/x.py", data)
	detectCached(s, "src/x.go", []byte("different"))
	if s.Misses.Load() != 3 {
		t.Fatal(s.Misses.Load())
	}
}

func TestLanguageFactVersionTracksSources(t *testing.T) {
	root := filepath.Join("..", "..")
	paths := []string{"internal/scanner/inspect.go", "internal/third_party/go-enry/data/centroid_model.bin"}
	err := filepath.WalkDir(filepath.Join(root, "internal/third_party/go-enry"), func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			r, e := filepath.Rel(root, p)
			if e != nil {
				return e
			}
			paths = append(paths, filepath.ToSlash(r))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	h := sha256.New()
	for _, p := range paths {
		data, e := os.ReadFile(filepath.Join(root, p))
		if e != nil {
			t.Fatal(e)
		}
		h.Write([]byte(p))
		h.Write([]byte{0})
		h.Write(data)
		h.Write([]byte{0})
	}
	if got := "dircue-enry-fact-v1:" + hex.EncodeToString(h.Sum(nil)); got != languageFactVersion {
		t.Fatalf("observer sources changed; audit cache inputs and update version to %s", got)
	}
}

func TestLanguageFactGitParityAndWarmHits(t *testing.T) {
	files := make(map[string]string)
	for i := range 40 {
		files[fmt.Sprintf("src/f%d.go", i)] = goSource
	}
	root, repo, first := gitFixture(t, files)
	store := factcache.New(t.TempDir())
	scan := func(revision string, cache *factcache.Store, workers int, limit int64) string {
		t.Helper()
		report, err := Scan(t.Context(), root, Options{Source: "git", Revision: revision, FactCache: cache, Workers: workers, MaxFileBytes: limit, IncludeFiles: true, IncludeStrategies: true})
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	want := scan(first.String(), nil, 1, 0)
	if want != scan(first.String(), store, 1, 0) || want != scan(first.String(), store, 8, 0) {
		t.Fatal("cache or worker count changed the original revision")
	}
	if hits, misses := store.Hits.Load(), store.Misses.Load(); hits != 40 || misses != 40 {
		t.Fatalf("warm hits=%d cold misses=%d", hits, misses)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("*.go linguist-language=Python\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src/f1.go"), []byte("package another\n"), 0600); err != nil {
		t.Fatal(err)
	}
	second := commitFixture(t, root, repo)
	h, m := store.Hits.Load(), store.Misses.Load()
	updated := scan(second.String(), store, 8, 0)
	if updated != scan(second.String(), nil, 1, 0) || !strings.Contains(updated, "Python") {
		t.Fatal("stale result after attributes and content change")
	}
	hits, misses := store.Hits.Load()-h, store.Misses.Load()-m
	if hits < 39 || hits*100 < 95*(hits+misses) {
		t.Fatalf("adjacent revision hits=%d misses=%d", hits, misses)
	}
	if scan(second.String(), store, 1, 1) != scan(second.String(), nil, 8, 1) {
		t.Fatal("cache bypassed coverage limit")
	}
	if scan(first.String(), store, 8, 0) != want {
		t.Fatal("later revision changed earlier facts")
	}
}
