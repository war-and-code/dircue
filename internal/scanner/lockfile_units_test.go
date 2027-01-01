package scanner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

const (
	lockNode  = `{"name":"app","dependencies":{"x":"1.0.0"}}`
	lockPnpm  = `{"name":"app","packageManager":"pnpm@10.5.0","dependencies":{"x":"1.0.0"}}`
	lockNuGet = `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework>%s</PropertyGroup><ItemGroup><PackageReference Include="X" Version="1.0.0" /></ItemGroup></Project>`
	emptyLock = `{"version":1,"dependencies":{"net8.0":{}}}`
)

func lockfileTree(t *testing.T, files map[string]string, links map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		target := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(root, filepath.FromSlash(name))); err != nil {
			t.Skip("symbolic links are not available")
		}
	}
	return root
}

func scanLockfile(t *testing.T, root, id string, opts Options) (*profile.Report, *mapdoc.ResolutionLockfile) {
	t.Helper()
	opts.Source, opts.ResolutionUnits = "directory", true
	r, err := Scan(t.Context(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range r.ResolutionUnits.Units {
		if u.ID == id {
			if u.Lockfile == nil {
				t.Fatalf("%s has no lockfile observation", id)
			}
			return r, u.Lockfile
		}
	}
	t.Fatalf("no unit %s", id)
	return nil, nil
}

// A link shows neither that its target exists nor what it holds.
func TestLinkedLockfileIsNotObserved(t *testing.T) {
	for _, test := range []struct{ id, manifest, text, lock string }{
		{"cargo:Cargo.toml", "Cargo.toml", "[package]\nname='a'\nversion='1.0.0'\n[dependencies]\nx='1'\n", "Cargo.lock"},
		{"npm:package.json", "package.json", lockNode, "package-lock.json"},
		{"python:pyproject.toml", "pyproject.toml", "[tool.poetry.dependencies]\nrequests='*'\n", "poetry.lock"},
		{"gradle:build.gradle", "build.gradle", "dependencies { implementation 'a:b:1.0' }\n", "gradle.lockfile"},
		{"cocoapods:Podfile", "Podfile", "pod 'A'\n", "Podfile.lock"},
		{"nuget:App.csproj", "App.csproj", fmt.Sprintf(lockNuGet, ""), "packages.lock.json"},
	} {
		root := lockfileTree(t, map[string]string{test.manifest: test.text}, map[string]string{test.lock: "nowhere"})
		for _, module := range []bool{false, true} {
			_, l := scanLockfile(t, root, test.id, Options{Lockfiles: module})
			if l.State != "indeterminate" || len(l.Paths) != 0 {
				t.Errorf("%s, lockfile checks %v: %+v", test.lock, module, l)
			}
		}
	}
}

func TestUnreadLockfileInputs(t *testing.T) {
	big := strings.Repeat(" ", 2048)
	for _, test := range []struct {
		name, id, state, reason string
		files                   map[string]string
		opts                    Options
	}{
		{"oversized lockfile", "npm:package.json", "observed", "lockfile_uninspected",
			map[string]string{"package.json": lockNode, "package-lock.json": `{"lockfileVersion":3,"packages":{}}` + big}, Options{MaxFileBytes: 1024}},
		{"oversized settings", "pnpm:package.json", "indeterminate", "lockfile_settings_uninspected",
			map[string]string{"package.json": lockPnpm, ".npmrc": "lockfile-dir=locks\n#" + big}, Options{MaxFileBytes: 1024}},
		{"oversized MSBuild import", "nuget:App.csproj", "indeterminate", "lockfile_settings_uninspected",
			map[string]string{"App.csproj": fmt.Sprintf(lockNuGet, ""), "Directory.Build.props": "<Project><!--" + big + "--></Project>"}, Options{MaxFileBytes: 1024}},
		{"unknown lockfile beyond the limit", "npm:app/package.json", "indeterminate", "inventory_incomplete",
			map[string]string{"a.lock": "", "app/versions.lock": "", "app/package.json": lockNode}, Options{ResolutionMaxFiles: 1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, l := scanLockfile(t, lockfileTree(t, test.files, nil), test.id, test.opts)
			if l.State != test.state || !slices.Contains(l.Reasons, test.reason) {
				t.Errorf("got %+v", l)
			}
		})
	}
}

// Both reports evaluate the same project files, so they name the same lockfile.
func TestNuGetUnitsAndContextsAgree(t *testing.T) {
	special := "<NuGetLockFilePath>packages.special.lock.json</NuGetLockFilePath>"
	for _, test := range []struct {
		name  string
		files map[string]string
		state string
		paths []string
	}{
		{"both files", map[string]string{"App.csproj": fmt.Sprintf(lockNuGet, special), "packages.special.lock.json": emptyLock, "packages.lock.json": emptyLock}, "observed", []string{"packages.special.lock.json"}},
		{"only the usual name", map[string]string{"App.csproj": fmt.Sprintf(lockNuGet, special), "packages.lock.json": emptyLock}, "missing", nil},
		{"another directory", map[string]string{"App.csproj": fmt.Sprintf(lockNuGet, "<NuGetLockFilePath>custom/a.lock.json</NuGetLockFilePath>"), "custom/a.lock.json": emptyLock}, "observed", []string{"custom/a.lock.json"}},
		{"case variant", map[string]string{"App.csproj": fmt.Sprintf(lockNuGet, ""), "Packages.Lock.json": emptyLock}, "indeterminate", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := lockfileTree(t, test.files, nil)
			_, alone := scanLockfile(t, root, "nuget:App.csproj", Options{})
			r, joined := scanLockfile(t, root, "nuget:App.csproj", Options{Lockfiles: true})
			if fmt.Sprint(alone) != fmt.Sprint(joined) {
				t.Errorf("the lockfile checks changed the unit: %+v, %+v", alone, joined)
			}
			if joined.State != test.state || !slices.Equal(joined.Paths, test.paths) {
				t.Errorf("got %+v", joined)
			}
			if c := r.Lockfiles.Contexts[0]; c.AssociationState != joined.State {
				t.Errorf("context %s, unit %s", c.AssociationState, joined.State)
			}
		})
	}
}

// Project files can hold credentials in any property, import or item.
func TestNuGetDiagnosticsWithholdRawText(t *testing.T) {
	for _, text := range []string{
		fmt.Sprintf(lockNuGet, "<NuGetLockFilePath>https://u:CANARY@sample.invalid/a.lock.json?token=CANARY</NuGetLockFilePath>"),
		fmt.Sprintf(lockNuGet, "<NuGetLockFilePath>$(Foo)/CANARY?x=CANARY</NuGetLockFilePath>"),
		fmt.Sprintf(lockNuGet, `<DirectoryBuildPropsPath>\\CANARY@host\share\a.props</DirectoryBuildPropsPath>`),
		`<Project Sdk="Microsoft.NET.Sdk"><Import Project="https://u:CANARY@h.invalid/a.props?t=CANARY"/></Project>`,
		`<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="$(X)?token=CANARY" Version="1"/></ItemGroup></Project>`,
		`<Project Sdk="https://u:CANARY@h.invalid/sdk"></Project>`,
	} {
		r, _ := scanLockfile(t, lockfileTree(t, map[string]string{"App.csproj": text}, nil), "nuget:App.csproj", Options{Lockfiles: true})
		for _, part := range []any{r.Lockfiles, r.ResolutionUnits} {
			if out, _ := json.Marshal(part); strings.Contains(string(out), "CANARY") {
				t.Errorf("%s\nrepeated in %s", text, out)
			}
		}
	}
}

// A directory can have a name that looks like a Windows drive.
func TestDriveLikeDirectoryIsOmitted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the name is a drive on Windows")
	}
	root := lockfileTree(t, map[string]string{"C:/package.json": lockNode, "C:/a.gradle": "", "C:/build.gradle": "", "C:/pom.xml": "<project/>", "app/package.json": lockNode}, nil)
	r, l := scanLockfile(t, root, "npm:app/package.json", Options{})
	if r.ResolutionUnits.InventoryComplete || l.State != "indeterminate" {
		t.Errorf("complete %v, %+v", r.ResolutionUnits.InventoryComplete, l)
	}
	for _, u := range r.ResolutionUnits.Units {
		if strings.Contains(u.ID, "C:") {
			t.Errorf("unexpected unit %s", u.ID)
		}
	}
}

// The members of a workspace declare its dependencies. The lockfile checks must
// not turn the missing lockfile of such a workspace into a doubt.
func TestWorkspaceWithoutRootDependencies(t *testing.T) {
	root := lockfileTree(t, map[string]string{"package.json": `{"name":"root","workspaces":["p/*"]}`, "p/a/package.json": lockNode}, nil)
	for _, module := range []bool{false, true} {
		_, l := scanLockfile(t, root, "npm:package.json", Options{Lockfiles: module})
		if l.State != "missing" || !slices.Equal(l.ExpectedPaths, []string{"package-lock.json"}) {
			t.Errorf("lockfile checks %v: %+v", module, l)
		}
	}
}
