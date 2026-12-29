package scanner

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/profile"
)

func TestPlanWorkerReadUsesMaximumAndBounds(t *testing.T) {
	tests := []struct {
		size, ceil int64
		needs      []byteNeed
		want       int64
	}{{1000, 0, []byteNeed{{PrefixBytes: 100}, {PrefixBytes: 300}, {CompleteUpTo: 2000}}, 1000}, {2000, 0, []byteNeed{{PrefixBytes: 100}, {PrefixBytes: 300}}, 300}, {2 << 20, 0, []byteNeed{{PrefixBytes: 100}, {CompleteUpTo: 3 << 20}}, 100}, {1000, 512, []byteNeed{{PrefixBytes: 100}, {CompleteUpTo: 2000}}, 512}}
	for _, tc := range tests {
		if got := planWorkerRead(tc.size, tc.ceil, tc.needs...); got != tc.want {
			t.Fatalf("%+v got %d", tc, got)
		}
	}
}
func TestFanoutReadsMetricsOnce(t *testing.T) {
	content := []byte("package main\n" + strings.Repeat("// long comment\n", 12000))
	calls := 0
	var requested []int64
	item := job{path: "main.go", size: int64(len(content)), read: func(n int64) ([]byte, int64, error) {
		calls++
		requested = append(requested, n)
		return content[:min(int64(len(content)), n)], int64(len(content)), nil
	}}
	var counters RunCounters
	opts := Options{Metrics: &MetricsOptions{Scope: "source", MaxFileBytes: DefaultMetricsMaxFileBytes}, RunCounters: &counters}
	got, err := analyzeFile(context.Background(), nil, item, opts)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || counters.WorkerSourceReads.Load() != 1 || !reflect.DeepEqual(requested, []int64{int64(len(content))}) {
		t.Fatalf("reads=%d requests=%v", calls, requested)
	}
	if got.metrics == nil || got.metrics.Status != "counted" || got.metrics.Counts.Bytes != int64(len(content)) {
		t.Fatalf("metrics=%+v", got.metrics)
	}
}

