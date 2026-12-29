package dircuemap_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/mapdiff"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func writeInventoryFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, contents := range files {
		filename := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(filename), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func buildInventory(t *testing.T, root string, opts dircuemap.Options) mapdoc.Document {
	t.Helper()
	opts.ResolutionUnits = true
	doc, err := dircuemap.Build(t.Context(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	data, err := mapdoc.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := mapdoc.UnmarshalStrict(data)
	if err != nil {
		t.Fatalf("strict saved-map round trip: %v", err)
	}
	if !reflect.DeepEqual(doc.ResolutionUnits, restored.ResolutionUnits) {
		t.Fatal("resolution inventory changed on round trip")
	}
	if restored.ResolutionUnits == nil {
		t.Fatal("missing resolution inventory")
	}
	return restored
}

func inventoryUnit(t *testing.T, doc mapdoc.Document, id string) mapdoc.ResolutionUnit {
	t.Helper()
	for _, u := range doc.ResolutionUnits.Units {
		if u.ID == id {
			return u
		}
	}
	t.Fatalf("unit %q missing: %+v", id, doc.ResolutionUnits)
	return mapdoc.ResolutionUnit{}
}

func TestAdapterLimitsIsolateFamiliesEndToEnd(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configure func(*dircuemap.Options)
		files     func(map[string]string)
	}{
		{"work", func(o *dircuemap.Options) { o.ResolutionWork = 80 }, func(files map[string]string) {
			for i := 0; i < 30; i++ {
				files[fmt.Sprintf("dotnet/p%02d.csproj", i)] = "<Project/>"
			}
		}},
		{"files", func(o *dircuemap.Options) { o.ResolutionMaxFiles = 2 }, func(files map[string]string) {
			for i := 0; i < 4; i++ {
				files[fmt.Sprintf("dotnet/p%02d.csproj", i)] = "<Project/>"
			}
		}},
		{"bytes", func(o *dircuemap.Options) { o.ResolutionMaxBytes = 128 }, func(files map[string]string) {
			files["dotnet/app.csproj"] = "<Project><!--" + strings.Repeat("x", 160) + "--></Project>"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			files := map[string]string{
				"java/pom.xml": `<project><modelVersion>4.0.0</modelVersion>
					<groupId>x</groupId><artifactId>x</artifactId><version>1</version>
					<dependencies><dependency><groupId>org.example</groupId>
					<artifactId>lib</artifactId><version>1</version></dependency></dependencies>
				</project>`,
				"go/go.mod":         "module example.com/x\ngo 1.23\n",
				"node/package.json": `{"name":"x"}`,
			}
			tc.files(files)
			writeInventoryFiles(t, root, files)
			opts := dircuemap.Options{Source: "directory", NamespacePatterns: []string{"maven:org.example"}}
			tc.configure(&opts)
			limited := buildInventory(t, root, opts)
			if limited.ResolutionUnits.InventoryComplete {
				t.Fatal("expected incomplete inventory")
			}
			affected := false
			for _, u := range limited.ResolutionUnits.Units {
				if u.Ecosystem == "nuget" && u.Fingerprint.Status == "partial" {
					affected = true
				}
			}
			if !affected && len(limited.ResolutionUnits.Unassigned) == 0 {
				t.Fatal("affected NuGet family did not report partial or unassigned evidence")
			}
			for _, id := range []string{"maven:java/pom.xml", "go:go/go.mod", "npm:node/package.json"} {
				u := inventoryUnit(t, limited, id)
				if u.Fingerprint.Status != "complete" || u.Fingerprint.Digest == "" {
					t.Errorf("unrelated family downgraded: %+v", u)
				}
			}
			ns := inventoryUnit(t, limited, "maven:java/pom.xml").NamespaceEvidence
			if ns == nil || ns.Status != "complete" || len(ns.Matches) != 1 || ns.Matches[0].Coordinate != "org.example:lib:1" {
				t.Fatalf("unrelated family affected namespace evidence: %+v", ns)
			}
			full := buildInventory(t, root, dircuemap.Options{Source: "directory", NamespacePatterns: opts.NamespacePatterns})
			if !reflect.DeepEqual(ns, inventoryUnit(t, full, "maven:java/pom.xml").NamespaceEvidence) {
				t.Fatal("namespace evidence changed with unrelated limits")
			}
			if !full.ResolutionUnits.InventoryComplete {
				t.Fatal("default limits should cover fixture")
			}
			id := "nuget:dotnet/p00.csproj"
			if tc.name == "bytes" {
				id = "nuget:dotnet/app.csproj"
			}
			if u := inventoryUnit(t, full, id); u.Fingerprint.Status != "complete" {
				t.Fatalf("raised budget did not restore completeness: %+v", u)
			}
		})
	}
}

func TestSourceWideOmissionQualifiesEveryFamily(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{"a/pom.xml": "<project><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>x</artifactId><version>1</version></project>", "b/go.mod": "module example.com/x\ngo 1.23\n", "c/package.json": `{"name":"x"}`}
	for i := 0; i < 30; i++ {
		files[fmt.Sprintf("z%02d.txt", i)] = "x"
	}
	writeInventoryFiles(t, root, files)
	doc := buildInventory(t, root, dircuemap.Options{Source: "directory", MaxFiles: 10})
	if doc.ResolutionUnits.InventoryComplete {
		t.Fatal("source omission reported complete")
	}
	if len(doc.ResolutionUnits.Units) != 0 {
		t.Fatalf("tree-size preflight should omit the full inventory: %+v", doc.ResolutionUnits)
	}
}

func TestSourceOnlyMarkersInGitAndDirectory(t *testing.T) {
	for _, source := range []string{"directory", "git"} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			files := map[string]string{"settings.gradle.kts": `rootProject.name = "sample"`, "build.gradle.kts": "plugins {}\n", "buildSrc/src/main/kotlin/Deps.kt": "object Deps {}\n", "go.mod": "module example.com/x\ngo 1.23\n", "vendor/modules.txt": "# example.com/dep v1.0.0\n"}
			writeInventoryFiles(t, root, files)
			if source == "git" {
				for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull, "commit", "-qm", "fixture"}} {
					cmd := exec.Command("git", args...)
					cmd.Dir = root
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("git %v: %v: %s", args, err, out)
					}
				}
			}
			before := buildInventory(t, root, dircuemap.Options{Source: source})
			gradle := inventoryUnit(t, before, "gradle:settings.gradle.kts")
			if gradle.Fingerprint.Status != "partial" || !slices.Contains(gradle.ReasonCodes, "gradle_buildsrc_uninspected") {
				t.Errorf("source-only buildSrc missed: %+v", gradle)
			}
			goUnit := inventoryUnit(t, before, "go:go.mod")
			if !slices.ContainsFunc(goUnit.Inputs, func(i mapdoc.ResolutionInput) bool { return i.Path == "vendor/modules.txt" }) {
				t.Fatalf("vendor metadata missing: %+v", goUnit)
			}
			if goUnit.Fingerprint.Status != "complete" {
				t.Fatalf("vendor fingerprint incomplete: %+v", goUnit)
			}
			if source == "directory" {
				writeInventoryFiles(t, root, map[string]string{"vendor/modules.txt": "# modified\n"})
				after := buildInventory(t, root, dircuemap.Options{Source: source})
				if inventoryUnit(t, after, "go:go.mod").Fingerprint.Digest == goUnit.Fingerprint.Digest {
					t.Fatal("vendor metadata edit did not change fingerprint")
				}
			}
		})
	}
}

