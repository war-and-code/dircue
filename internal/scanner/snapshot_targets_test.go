package scanner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/internal/targets"
)

func targetFixture(t testing.TB) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "lib"), 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		if err := os.WriteFile(filepath.Join(root, "lib", fmt.Sprintf("%02d.jar", i)), []byte("opaque artifact"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}
func TestSnapshotTargetsPopulationAndWorkerParity(t *testing.T) {
	root := targetFixture(t)
	var previous []byte
	for _, workers := range []int{1, 8, 2} {
		observer := &SnapshotTargets{Limits: targets.Limits{Rows: 40}}
		_, err := Scan(context.Background(), root, Options{Source: "directory", Workers: workers, Targets: observer, SharedReads: true})
		if err != nil {
			t.Fatal(err)
		}
		r := observer.Report
		if len(r.Entries) != 40 || r.Coverage.Enumeration != "complete" || r.Coverage.Identity != "complete" {
			t.Fatalf("%+v", r.Coverage)
		}
		uninspected := 0
		for _, e := range r.Entries {
			if e.Inspection.Status == "uninspected" {
				uninspected++
			}
		}
		if uninspected != 8 {
			t.Fatalf("uninspected=%d", uninspected)
		}
		b, _ := json.Marshal(r)
		if previous != nil && !bytes.Equal(previous, b) {
			t.Fatal("worker-dependent inventory")
		}
		previous = b
	}
}
func TestSnapshotTargetsLimitsCannotEstablishAbsence(t *testing.T) {
	root := targetFixture(t)
	for _, tree := range []int{10, 0} {
		observer := &SnapshotTargets{Limits: targets.Limits{Rows: 10}}
		_, err := Scan(context.Background(), root, Options{Source: "directory", MaxTreeSize: tree, Targets: observer})
		if err != nil {
			t.Fatal(err)
		}
		if observer.Report.Coverage.Enumeration != "partial" {
			t.Fatalf("limited tree=%d claimed completeness: %+v", tree, observer.Report)
		}
	}
}
func TestSnapshotTargetsManifestDoesNotHideLooseInputs(t *testing.T) {
	root := targetFixture(t)
	os.WriteFile(filepath.Join(root, "pom.xml"), []byte(`<project><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>x</artifactId><version>1</version></project>`), 0600)
	observer := &SnapshotTargets{}
	_, err := Scan(context.Background(), root, Options{Source: "directory", Targets: observer, ResolutionUnits: true})
	if err != nil {
		t.Fatal(err)
	}
	archives := 0
	for _, e := range observer.Report.Entries {
		if e.Kind == "archive" {
			archives++
		}
	}
	if archives != 40 {
		t.Fatalf("archives=%d", archives)
	}
}
func BenchmarkSnapshotTargets(b *testing.B) {
	root := targetFixture(b)
	for _, enabled := range []bool{false, true} {
		b.Run(fmt.Sprintf("enabled=%v", enabled), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				opts := Options{Source: "directory", Workers: 1, SharedReads: true}
				if enabled {
					opts.Targets = &SnapshotTargets{}
				}
				if _, err := Scan(context.Background(), root, opts); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestSnapshotTargetsActualSelectedReadBounds(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{"input.jar": "12345678", "empty.jar": ""})
	for _, source := range []string{"git", "directory"} {
		for _, strict := range []bool{false, true} {
			observer := &SnapshotTargets{Limits: targets.Limits{FileBytes: 4}}
			opts := Options{Source: source, Targets: observer, SharedReads: true}
			if strict {
				opts.MaxFileBytes = 4
			}
			_, err := Scan(context.Background(), root, opts)
			if err != nil {
				t.Fatal(err)
			}
			if len(observer.Report.Entries) != 2 {
				t.Fatal(observer.Report)
			}
			empty, input := observer.Report.Entries[0], observer.Report.Entries[1]
			if empty.Identity.Status != "complete" || empty.Identity.Bytes != 0 {
				t.Fatal("empty", empty)
			}
			if strict {
				if input.Identity.Status != "uninspected" || input.Inspection.Reason != "file_too_large" || observer.Report.Coverage.HashBytes != 0 || observer.Report.Coverage.InspectionBytes != 0 || observer.Report.Coverage.Enumeration != "partial" {
					t.Fatal(source, input, observer.Report.Coverage)
				}
			} else {
				if input.Identity.Status != "prefix" || input.Identity.Bytes != 4 || input.Inspection.Metadata.BytesRead != 4 {
					t.Fatal(source, input)
				}
			}
			if err := targets.Validate(observer.Report, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
}
func TestSnapshotTargetsSkippedScopes(t *testing.T) {
	root, repo, _ := gitFixture(t, map[string]string{"real.jar": "opaque artifact"})
	if err := os.Symlink("real.jar", filepath.Join(root, "link.jar")); err != nil {
		t.Skip(err)
	}
	commitFixture(t, root, repo)
	for _, source := range []string{"git", "directory"} {
		observer := &SnapshotTargets{}
		_, err := Scan(context.Background(), root, Options{Source: source, Targets: observer})
		if err != nil {
			t.Fatal(err)
		}
		if len(observer.Report.Entries) != 1 || observer.Report.Coverage.Enumeration != "partial" || observer.Report.Omissions["non_regular_or_unreadable"] != 1 {
			t.Fatal(source, observer.Report)
		}
	}
	root = fixtures(t, map[string]string{".venv/pyvenv.cfg": "home=/usr/bin", ".venv/lib/hidden.jar": "opaque"})
	observer := &SnapshotTargets{}
	_, err := Scan(context.Background(), root, Options{Source: "directory", Targets: observer, SummarizeTrees: true})
	if err != nil {
		t.Fatal(err)
	}
	if observer.Report.Coverage.Enumeration != "partial" || observer.Report.Omissions["summarized_tree"] != 1 {
		t.Fatal(observer.Report)
	}
	observer = &SnapshotTargets{}
	observer.add(&job{path: "bad\xff.jar", size: 1}, "")
	if err := observer.finish(t.Context(), nil, Options{}, &profile.Report{}, nil); err != nil {
		t.Fatal(err)
	}
	if observer.Report.Omissions["invalid_path"] != 1 || observer.Report.Coverage.Enumeration != "partial" {
		t.Fatal(observer.Report)
	}
}
func TestSnapshotTargetsExtensionlessSignaturesAndManifestNames(t *testing.T) {
	root := fixtures(t, map[string]string{"empty-archive": "PK\x05\x06" + string(make([]byte, 18)), "compressed": "7z\xbc\xaf\x27\x1c", "Makefile": "all:\n\ttrue\n", "Pipfile": "[packages]\n", "pubspec.yaml": "name: app\n", ".Dockerfile": "FROM scratch\n", "app.Containerfile": "FROM scratch\n"})
	observer := &SnapshotTargets{}
	_, err := Scan(t.Context(), root, Options{Source: "directory", Targets: observer})
	if err != nil {
		t.Fatal(err)
	}
	if len(observer.Report.Entries) != 7 {
		t.Fatalf("missing independently named/signature candidates: %+v", observer.Report.Entries)
	}
	if err := targets.Validate(observer.Report, nil); err != nil {
		t.Fatal(err)
	}
}

func TestVendoredExecutableArchive(t *testing.T) {
	root := fixtures(t, map[string]string{"vendor/bundle": "PK\x05\x06" + string(make([]byte, 18))})
	if err := os.Chmod(filepath.Join(root, "vendor", "bundle"), 0755); err != nil {
		t.Fatal(err)
	}
	observer := &SnapshotTargets{}
	if _, err := Scan(t.Context(), root, Options{Source: "directory", Targets: observer, SharedReads: true}); err != nil {
		t.Fatal(err)
	}
	rows := observer.Report.Entries
	if len(rows) != 1 || rows[0].Kind != "archive" || rows[0].Membership == "" {
		t.Fatal(rows)
	}
}

func TestSnapshotTargetsOCIRequiresLayout(t *testing.T) {
	root := fixtures(t, map[string]string{
		"docs/index.json": "{}", "index.json": "{}", "oci-layout": "{}", "blobs/sha256/a": "x",
		"nested/oci-layout": "{}", "nested/index.json": "{}", "nested/blobs/sha256/b": "x",
		"nested/sub/index.json": "{}", "orphan/blobs/sha256/c": "x", "orphan/index.json": "PK\x03\x04",
	})
	observer := &SnapshotTargets{}
	if _, err := Scan(t.Context(), root, Options{Source: "directory", Targets: observer}); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range observer.Report.Entries {
		got[e.Path] = e.Kind
	}
	for _, p := range []string{"index.json", "blobs/sha256/a", "nested/index.json", "nested/blobs/sha256/b"} {
		if got[p] != "oci_component" {
			t.Fatal(got)
		}
	}
	for _, p := range []string{"docs/index.json", "nested/sub/index.json", "orphan/blobs/sha256/c"} {
		if got[p] != "" {
			t.Fatal(got)
		}
	}
	if got["orphan/index.json"] != "archive" {
		t.Fatal("archive signature lost", got)
	}
	if err := targets.Validate(observer.Report, nil); err != nil {
		t.Fatal(err)
	}
}
