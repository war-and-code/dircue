package dircuemap_test

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
	"github.com/war-and-code/dircue/v2/schema"
)

func unitLockfile(t *testing.T, s *dircuemap.SnapshotReport, id string) *mapdoc.ResolutionLockfile {
	t.Helper()
	for i := range s.Map.ResolutionUnits.Units {
		if u := &s.Map.ResolutionUnits.Units[i]; u.ID == id && u.Lockfile != nil {
			return u.Lockfile
		}
	}
	t.Fatalf("no lockfile observation for %s", id)
	return nil
}

func TestSnapshotLockfileStateIsStrict(t *testing.T) {
	saved := saveFixture(t, map[string]string{
		"a/package.json": `{"dependencies":{"left-pad":"1.3.0"}}`, "a/package-lock.json": `{"lockfileVersion":3,"packages":{"":{"dependencies":{"left-pad":"1.3.0"}}}}`,
		"b/Podfile": "pod 'Alamofire'\n", "c/go.mod": "module example.org/c\ngo 1.23\n",
	}, snapshotOptions())
	s, err := dircuemap.ReadSnapshot(saved)
	if err != nil {
		t.Fatal(err)
	}
	if l := unitLockfile(t, s, "npm:a/package.json"); l.State != "observed" || !slices.Equal(l.Paths, []string{"a/package-lock.json"}) {
		t.Fatal(l)
	}
	if l := unitLockfile(t, s, "cocoapods:b/Podfile"); l.State != "missing" || !slices.Equal(l.ExpectedPaths, []string{"b/Podfile.lock"}) {
		t.Fatal(l)
	}
	if l := unitLockfile(t, s, "go:c/go.mod"); l.State != "not_applicable" {
		t.Fatal(l)
	}
	for name, change := range map[string]func(npm, pod, mod *mapdoc.ResolutionLockfile){
		"observed without path":        func(npm, _, _ *mapdoc.ResolutionLockfile) { npm.Paths = []string{} },
		"observed outside inputs":      func(npm, _, _ *mapdoc.ResolutionLockfile) { npm.Paths = []string{"b/Podfile.lock"} },
		"missing without expected":     func(_, pod, _ *mapdoc.ResolutionLockfile) { pod.ExpectedPaths = []string{} },
		"missing with a path":          func(_, pod, _ *mapdoc.ResolutionLockfile) { pod.Paths = []string{"b/Podfile"} },
		"missing without support":      func(_, pod, _ *mapdoc.ResolutionLockfile) { pod.Support = "unknown" },
		"indeterminate without reason": func(_, pod, _ *mapdoc.ResolutionLockfile) { pod.State = "indeterminate" },
		"unknown state":                func(_, pod, _ *mapdoc.ResolutionLockfile) { pod.State = "absent" },
		"unknown support":              func(_, pod, _ *mapdoc.ResolutionLockfile) { pod.Support = "maybe" },
		"unsupported but missing":      func(_, _, mod *mapdoc.ResolutionLockfile) { mod.State = "missing" },
		"escaping path":                func(_, pod, _ *mapdoc.ResolutionLockfile) { pod.ExpectedPaths = []string{"../Podfile.lock"} },
		"free text reason":             func(_, pod, _ *mapdoc.ResolutionLockfile) { pod.Reasons = []string{"not a code"} },
		"null list":                    func(_, pod, _ *mapdoc.ResolutionLockfile) { pod.Reasons = nil },
		"no manager":                   func(_, pod, _ *mapdoc.ResolutionLockfile) { pod.Manager = "" },
	} {
		t.Run(name, func(t *testing.T) {
			s, err := dircuemap.ReadSnapshot(saved)
			if err != nil {
				t.Fatal(err)
			}
			change(unitLockfile(t, s, "npm:a/package.json"), unitLockfile(t, s, "cocoapods:b/Podfile"), unitLockfile(t, s, "go:c/go.mod"))
			data := snapshotBytes(t, s)
			if _, err := dircuemap.ReadSnapshot(data); err == nil {
				t.Error("the reader accepted a contradictory observation")
			}
			var decoded any
			if err := json.Unmarshal(data, &decoded); err != nil {
				t.Fatal(err)
			}
			// Only the reader resolves paths and relates them to the unit inputs.
			if schema.ValidateSnapshot(decoded) == nil && name != "observed outside inputs" && name != "escaping path" {
				t.Error("the schema accepted a contradictory observation")
			}
		})
	}
	// Inventories from earlier versions have no observation.
	for i := range s.Map.ResolutionUnits.Units {
		s.Map.ResolutionUnits.Units[i].Lockfile = nil
	}
	if _, err := dircuemap.ReadSnapshot(snapshotBytes(t, s)); err != nil {
		t.Fatal(err)
	}
}