func TestFanoutWorkerCountsDeterministic(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 100; i++ {
		name := filepath.Join(root, fmt.Sprintf("f%03d.go", i))
		if err := os.WriteFile(name, []byte("package p\n"+strings.Repeat("// comment\n", 14000)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var baseline *profile.Report
	for _, workers := range []int{1, 2, 8} {
		var c RunCounters
		r, err := Scan(context.Background(), root, Options{Source: "directory", Workers: workers, Metrics: &MetricsOptions{IncludeFiles: true}, Formats: true, RunCounters: &c})
		if err != nil {
			t.Fatal(err)
		}
		if c.WorkerSourceReads.Load() != 100 {
			t.Fatalf("workers %d reads %d", workers, c.WorkerSourceReads.Load())
		}
		if baseline != nil && (!reflect.DeepEqual(baseline.Metrics, r.Metrics) || !reflect.DeepEqual(baseline.Formats, r.Formats) || !reflect.DeepEqual(baseline.Languages, r.Languages)) {
			t.Fatalf("worker count changed report")
		}
		baseline = r
	}
}
func TestReadAllBoundedOneByteChunks(t *testing.T) {
	data := bytes.Repeat([]byte("abc"), 1024)
	r := &boundedTestReader{data: data, chunk: 1}
	got, err := readAllBounded(r, int64(len(data)), int64(len(data)))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("len=%d err=%v", len(got), err)
	}
}

func TestFanoutLargerInputRemainsBounded(t *testing.T) {
	content := []byte("package main\n" + strings.Repeat("// abcdefghijklmnop\n", 60000))
	calls := 0
	item := job{path: "main.go", size: int64(len(content)), read: func(n int64) ([]byte, int64, error) {
		calls++
		return content[:min(int64(len(content)), n)], int64(len(content)), nil
	}}
	var counters RunCounters
	opts := Options{Metrics: &MetricsOptions{Scope: "source", MaxFileBytes: DefaultMetricsMaxFileBytes}, RunCounters: &counters}
	r, err := analyzeFile(context.Background(), nil, item, opts)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || counters.WorkerSourceReads.Load() != 2 || r.metrics.Status != "counted" {
		t.Fatalf("calls=%d counters=%d metrics=%+v", calls, counters.WorkerSourceReads.Load(), r.metrics)
	}
}

func BenchmarkWorkerFanoutMetrics(b *testing.B) {
	content := []byte("package main\n" + strings.Repeat("// observed source line\n", 20000))
	b.SetBytes(int64(len(content)))
	b.ReportAllocs()
	for b.Loop() {
		item := job{path: "main.go", size: int64(len(content)), read: func(n int64) ([]byte, int64, error) {
			return content[:min(int64(len(content)), n)], int64(len(content)), nil
		}}
		opts := Options{Metrics: &MetricsOptions{Scope: "source", MaxFileBytes: DefaultMetricsMaxFileBytes}}
		if _, err := analyzeFile(context.Background(), nil, item, opts); err != nil {
			b.Fatal(err)
		}
	}
}

func FuzzPlanWorkerRead(f *testing.F) {
	f.Add(int64(1234), int64(0), int64(128), int64(2048))
	f.Fuzz(func(t *testing.T, size, ceiling, prefix, whole int64) {
		if size < 0 || size > 2<<20 || ceiling < 0 || ceiling > 2<<20 || prefix < 0 || prefix > 2<<20 || whole < 0 || whole > 2<<20 {
			t.Skip()
		}
		got := planWorkerRead(size, ceiling, byteNeed{PrefixBytes: prefix, CompleteUpTo: whole})
		want := prefix
		if size <= whole && size <= WorkerReadAheadBytes && size > want {
			want = size
		}
		if ceiling > 0 && want > ceiling {
			want = ceiling
		}
		if got != want {
			t.Fatalf("got %d want %d", got, want)
		}
	})
}

func TestFanoutGitDirectoryParity(t *testing.T) {
	files := map[string]string{}
	for i := 0; i < 10; i++ {
		files[fmt.Sprintf("f%02d.go", i)] = "package p\n" + strings.Repeat("// comment\n", 10000)
	}
	root, _, _ := gitFixture(t, files)
	var baseline *profile.Report
	for _, source := range []string{"directory", "git"} {
		var counters RunCounters
		r, err := Scan(context.Background(), root, Options{Source: source, Workers: 2, Metrics: &MetricsOptions{IncludeFiles: true}, Formats: true, RunCounters: &counters})
		if err != nil {
			t.Fatal(err)
		}
		if counters.WorkerSourceReads.Load() != 10 {
			t.Fatalf("%s reads %d", source, counters.WorkerSourceReads.Load())
		}
		if baseline != nil && (!reflect.DeepEqual(baseline.Languages, r.Languages) || !reflect.DeepEqual(baseline.Metrics.Files, r.Metrics.Files) || !reflect.DeepEqual(baseline.Formats.Observations, r.Formats.Observations)) {
			t.Fatalf("source modes differ in content evidence")
		}
		baseline = r
	}
}

func TestGitSharingHonorsReadContracts(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reads := 0
	read := shareGitRead(ctx, 5, func(limit int64) ([]byte, int64, error) {
		reads++
		return []byte("abcde")[:min(5, limit)], 5, nil
	})
	for i, n := range []int64{2, 5, 4, 6, 0, 1} {
		data, size, err := read(n)
		if err != nil || size != 5 || string(data) != "abcde"[:min(5, n)] || reads != min(2, i+1) {
			t.Fatalf("request %d: %q size %d, %d reads, %v", n, data, size, reads, err)
		}
		clear(data)
	}
	cancel()
	if _, _, err := read(2); err != context.Canceled {
		t.Fatalf("read after cancellation: %v", err)
	}
}

func TestGitSharingPreservesDeferredEvidence(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{"package.json": `{"name":"fixture","version":"1.0.0"}`, "src/main.go": goSource, "z.ipynb": `{"nbformat":4,"cells":[]}`})
	opts := Options{Source: "git", Formats: true, Declarations: true, Registries: true, Discovery: true, Workers: 1}
	plain, err := Scan(t.Context(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int64{1, 64, 4 << 20} {
		opts.GitSharedReadBytes = budget
		opts.Workers = 4
		shared, err := Scan(t.Context(), root, opts)
		if err != nil || !reflect.DeepEqual(plain, shared) {
			t.Fatalf("budget %d changed report: %v", budget, err)
		}
	}
}

func BenchmarkGitDeferredReads(b *testing.B) {
	files := map[string]string{}
	for i := range 256 {
		files[fmt.Sprintf("src/f%03d.go", i)] = fmt.Sprintf("package app\nconst V%d = %d\n", i, i) + strings.Repeat("// fixture line\n", 128)
	}
	root, _, _ := gitFixture(b, files)
	for _, budget := range []int64{0, 4 << 20} {
		b.Run(fmt.Sprintf("%d_bytes", budget), func(b *testing.B) {
			opts := Options{Source: "git", Formats: true, Workers: 4, GitSharedReadBytes: budget}
			b.ReportAllocs()
			for b.Loop() {
				report, err := Scan(b.Context(), root, opts)
				if err != nil || report.Formats.Coverage.InspectedFiles != int64(len(files)) {
					b.Fatalf("incomplete fixture: %v", err)
				}
			}
		})
	}
}
