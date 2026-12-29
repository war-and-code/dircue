package scanner

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/internal/resolution"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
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

func TestAdaptersRecoverSkippedDeclarationsWithoutRetryingReads(t *testing.T) {
	for _, failed := range []bool{false, true} {
		var inv resolutionInventory
		collector := declarations.New("directory", "", 0)
		collector.SetErrorPolicy("continue")
		// Earlier manifests in another family fill the declaration prefix.
		if !failed {
			for i := range declarations.MaxDocuments {
				name := fmt.Sprintf("a%04d/go.mod", i)
				j := job{path: name, size: 9, read: func(int64) ([]byte, int64, error) { return []byte("module m\n"), 9, nil }}
				collector.Add(name, declarationCandidate(nil, j))
			}
		}
		reads := 0
		j := job{path: "z/package.json", size: 2, read: func(int64) ([]byte, int64, error) {
			reads++
			if failed && reads == 1 {
				return nil, 0, os.ErrPermission
			}
			return []byte("{}"), 2, nil
		}}
		c := declarationCandidate(nil, j)
		inv.observe(result{path: j.path, selectedJob: &j, declarationSelected: true, declarationFile: c}, 0)
		collector.Add(j.path, c)
		decl, err := collector.Finish(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !failed && reads != 0 {
			t.Fatal("fixture did not exceed declaration prefix")
		}
		report := &profile.Report{Declarations: decl, ResolutionUnits: inv.finish(decl)}
		if err := inv.extend(t.Context(), nil, Options{}, report); err != nil {
			t.Fatal(err)
		}
		units := report.ResolutionUnits.Units
		if reads != 1 || len(units) != 1 || (units[0].Fingerprint.Status == "complete") == failed {
			t.Fatalf("failed=%v reads=%d units=%+v", failed, reads, units)
		}
	}
}

func TestLargeLocksDoNotConsumeManifestRetention(t *testing.T) {
	var inv resolutionInventory
	lock := append([]byte(`{"lockfileVersion":3,"packages":{"":{}}}`), bytes.Repeat([]byte(" "), 6<<20)...)
	for i := range 3 {
		for name, body := range map[string][]byte{"package.json": []byte("{}"), "package-lock.json": lock} {
			file := fmt.Sprintf("app%d/%s", i, name)
			inv.observe(result{path: file, selectedJob: &job{path: file, size: int64(len(body)), read: func(int64) ([]byte, int64, error) { return body, int64(len(body)), nil }}}, 0)
		}
	}
	pool := inv.pools["node"]
	report := &profile.Report{ResolutionUnits: inv.finish(&declarations.Report{Status: "complete"})}
	if err := inv.extend(t.Context(), nil, Options{}, report); err != nil {
		t.Fatal(err)
	}
	if pool.bytes != 6 || pool.lockBytes != 3*int64(len(lock)) || !report.ResolutionUnits.InventoryComplete || len(report.ResolutionUnits.Units) != 3 {
		t.Fatal("incorrect byte accounting")
	}
	for _, o := range pool.adapters {
		if strings.HasSuffix(o.file.Path, "package-lock.json") && o.file.Data != nil {
			t.Fatal("retained lock bytes")
		}
	}
	for _, u := range report.ResolutionUnits.Units {
		if u.Fingerprint.Status != "complete" || len(u.Inputs) != 2 || u.Inputs[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256(lock)) {
			t.Fatalf("bad lock identity: %+v", u)
		}
	}
}

func TestBuildSrcOverflowIsIndependentOfArrivalOrder(t *testing.T) {
	for _, names := range [][]string{{"a", "b", "c"}, {"c", "b", "a"}} {
		var inv resolutionInventory
		inv.adapterLimits.MaxFiles = 1
		for _, root := range names {
			inv.observeAdapter(result{path: root + "/buildSrc/src/Deps.kt"})
		}
		if len(inv.buildSrc) != 0 || inv.adapterLimits.Omitted["gradle"] != "buildSrc" {
			t.Fatalf("unstable buildSrc evidence for %v: %v %v", names, inv.buildSrc, inv.adapterLimits.Omitted)
		}
	}
}

func TestPythonTextPrefixAfterManifestSelection(t *testing.T) {
	// Primary manifests take priority, leaving space for the first two
	// includes. Exercise both a full text heap and a shorter unsorted slice.
	for _, count := range []int{6, 10, 12} {
		var first *mapdoc.ResolutionReport
		for offset := range count {
			var inv resolutionInventory
			inv.adapterLimits.MaxFiles = 10
			add := func(name, body string) {
				inv.observeAdapter(result{path: name, selectedJob: &job{path: name, size: int64(len(body)), read: func(int64) ([]byte, int64, error) {
					return []byte(body), int64(len(body)), nil
				}}})
			}
			for i := range count {
				add(fmt.Sprintf("%c_inc.txt", 'a'+(i+offset)%count), "requests\n")
			}
			add("requirements.txt", "-r a_inc.txt\n-c b_inc.txt\n")
			for i := range 7 {
				add(fmt.Sprintf("%d/pyproject.toml", i), "[project]\nname='example'\n")
			}
			report := &profile.Report{ResolutionUnits: inv.finish(&declarations.Report{Status: "complete"})}
			if err := inv.extend(t.Context(), nil, Options{}, report); err != nil {
				t.Fatal(err)
			}
			got := report.ResolutionUnits
			if inv.adapterLimits.FirstOmittedText != "c_inc.txt" {
				t.Fatalf("count=%d offset=%d: first omitted %q", count, offset, inv.adapterLimits.FirstOmittedText)
			}
			idx := slices.IndexFunc(got.Units, func(u mapdoc.ResolutionUnit) bool { return u.ID == "python:requirements.txt" })
			if idx < 0 || got.Units[idx].Fingerprint.Status != "complete" || len(got.Units[idx].Inputs) != 3 {
				t.Fatalf("count=%d offset=%d: missing retained includes", count, offset)
			}
			if first != nil && !reflect.DeepEqual(first, got) {
				t.Fatalf("count=%d offset=%d: inventory changed with arrival order", count, offset)
			}
			first = got
		}
	}
}

func TestMigrationDeferredSelectionAndScopedLimits(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		for _, anchor := range []string{"", "app/flyway.conf"} {
			inv := resolutionInventory{adapterLimits: resolution.AdapterLimits{MaxFiles: 2}}
			names := []string{"app/db/migration/V1.sql", "app/db/migration/V2.sql", "unrelated/migrations/a.sql"}
			if anchor != "" {
				names = append(names, anchor)
			}
			if reverse {
				slices.Reverse(names)
			}
			var reads []string
			for _, name := range names {
				inv.observe(result{path: name, selectedJob: &job{path: name, size: 0, read: func(int64) ([]byte, int64, error) { reads = append(reads, name); return nil, 0, nil }}}, 0)
			}
			r := &profile.Report{ResolutionUnits: inv.finish(&declarations.Report{Status: "complete"})}
			if err := inv.extend(t.Context(), nil, Options{}, r); err != nil {
				t.Fatal(err)
			}
			if anchor == "" {
				if len(reads) != 0 || !r.ResolutionUnits.InventoryComplete {
					t.Fatalf("no anchor reverse=%v reads=%v report=%+v", reverse, reads, r.ResolutionUnits)
				}
			} else {
				if !r.ResolutionUnits.InventoryComplete || len(r.ResolutionUnits.Units) != 1 || !slices.Contains(r.ResolutionUnits.Units[0].ReasonCodes, "migration_input_limit") {
					t.Fatalf("anchor reverse=%v reads=%v report=%+v", reverse, reads, r.ResolutionUnits)
				}
				for _, name := range reads {
					if strings.HasPrefix(name, "unrelated/") {
						t.Fatalf("unrelated input read: %v", reads)
					}
				}
			}
		}
	}
}

