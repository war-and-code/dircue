package scanner

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/profile"
)

func TestSnapshotSmallFileSharesWorkerAndDeferredReaders(t *testing.T) {
	content := []byte(`{"name":"example/app","version":"1.0.0"}`)
	var calls atomic.Int64
	item := job{path: "composer.json", size: int64(len(content)), read: func(n int64) ([]byte, int64, error) {
		calls.Add(1)
		return bytes.Clone(content[:min(n, int64(len(content)))]), int64(len(content)), nil
	}}
	opts := Options{SharedReads: true, snapshotReads: &snapshotReadBudget{}, Projects: true, Declarations: true, Formats: true, Content: &SnapshotContent{}}
	result, err := analyzeSelectedFile(context.Background(), nil, item, opts)
	if err != nil {
		t.Fatal(err)
	}
	if result.formatFile == nil || result.declarationFile == nil || result.selectedJob == nil {
		t.Fatal("missing observers")
	}
	var wg sync.WaitGroup
	for _, read := range []func() error{
		func() error { _, _, err := result.formatFile.Read(t.Context(), 65537); return err },
		func() error { _, _, err := result.declarationFile.Read(t.Context(), 65537); return err },
		func() error { _, _, err := result.selectedJob.read(1024); return err },
	} {
		wg.Add(1)
		go func(read func() error) {
			defer wg.Done()
			if err := read(); err != nil {
				t.Error(err)
			}
		}(read)
	}
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("selected source read %d times", got)
	}
}

func TestSnapshotSharedReadBoundsErrorsAndMutation(t *testing.T) {
	var calls int
	content := []byte("abcdefgh")
	item := job{path: "a", size: int64(len(content)), read: func(n int64) ([]byte, int64, error) {
		calls++
		return bytes.Clone(content[:min(n, int64(len(content)))]), int64(len(content)), nil
	}}
	pool := &snapshotReadBudget{}
	read := pool.reader(nil, item, 0)
	first, _, err := read(4)
	if err != nil || string(first) != "abcd" || calls != 1 {
		t.Fatal(first, err, calls)
	}
	first[0] = 'Z'
	second, _, err := read(4)
	if err != nil || string(second) != "abcd" || calls != 1 {
		t.Fatal(second, err, calls)
	}
	_, _, err = read(8)
	if err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
	content = []byte("abcdefgh")
	read = (&snapshotReadBudget{}).reader(nil, item, 0)
	if _, _, err = read(2); err != nil {
		t.Fatal(err)
	}
	content[0] = 'z'
	if _, _, err = read(8); err == nil {
		t.Fatal("changed prefix accepted")
	}
	before := calls
	if _, _, err = read(8); err == nil || calls != before {
		t.Fatal("change retried")
	}
	broken := job{path: "b", size: 1, read: func(int64) ([]byte, int64, error) { calls++; return nil, 0, errors.New("failed") }}
	read = (&snapshotReadBudget{}).reader(nil, broken, 0)
	before = calls
	for i := 0; i < 2; i++ {
		if _, _, err = read(1); err == nil {
			t.Fatal("read failure ignored")
		}
	}
	if calls != before+1 {
		t.Fatalf("failed source retried: %d", calls-before)
	}
}

func TestSnapshotSharedReadAdmissionLimits(t *testing.T) {
	pool := &snapshotReadBudget{}
	original := func(int64) ([]byte, int64, error) { return nil, 0, nil }
	large := job{path: "big", size: snapshotSharedFileBytes + 1, read: original}
	pool.reader(nil, large, 0)
	if pool.readers != 0 {
		t.Fatal("oversize admitted")
	}
	small := job{path: "small", size: 1, read: original}
	pool.reader(nil, small, 0)
	if pool.readers != 1 {
		t.Fatal("small input rejected")
	}
	pool.bytes = snapshotSharedBudgetBytes
	pool.reader(nil, small, 0)
	if pool.readers != 1 {
		t.Fatal("byte budget exceeded")
	}
	pool.bytes = 0
	pool.readers = snapshotSharedReaders
	pool.reader(nil, small, 0)
	if pool.readers != snapshotSharedReaders {
		t.Fatal("reader budget exceeded")
	}
}

func TestSnapshotSharedReadDirectoryBoundsAndBacking(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "small"), []byte("abcdefgh"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	state := &snapshotSharedRead{root: root, item: job{path: "small", size: 8}}
	for _, n := range []int64{0, 3, 5, 8} {
		data, size, err := state.read(n)
		if err != nil || size != 8 || int64(len(data)) != n {
			t.Fatalf("limit %d: %q %d %v", n, data, size, err)
		}
	}
	largeBacking := make([]byte, 0, 2<<20)
	empty := &snapshotSharedRead{item: job{path: "empty", size: 0, read: func(int64) ([]byte, int64, error) { return largeBacking, 0, nil }}}
	if _, _, err := empty.read(1); err != nil {
		t.Fatal(err)
	}
	if cap(empty.data) > 256 {
		t.Fatalf("retained oversized backing: %d", cap(empty.data))
	}
}

func TestSnapshotSharedReadStableScanParity(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"data.jsonl": "{\"x\":1}\n", "composer.json": `{"name":"example/app"}`, "a.go": "package p\n", "package.json": `{}`, "package-lock.json": `{"lockfileVersion":3,"packages":{}}`} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var baseline *profile.Report
	var baselineContent *ContentReport
	for _, tc := range []struct {
		shared  bool
		workers int
	}{{false, 1}, {true, 1}, {true, 8}} {
		content := &SnapshotContent{Shapes: true}
		r, err := Scan(context.Background(), root, Options{Source: "directory", Workers: tc.workers, SharedReads: tc.shared, Content: content, Projects: true, Declarations: true, Formats: true, Registries: true, ResolutionUnits: true})
		if err != nil {
			t.Fatal(err)
		}
		if baseline != nil && (!reflect.DeepEqual(baseline, r) || !reflect.DeepEqual(baselineContent, content.Report)) {
			t.Fatalf("changed report shared=%v workers=%d", tc.shared, tc.workers)
		}
		baseline = r
		baselineContent = content.Report
	}
}
