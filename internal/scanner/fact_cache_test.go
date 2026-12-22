package scanner

import (
	"crypto/sha256"
	"encoding/hex"
	"github.com/war-and-code/dircue/v2/internal/factcache"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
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
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	paths := []string{"internal/scanner/inspect.go"}
	err := filepath.WalkDir(filepath.Join(root, "third_party/go-enry"), func(p string, d os.DirEntry, err error) error {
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
