package scanner

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/war-and-code/dircue/internal/declarations"
	"github.com/war-and-code/dircue/internal/profile"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

func TestResolutionReusesLegacyAdapterBytes(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"app.csproj": "<Project/>", "build.gradle": "dependencies { implementation 'org.example:helper:1' }"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var first *mapdoc.ResolutionReport
	for _, combined := range []bool{false, true} {
		report, err := Scan(t.Context(), root, Options{Source: "directory", ResolutionUnits: true, Projects: combined})
		if err != nil {
			t.Fatal(err)
		}
		r := report.ResolutionUnits
		if len(r.Units) != 2 || r.Units[0].Fingerprint.Status != "complete" || r.Units[1].Fingerprint.Status != "complete" {
			t.Fatalf("combined=%v: %+v", combined, r)
		}
		if combined && !reflect.DeepEqual(r, first) {
			t.Fatalf("changed input evidence: %+v", r)
		}
		first = r
	}
}

func TestAdapterReadSelection(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		var inv resolutionInventory
		var reads []string
		paths := []string{"requirements.txt", "shared/first.in", "shared/second.txt", "unrelated.txt", "node_modules/ignored.txt", "out.txt"}
		if reverse {
			slices.Reverse(paths)
		}
		content := map[string]string{"requirements.txt": "-r shared/first.in\n", "shared/first.in": "-c second.txt\n", "shared/second.txt": "example<2\n"}
		for _, name := range paths {
			body := content[name]
			inv.observe(result{path: name, selectedJob: &job{path: name, size: int64(len(body)), read: func(int64) ([]byte, int64, error) {
				reads = append(reads, name)
				return []byte(body), int64(len(body)), nil
			}}}, 0)
		}
		r := &profile.Report{ResolutionUnits: inv.finish(&declarations.Report{Status: "complete"})}
		if err := inv.extend(t.Context(), nil, Options{}, r); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(reads, []string{"requirements.txt", "shared/first.in", "shared/second.txt"}) {
			t.Fatalf("reverse=%v reads=%v", reverse, reads)
		}
		if len(r.ResolutionUnits.Units) != 1 || len(r.ResolutionUnits.Units[0].Inputs) != 3 {
			t.Fatalf("incorrect include inventory: %+v", r.ResolutionUnits)
		}
	}
}

func TestAdapterCandidateLimitKeepsManifestPrefix(t *testing.T) {
	var forward, reverse resolutionInventory
	const count = declarations.MaxDocuments + 2
	for i := range count {
		forward.observe(result{path: fmt.Sprintf("%05d/package.json", i)}, 0)
		reverse.observe(result{path: fmt.Sprintf("%05d/package.json", count-1-i)}, 0)
	}
	var first *mapdoc.ResolutionReport
	for _, inv := range []*resolutionInventory{&forward, &reverse} {
		r := &profile.Report{ResolutionUnits: inv.finish(&declarations.Report{Status: "complete"})}
		if err := inv.extend(t.Context(), nil, Options{}, r); err != nil {
			t.Fatal(err)
		}
		got := r.ResolutionUnits
		if got.InventoryComplete || got.OmittedManifests != 2 || len(got.Units) != declarations.MaxDocuments || got.Units[0].ID != "npm:00000/package.json" || got.Units[len(got.Units)-1].ID != "npm:04095/package.json" {
			t.Fatalf("unstable candidate retention: %d units, %d omitted", len(got.Units), got.OmittedManifests)
		}
		if first != nil && !reflect.DeepEqual(first, got) {
			t.Fatal("arrival order changed bounded inventory")
		}
		first = got
	}
}

func TestAdapterDroppedIncludeIsNotMissing(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		var inv resolutionInventory
		names := []string{"requirements.txt", "z.in"}
		for i := range declarations.MaxDocuments - 1 {
			names = append(names, fmt.Sprintf("p%04d.in", i))
		}
		if reverse {
			slices.Reverse(names)
		}
		reads := 0
		for _, name := range names {
			body := []byte("-r z.in\n-r absent.in\n")
			inv.observe(result{path: name, selectedJob: &job{path: name, size: int64(len(body)), read: func(int64) ([]byte, int64, error) {
				reads++
				return body, int64(len(body)), nil
			}}}, 0)
		}
		report := &profile.Report{ResolutionUnits: inv.finish(&declarations.Report{Status: "complete"})}
		if err := inv.extend(t.Context(), nil, Options{}, report); err != nil {
			t.Fatal(err)
		}
		if reads != 1 || len(report.ResolutionUnits.Units) != 1 {
			t.Fatalf("reads=%d, units=%d", reads, len(report.ResolutionUnits.Units))
		}
		u := report.ResolutionUnits.Units[0]
		statuses := map[string]string{}
		for _, input := range u.Inputs {
			statuses[input.Path] = input.Status
		}
		if statuses["absent.in"] != "missing" || statuses["z.in"] != "adapter_limit" || u.Fingerprint.Digest != "" {
			t.Errorf("reverse=%t: lost omission evidence: %+v", reverse, u)
		}
	}
}

func BenchmarkAdapterSelection(b *testing.B) {
	for _, tc := range []struct {
		name, suffix string
		matching     bool
	}{
		{"source-only", ".go", false}, {"unrelated-text", ".txt", false}, {"requirements-with-include", ".txt", true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			const count = 2000
			files := make([]result, count)
			reads, total := 0, 0
			for i := range files {
				name := fmt.Sprintf("src/file-%04d%s", i, tc.suffix)
				body := []byte("example==1\n")
				if tc.matching && i == 0 {
					name = "requirements.txt"
					body = []byte("-r src/file-1999.txt\n")
				}
				files[i] = result{path: name, selectedJob: &job{path: name, size: int64(len(body)), read: func(int64) ([]byte, int64, error) {
					reads++
					total += len(body)
					return body, int64(len(body)), nil
				}}}
			}
			b.ReportAllocs()
			for b.Loop() {
				var inv resolutionInventory
				for _, v := range files {
					inv.observe(v, 0)
				}
				report := &profile.Report{ResolutionUnits: inv.finish(&declarations.Report{Status: "complete"})}
				if err := inv.extend(b.Context(), nil, Options{}, report); err != nil {
					b.Fatal(err)
				}
			}
			want := 0
			if tc.matching {
				want = 2
			}
			if reads != b.N*want {
				b.Fatalf("unexpected reads %d", reads)
			}
			b.ReportMetric(float64(reads)/float64(b.N), "reads/op")
			b.ReportMetric(float64(total)/float64(b.N), "read-bytes/op")
		})
	}
}