func TestLockfileAboveGitSubtreeIsNeverMissing(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"package.json": `{"workspaces":["mod"]}`, "package-lock.json": `{"lockfileVersion":3,"packages":{}}`,
		"mod/package.json": `{"dependencies":{"left-pad":"1.3.0"}}`, "mod/Podfile": "", "mod/go.mod": "module example.org/mod\ngo 1.23\n",
	})
	git := scopeGitFixture(t, root)
	opts := dircuemap.Options{Source: "git", Tree: git("rev-parse", "HEAD:mod"), ResolutionUnits: true}
	d, err := dircuemap.Build(t.Context(), filepath.Join(root, "mod"), opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range d.ResolutionUnits.Units {
		if u.Ecosystem != "go" && (u.Lockfile.State != "indeterminate" || !slices.Contains(u.Lockfile.Reasons, "git_subtree_ancestor_inputs_uninspected")) {
			t.Errorf("%s: %+v", u.ID, u.Lockfile)
		}
	}
	if err := mapdoc.Validate(d); err != nil {
		t.Fatal(err)
	}
}

// The npm and NuGet module evaluates more than the shared rules. Selecting it
// must refine an answer and never reverse it.
func TestLockfileModuleRefinesUnits(t *testing.T) {
	files := map[string]string{
		"a/A.csproj":              `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup><ItemGroup><PackageReference Include="X" Version="1.0.0" /></ItemGroup></Project>`,
		"b/B.csproj":              `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup></Project>`,
		"c/package.json":          `{"dependencies":{"left-pad":"1.3.0"}}`,
		"d/package.json":          `{"packageManager":"yarn@4.0.0","dependencies":{"left-pad":"1.3.0"}}`,
		"e/package.json":          `{"dependencies":{"left-pad":"1.3.0"}}`,
		"e/npm-shrinkwrap.json":   "not json",
		"f/F.csproj":              `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework><NuGetLockFilePath>locks/f.json</NuGetLockFilePath></PropertyGroup><ItemGroup><PackageReference Include="X" Version="1.0.0" /></ItemGroup></Project>`,
		"packages/g/package.json": `{}`,
	}
	want := map[string][2]string{
		"nuget:a/A.csproj": {"missing", "missing"}, "nuget:b/B.csproj": {"not_applicable", "not_applicable"}, "npm:c/package.json": {"missing", "missing"},
		"yarn:d/package.json": {"missing", "missing"}, "npm:e/package.json": {"observed", "observed"}, "nuget:f/F.csproj": {"indeterminate", "indeterminate"},
		"npm:packages/g/package.json": {"not_applicable", "not_applicable"},
	}
	for i, selected := range []bool{false, true} {
		opts := snapshotOptions()
		opts.Lockfiles = selected
		s, err := dircuemap.ReadSnapshot(saveFixture(t, files, opts))
		if err != nil {
			t.Fatal(err)
		}
		for id, states := range want {
			if l := unitLockfile(t, s, id); l.State != states[i] {
				t.Errorf("module selected %t, %s: %+v, want %s", selected, id, l, states[i])
			}
		}
	}
}

func TestEveryPackageUnitAnswersForItsLockfile(t *testing.T) {
	s, err := dircuemap.ReadSnapshot(saveFixture(t, map[string]string{
		"java/pom.xml":        `<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><groupId>g</groupId><artifactId>a</artifactId><version>1</version></project>`,
		"gradle/build.gradle": "dependencies { implementation 'a:b:1' }\n", "go/go.mod": "module example.org/a\ngo 1.23\n", "py/requirements.txt": "requests==2.31.0\n",
		"php/composer.json": "{}", "ruby/Gemfile": "gem 'rake'\n", "tf/main.tf": "", "nix/flake.nix": "{}", "sql/flyway.conf": "", "scala/build.sbt": "", "swift/Package.swift": "",
	}, snapshotOptions()))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Map.ResolutionUnits.Units) != 11 {
		t.Fatalf("found %d units", len(s.Map.ResolutionUnits.Units))
	}
	for _, u := range s.Map.ResolutionUnits.Units {
		if (u.Lockfile == nil) != (u.Ecosystem == "flyway") {
			t.Errorf("%s: %+v", u.ID, u.Lockfile)
		}
	}
	if l := unitLockfile(t, s, "maven:java/pom.xml"); l.State != "not_applicable" || l.Support != "none" || !slices.Equal(l.Reasons, []string{"lockfile_not_supported"}) {
		t.Fatal(l)
	}
}

func TestUnrecognizedLockfileNameIsReported(t *testing.T) {
	s, err := dircuemap.ReadSnapshot(saveFixture(t, map[string]string{"tool/future.lock": "x", "tool/versions": "x", "tool/Manifest.toml": "x", "site/packages.config": "<packages/>"}, snapshotOptions()))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, u := range s.Map.ResolutionUnits.Unassigned {
		got = append(got, u.Path+" "+u.Reason)
	}
	if strings.Join(got, "\n") != "site/packages.config unmodeled_manifest\ntool/future.lock unrecognized_lockfile_name" {
		t.Fatal(got)
	}
}
