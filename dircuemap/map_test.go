package dircuemap_test

import (
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestBuildOptions(t *testing.T) {
	root := t.TempDir()
	defaults, err := dircuemap.Build(t.Context(), root, dircuemap.DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	zero, err := dircuemap.Build(t.Context(), root, dircuemap.Options{})
	if err != nil || !reflect.DeepEqual(defaults, zero) {
		t.Fatalf("zero options differ from balanced defaults: %v", err)
	}
	if _, err := dircuemap.Build(t.Context(), filepath.Join(root, "missing"), dircuemap.Options{}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing path: %v", err)
	}
	for _, opts := range []dircuemap.Options{
		{Workers: -1}, {Workers: 1025}, {MaxFiles: -1}, {MaxFiles: 10_000_001}, {MaxFileBytes: -1}, {MaxFileBytes: math.MaxInt64},
		{GitCacheBytes: 1}, {GitCacheBytes: 2<<30 + 1}, {IntentObservations: -1}, {IntentObservations: 1_000_001},
		{DigestBytes: -2}, {DigestBytes: 1024}, {DigestFormat: "unknown"}, {DigestScope: "unknown"},
		{ResolutionWork: -1}, {ResolutionWork: 1_000_001},
		{ResolutionMaxFiles: -1}, {ResolutionMaxFiles: 16385}, {ResolutionMaxBytes: -1}, {ResolutionMaxBytes: 64<<20 + 1}, {ResolutionLockfileBytes: -1}, {ResolutionLockfileBytes: 32<<20 + 1},
		{Source: "unknown"}, {ErrorPolicy: "ignore"}, {Source: "directory", Revision: "HEAD"}, {Revision: "HEAD", Tree: "abc"}, {Revision: "HEAD:path"},
	} {
		if _, err := dircuemap.Build(t.Context(), root, opts); err == nil {
			t.Errorf("accepted invalid options %+v", opts)
		}
	}
}

func TestPartialOptionsUseBalancedDefaults(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "node_modules", "pkg"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "node_modules", "pkg", "package.json"), []byte(`{"name":"pkg"}`), 0600); err != nil {
		t.Fatal(err)
	}
	defaults := dircuemap.DefaultOptions()
	defaults.Source = "directory"
	defaults.ResolutionUnits = true
	partial := dircuemap.Options{Source: "directory", ResolutionUnits: true}
	want, err := dircuemap.Build(t.Context(), root, defaults)
	if err != nil {
		t.Fatal(err)
	}
	got, err := dircuemap.Build(t.Context(), root, partial)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("partial options differ: %v", err)
	}
	partial.DisableTreeSummary = true
	unsummarized, err := dircuemap.Build(t.Context(), root, partial)
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(got, unsummarized) {
		t.Fatal("disabling tree summary did not affect the result")
	}
	raw := dircuemap.Options{Source: "directory", DigestScope: "raw"}
	explicit := dircuemap.DefaultOptions()
	explicit.Source, explicit.DigestScope = "directory", "raw"
	got, err = dircuemap.Build(t.Context(), root, raw)
	if err != nil {
		t.Fatal(err)
	}
	want, err = dircuemap.Build(t.Context(), root, explicit)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("raw defaults differ: %v", err)
	}
}

func TestInvalidOptionsRejectedBeforePathInspection(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	for _, tc := range []struct {
		opts    dircuemap.Options
		message string
	}{
		{dircuemap.Options{Source: "invalid"}, "unknown source"},
		{dircuemap.Options{ErrorPolicy: "invalid"}, "unknown error policy"},
		{dircuemap.Options{MaxFileBytes: -1}, "MaxFileBytes"},
		{dircuemap.Options{MaxFileBytes: math.MaxInt64}, "MaxFileBytes"},
		{dircuemap.Options{Source: "directory", Revision: "HEAD"}, "require Git"},
		{dircuemap.Options{Revision: "HEAD", Tree: "abc"}, "mutually exclusive"},
		{dircuemap.Options{Revision: "HEAD:path"}, "rev:path"},
	} {
		_, err := dircuemap.Build(t.Context(), missing, tc.opts)
		if err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Errorf("%+v: %v", tc.opts, err)
		}
	}
}