func TestMigrationGitDirectoryParityAndUnrelatedOverflow(t *testing.T) {
	files := map[string]string{"app/flyway.conf": "", "app/db/migration/V1.sql": "select 1;", "app/liquibase.properties": "", "app/db.changelog-master.xml": "<x/>"}
	for i := 0; i < 15; i++ {
		files[fmt.Sprintf("other/migrations/%02d.sql", i)] = "select 1;"
	}
	dir, _, commit := gitFixture(t, files)
	var first *mapdoc.ResolutionReport
	for _, source := range []string{"directory", "git"} {
		opts := Options{Source: source, ResolutionUnits: true, ResolutionMaxFiles: 4}
		if source == "git" {
			opts.Revision = commit.String()
		}
		report, err := Scan(t.Context(), dir, opts)
		if err != nil {
			t.Fatal(err)
		}
		r := report.ResolutionUnits
		if !r.InventoryComplete || len(r.Units) != 2 {
			t.Fatalf("%s: %+v", source, r)
		}
		for _, u := range r.Units {
			if slices.Contains(u.ReasonCodes, "migration_input_limit") {
				t.Fatalf("unrelated overflow qualified %s: %+v", source, u)
			}
		}
		if first != nil && !reflect.DeepEqual(first, r) {
			t.Fatalf("directory and Git differ: %+v %+v", first, r)
		}
		first = r
	}
}