func TestConfigurableLockfileLimitEndToEnd(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{"package.json": `{"name":"x"}`, "package-lock.json": `{"name":"x","lockfileVersion":3,"packages":{"":{"name":"x"}}}`, "go.mod": "module example.com/x\ngo 1.23\n"})
	opts := dircuemap.Options{Source: "directory", ResolutionLockfileBytes: 8}
	limited := buildInventory(t, root, opts)
	npm := inventoryUnit(t, limited, "npm:package.json")
	if npm.Fingerprint.Status != "partial" {
		t.Fatalf("small lockfile limit ignored: %+v", npm)
	}
	goUnit := inventoryUnit(t, limited, "go:go.mod")
	if goUnit.Fingerprint.Status != "complete" {
		t.Fatalf("lockfile limit crossed families: %+v", goUnit)
	}
	opts.ResolutionLockfileBytes = 1024
	restored := buildInventory(t, root, opts)
	if npm := inventoryUnit(t, restored, "npm:package.json"); npm.Fingerprint.Status != "complete" {
		t.Fatalf("raising lockfile limit did not restore fingerprint: %+v", npm)
	}
}

func TestLinkBudgetsAlwaysProduceReadableMaps(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"pom.xml":                  `<project><groupId>g</groupId><artifactId>p</artifactId><version>1</version><packaging>pom</packaging><modules><module>child</module></modules><dependencyManagement><dependencies><dependency><groupId>g</groupId><artifactId>bom</artifactId><type>pom</type><scope>import</scope><version>1</version></dependency></dependencies></dependencyManagement></project>`,
		"child/pom.xml":            `<project><parent><groupId>g</groupId><artifactId>p</artifactId><version>1</version></parent><artifactId>child</artifactId><dependencies><dependency><groupId>g</groupId><artifactId>lib</artifactId></dependency></dependencies></project>`,
		"bom/pom.xml":              `<project><groupId>g</groupId><artifactId>bom</artifactId><version>1</version><packaging>pom</packaging><dependencyManagement><dependencies><dependency><groupId>g</groupId><artifactId>lib</artifactId><version>2</version></dependency></dependencies></dependencyManagement></project>`,
		"app/App.csproj":           `<Project><ItemGroup><PackageReference Include="Example.Lib"/></ItemGroup></Project>`,
		"Directory.Packages.props": `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="Example.Lib" Version="1.0.0"/></ItemGroup></Project>`,
		"app/packages.lock.json":   `{"version":2,"dependencies":{"net8.0":{"Example.Lib":{"type":"Direct","requested":"[1.0.0, )","resolved":"1.1.0"}}}}`,
	})
	for work := 1; work <= 40; work++ {
		t.Run(fmt.Sprint(work), func(t *testing.T) {
			doc := buildInventory(t, root, dircuemap.Options{Source: "directory", ResolutionWork: work, NamespacePatterns: []string{"maven:g", "nuget:example.*"}})
			if work == 40 {
				u := inventoryUnit(t, doc, "maven:pom.xml")
				if u.MavenManagement == nil || len(u.MavenManagement.Declarations) != 1 || len(u.MavenManagement.Declarations[0].Candidates) != 1 || len(u.MavenManagement.Declarations[0].Candidates[0].Chain) != 2 {
					t.Fatalf("expected parent and BOM chain: %+v", u.MavenManagement)
				}
			}
		})
	}
}