func TestMavenInputQualifications(t *testing.T) {
	const managed = `<dependencyManagement><dependencies><dependency><groupId>g</groupId><artifactId>platform</artifactId><version>1</version><type>${type}</type><scope>${scope}</scope></dependency></dependencies></dependencyManagement>`
	const properties = `<properties><type>pom</type><scope>import</scope></properties>`
	const platform = `<project><groupId>g</groupId><artifactId>platform</artifactId><version>1</version></project>`
	root := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	opts := dircuemap.DefaultOptions()
	opts.ResolutionUnits = true
	opts.Source = "directory"
	opts.DigestScope = "off"
	build := func(body string) mapdoc.ResolutionUnit {
		t.Helper()
		write("app/pom.xml", "<project>"+body+"</project>")
		doc, err := dircuemap.Build(t.Context(), root, opts)
		if err != nil {
			t.Fatal(err)
		}
		r := doc.ResolutionUnits
		if !r.InventoryComplete || len(r.Units) < 2 || r.Units[0].ID != "maven:app/pom.xml" || r.Units[1].ID != "maven:platform/pom.xml" {
			t.Fatalf("inventory: %+v", r)
		}
		return r.Units[0]
	}
	write("platform/pom.xml", platform)
	before := build(properties + managed)
	if len(before.Inputs) != 2 || before.Fingerprint.Digest == "" || !slices.Contains(before.Inputs[1].Roles, "bom-import") {
		t.Fatalf("missing local BOM: %+v", before)
	}
	write("node_modules/tool/pom.xml", "malformed")
	write("package.json", "{")
	if after := build(properties + managed); !reflect.DeepEqual(before, after) {
		t.Fatalf("unrelated failure changed unit: %+v", after)
	}
	write("platform/pom.xml", platform+"\n")
	if after := build(properties + managed); after.Fingerprint.Digest == "" || after.Fingerprint.Digest == before.Fingerprint.Digest {
		t.Fatalf("missed changed BOM: %+v", after)
	}
	write("app/pom.xml", `<project><properties><scope>test</scope></properties><dependencies><dependency><groupId>org.postgresql</groupId><artifactId>postgresql</artifactId><scope>${scope}</scope></dependency></dependencies></project>`)
	doc, err := dircuemap.Build(t.Context(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range doc.Nodes {
		if node.Kind == mapdoc.NodeCapability {
			t.Fatal("interpolated test scope granted a runtime capability")
		}
	}
	for _, tc := range []struct{ body, reason string }{
		{managed, "conditional_or_unresolved_bom"},
		{`<dependencies><dependency><groupId>g</groupId><artifactId>lib</artifactId><scope>system</scope></dependency></dependencies>`, "local_artifact_uninspected"},
		{`<properties><scope>system</scope></properties><dependencies><dependency><groupId>g</groupId><artifactId>lib</artifactId><scope>${scope}</scope><systemPath>${basedir}/lib.jar</systemPath></dependency></dependencies>`, "local_artifact_uninspected"},
		{`<modules><module>unknown</module></modules>`, "local_target_uninspected"},
	} {
		u := build(tc.body)
		if u.Fingerprint.Digest != "" || !slices.Contains(u.ReasonCodes, tc.reason) {
			t.Errorf("expected %s: %+v", tc.reason, u)
		}
	}
}

func TestResolutionDoesNotFollowManifestSymlink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(t.TempDir(), "outside.xml")
	if err := os.WriteFile(target, []byte("<project/>"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "pom.xml")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	opts := dircuemap.DefaultOptions()
	opts.Source = "directory"
	opts.ResolutionUnits = true
	doc, err := dircuemap.Build(t.Context(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	got := doc.ResolutionUnits
	if got.InventoryComplete || len(got.Units) != 0 || len(got.Unassigned) != 1 || got.Unassigned[0].Reason != "manifest_nonregular" {
		t.Fatalf("symlink evidence: %+v", got)
	}
}

func TestSnapshotValidatesOptionsBeforeSource(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	for _, tt := range []struct {
		opts dircuemap.SnapshotOptions
		want string
	}{
		{dircuemap.SnapshotOptions{SuppressNames: true}, "requires shapes"},
		{dircuemap.SnapshotOptions{Metrics: true, MetricsScope: "invalid"}, "metrics scope"},
		{dircuemap.SnapshotOptions{Metrics: true, MetricsMaxFileBytes: -1}, "metrics max file bytes"},
		{dircuemap.SnapshotOptions{Lockfiles: true, LockfilesPerEcosystem: -1}, "lockfile limits"},
		{dircuemap.SnapshotOptions{Structure: &dircuemap.StructuralOptions{}}, "explicit worker path"},
	} {
		tt.opts.Map = dircuemap.DefaultOptions()
		if _, err := dircuemap.Snapshot(t.Context(), missing, tt.opts); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("want %q before source lookup, got %v", tt.want, err)
		}
	}
}

func TestCacheOverlapBeforeSourceTypeCheck(t *testing.T) {
	file := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	opts := dircuemap.DefaultOptions()
	opts.CacheDir = file
	_, buildErr := dircuemap.Build(t.Context(), file, opts)
	_, snapshotErr := dircuemap.Snapshot(t.Context(), file, dircuemap.SnapshotOptions{Map: opts})
	for _, err := range []error{buildErr, snapshotErr} {
		if err == nil || !strings.Contains(err.Error(), "cache directory") {
			t.Errorf("want cache overlap error, got %v", err)
		}
	}
}
