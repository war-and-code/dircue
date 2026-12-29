package dircuemap_test

import (
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/mapdiff"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestSolutionAndGradleSelectedInputParity(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"App.slnx":       `<Solution><Project Path="src/App.csproj"/><Project Path="native/Other.vcxproj"/></Solution>`,
		"src/App.csproj": `<Project Sdk="Microsoft.NET.Sdk"/>`, "native/Other.vcxproj": "<Project/>",
		"settings.gradle.kts": `includeBuild("other")
dependencyResolutionManagement { versionCatalogs { create("corp") { from(files("catalogs/custom.toml")) } } }`,
		"build.gradle.kts": "", "buildSrc/build.gradle.kts": "", "other/settings.gradle.kts": "", "catalogs/custom.toml": "[libraries]\nlib='org.example:lib:1'\n",
	})
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull, "commit", "-qm", "fixture"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v: %s", err, out)
		}
	}
	var prior *mapdoc.ResolutionReport
	for _, source := range []string{"directory", "git"} {
		d := buildInventory(t, root, dircuemap.Options{Source: source, NamespacePatterns: []string{"gradle:org.example"}})
		if prior != nil && !reflect.DeepEqual(prior, d.ResolutionUnits) {
			t.Fatal("Git and directory facts differ")
		}
		prior = d.ResolutionUnits
		if len(prior.SolutionGroups) != 1 || len(prior.SolutionGroups[0].Members) != 2 || prior.SolutionGroups[0].Status != "partial" || !slices.Contains(prior.SolutionGroups[0].Reasons, "mixed_project_unmodeled") {
			t.Fatalf("groups: %+v", prior.SolutionGroups)
		}
		u := inventoryUnit(t, d, "gradle:settings.gradle.kts")
		for _, want := range []string{"catalogs/custom.toml", "other/settings.gradle.kts", "buildSrc/build.gradle.kts"} {
			if !slices.ContainsFunc(u.Inputs, func(i mapdoc.ResolutionInput) bool { return i.Path == want && i.Status == "complete" }) {
				t.Fatalf("%s missing %s: %+v", source, want, u.Inputs)
			}
		}
		if u.NamespaceEvidence == nil || len(u.NamespaceEvidence.Matches) != 1 || u.NamespaceEvidence.Matches[0].Manifest != "catalogs/custom.toml" {
			t.Fatalf("catalog %+v", u.NamespaceEvidence)
		}
	}
}

func TestUnrelatedTOMLDoesNotConsumeGradleSlots(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{"a.toml": "[data]", "b.toml": "[data]", "Cargo.toml": "[package]\nname='app'\nversion='1.0.0'\n", "build.gradle.kts": "", "settings.gradle.kts": ""})
	d := buildInventory(t, root, dircuemap.Options{Source: "directory", ResolutionMaxFiles: 2})
	u := inventoryUnit(t, d, "gradle:settings.gradle.kts")
	if u.Fingerprint.Status != "complete" || len(u.Inputs) != 2 {
		t.Fatalf("unrelated files affected Gradle %+v", u)
	}
}

func TestLargeSolutionInventoryRemainsValid(t *testing.T) {
	root := t.TempDir()
	var sln strings.Builder
	sln.WriteString("Microsoft Visual Studio Solution File, Format Version 12.00\n")
	for i := 0; i < 4097; i++ {
		fmt.Fprintf(&sln, "Project(\"{GUID}\") = \"P%d\", \"P%d.csproj\", \"{A%d}\"\n", i, i, i)
	}
	writeInventoryFiles(t, root, map[string]string{"Large.sln": sln.String()})
	d := buildInventory(t, root, dircuemap.Options{Source: "directory"})
	if len(d.ResolutionUnits.SolutionGroups) != 1 {
		t.Fatalf("groups: %+v", d.ResolutionUnits.SolutionGroups)
	}
	g := d.ResolutionUnits.SolutionGroups[0]
	if len(g.Members) > 4096 || g.Status != "partial" || !slices.Contains(g.Reasons, "solution_limit") {
		t.Fatalf("solution cap: %d %+v", len(g.Members), g.Reasons)
	}
}

func TestSolutionOnlyChangeIsCompared(t *testing.T) {
	root := t.TempDir()
	baseSolution := "Microsoft Visual Studio Solution File, Format Version 12.00\nProject(\"{GUID}\") = \"A\", \"A.csproj\", \"{A}\"\n"
	writeInventoryFiles(t, root, map[string]string{"App.sln": baseSolution, "A.csproj": "<Project/>", "B.csproj": "<Project/>"})
	base := buildInventory(t, root, dircuemap.Options{Source: "directory"})
	writeInventoryFiles(t, root, map[string]string{"App.sln": baseSolution + "Project(\"{GUID}\") = \"B\", \"B.csproj\", \"{B}\"\n"})
	head := buildInventory(t, root, dircuemap.Options{Source: "directory"})
	report, err := mapdiff.Compare(base, head)
	if err != nil {
		t.Fatal(err)
	}
	if report.ResolutionUnits == nil || len(report.ResolutionUnits.Solutions) != 1 || report.ResolutionUnits.Solutions[0].Status != "changed" || report.Status != "changed" {
		t.Fatalf("solution change lost: %+v", report.ResolutionUnits)
	}
}