func TestCargoManifestOmissionsAndWorkers(t *testing.T) {
	root := t.TempDir()
	const manifest = "[package]\nname='x'\nversion='1.0.0'\n[dependencies]\nexample='1'\n"
	writeInventoryFiles(t, root, map[string]string{"a/Cargo.toml": manifest, "z/Cargo.toml": manifest})
	for _, workers := range []int{1, 8} {
		doc := buildInventory(t, root, dircuemap.Options{Source: "directory", Workers: workers, NamespacePatterns: []string{"cargo:example"}, ResolutionMaxFiles: 1})
		r := doc.ResolutionUnits
		if r.InventoryComplete || r.OmittedManifests != 1 || len(r.Units) != 1 || r.Units[0].ID != "cargo:a/Cargo.toml" || r.Units[0].NamespaceEvidence.Status != "partial" {
			t.Fatalf("workers %d: %+v", workers, r)
		}
	}
}

func TestNuGetNamespacePreservesItemRoleAndSource(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"App.csproj":          `<Project><ItemGroup><PackageReference Include="Example.Real"/><PackageVersion Include="Example.Managed" Version="1.0.0"/><PackageReference Include="Example.False@bad"/><PackageReference Remove="Example.Removed"/></ItemGroup></Project>`,
		"packages.App.config": `<packages><package id="Example.Legacy" version="1.0.0"/></packages>`,
	})
	doc := buildInventory(t, root, dircuemap.Options{Source: "directory", NamespacePatterns: []string{"nuget:Example.*"}})
	ns := inventoryUnit(t, doc, "nuget:App.csproj").NamespaceEvidence
	if ns == nil || ns.Status != "partial" || len(ns.Matches) != 3 {
		t.Fatalf("unexpected matches: %+v", ns)
	}
	got := make(map[string]string)
	for _, m := range ns.Matches {
		got[m.Coordinate] = m.Manifest + " " + m.Kind
	}
	want := map[string]string{"Example.Real": "App.csproj package-reference", "Example.Managed": "App.csproj package-version", "Example.Legacy": "packages.App.config package-reference"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestBunPackageNamespaceAndCargoFingerprintVersions(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"package.json": `{"packageManager":"bun@1.2.0","dependencies":{"@example/core":"1"}}`,
		"bun.lock":     "{}",
		"Cargo.toml":   "[package]\nname='app'\nversion='1.0.0'\n",
	})
	d := buildInventory(t, root, dircuemap.Options{Source: "directory", NamespacePatterns: []string{"npm:@example/*"}})
	bun := inventoryUnit(t, d, "bun:package.json")
	if ns := bun.NamespaceEvidence; ns == nil || len(ns.Matches) != 1 || ns.Matches[0].Manifest != "package.json" {
		t.Fatalf("Bun namespace evidence: %+v", ns)
	}
	cargo := inventoryUnit(t, d, "cargo:Cargo.toml")
	if cargo.Fingerprint.Status != "complete" {
		t.Fatalf("Cargo v2 fingerprint: %+v", cargo)
	}
	cargo.AdapterVersion = "cargo-local-inputs-v1"
	d.ResolutionUnits.Units = []mapdoc.ResolutionUnit{cargo}
	for _, rules := range []string{"multi-ecosystem-local-inputs-v1", "multi-ecosystem-local-inputs-v2"} {
		d.ResolutionUnits.RuleSet = rules
		if err := mapdoc.Validate(d); err == nil || !strings.Contains(err.Error(), "legacy Cargo") {
			t.Fatalf("%s: expected rejection of legacy Cargo fingerprint, got %v", rules, err)
		}
	}
}

