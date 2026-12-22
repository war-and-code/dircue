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