func TestCargoConfigAndNamespaceRoundTrip(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"rust/Cargo.toml":         "[workspace]\nmembers=['app']\n",
		"rust/app/Cargo.toml":     "[package]\nname='app'\nversion='1.0.0'\nbuild='build.rs'\n[dependencies]\nacme_core='1'\n",
		"rust/app/build.rs":       "fn main() {}",
		"rust/.cargo/config.toml": "[source.crates-io]\nreplace-with='private-replacement'\n",
		"rust/app/.cargo/config":  "[net]\noffline=true\n",
		"other/Cargo.toml":        "[package]\nname='other'\nversion='1.0.0'\n",
	})
	opts := dircuemap.Options{Source: "directory", NamespacePatterns: []string{"cargo:acme-*"}}
	doc := buildInventory(t, root, opts)
	u := inventoryUnit(t, doc, "cargo:rust/Cargo.toml")
	if u.Fingerprint.Status != "partial" || u.Fingerprint.Digest != "" || !slices.Contains(u.ReasonCodes, "cargo_configuration_unevaluated") || len(u.NamespaceEvidence.Matches) != 1 {
		t.Fatalf("%+v", u)
	}
	for _, file := range []string{"rust/.cargo/config.toml", "rust/app/.cargo/config"} {
		if !slices.ContainsFunc(u.Inputs, func(i mapdoc.ResolutionInput) bool {
			return i.Path == file && i.SHA256 != "" && slices.Contains(i.Roles, "cargo-config")
		}) {
			t.Fatalf("missing %s in %+v", file, u.Inputs)
		}
	}
	if other := inventoryUnit(t, doc, "cargo:other/Cargo.toml"); other.Fingerprint.Status != "complete" {
		t.Fatalf("unrelated configuration leaked: %+v", other)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.email=test@example.invalid", "-c", "user.name=Tester", "commit", "-qm", "fixture"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	opts.Source = "git"
	opts.Workers = 1
	if gitDoc := buildInventory(t, root, opts); !reflect.DeepEqual(gitDoc.ResolutionUnits, doc.ResolutionUnits) {
		t.Fatalf("directory and Git inventories differ: %+v / %+v", doc.ResolutionUnits, gitDoc.ResolutionUnits)
	}
}

func TestUnanchoredMigrationOverflowPreservesMavenComparison(t *testing.T) {
	root := t.TempDir()
	opts := dircuemap.Options{Source: "directory", ResolutionMaxFiles: 10}
	writeInventoryFiles(t, root, map[string]string{"pom.xml": `<project><modelVersion>4.0.0</modelVersion><groupId>example</groupId><artifactId>app</artifactId><version>1</version></project>`})
	base := buildInventory(t, root, opts)
	files := map[string]string{}
	for i := range 15 {
		files[fmt.Sprintf("db/migration/V%d__change.sql", i)] = "select 1;"
		files[fmt.Sprintf("unrelated/db.changelog-%d.xml", i)] = "<x/>"
	}
	writeInventoryFiles(t, root, files)
	head := buildInventory(t, root, opts)
	comparison, err := mapdiff.Compare(base, head)
	if err != nil {
		t.Fatal(err)
	}
	r := comparison.ResolutionUnits
	if !head.ResolutionUnits.InventoryComplete || r == nil || r.Uncertain || len(r.Units) != 1 || r.Units[0].Status != "unchanged" {
		t.Fatalf("unanchored inputs affected Maven: %+v", r)
	}
}
