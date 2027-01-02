package resolution

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

type lockfileCase struct {
	Name  string
	Files map[string]string
	Units map[string]struct {
		State    string
		NotState string `json:"not_state"`
		Manager  string
		Has      []string
		Hasnt    []string
		Paths    *[]string
		Expected *[]string
	}
	// Absent lists units that must not exist.
	Absent     []string
	Unassigned map[string]string
	// Secret must not appear anywhere in the result.
	Secret string
}

func lockfileCases(t *testing.T) []lockfileCase {
	t.Helper()
	data, err := os.ReadFile("testdata/lockfile_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []lockfileCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func lockfilesByUnit(r *Fragment) map[string]*mapdoc.ResolutionLockfile {
	out := map[string]*mapdoc.ResolutionLockfile{}
	for _, u := range r.Units {
		if u.Lockfile != nil {
			out[u.ID] = u.Lockfile
		}
	}
	return out
}

func TestLockfileCases(t *testing.T) {
	for _, c := range lockfileCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			r := lockUnits(t, c.Files, AdapterLimits{})
			validateLockDocument(t, r)
			checkAbsence(t, c.Name, r, c.Files)
			first, _ := json.Marshal(r)
			for range 4 {
				if again, _ := json.Marshal(lockUnits(t, c.Files, AdapterLimits{})); string(again) != string(first) {
					t.Fatal("the same files gave another answer")
				}
			}
			if c.Secret != "" && strings.Contains(string(first), c.Secret) {
				t.Error("the result repeats a configured value")
			}
			got := lockfilesByUnit(r)
			for id, want := range c.Units {
				l := got[id]
				if l == nil {
					t.Errorf("no lockfile observation for %s", id)
					continue
				}
				ok := (want.State == "" || l.State == want.State) && (want.NotState == "" || l.State != want.NotState) && (want.Manager == "" || l.Manager == want.Manager)
				for _, reason := range want.Has {
					ok = ok && slices.Contains(l.Reasons, reason)
				}
				for _, reason := range want.Hasnt {
					ok = ok && !slices.Contains(l.Reasons, reason)
				}
				ok = ok && (want.Paths == nil || slices.Equal(*want.Paths, l.Paths)) && (want.Expected == nil || slices.Equal(*want.Expected, l.ExpectedPaths))
				if !ok {
					t.Errorf("%s: %s, want %+v", id, lockSummary(l), want)
				}
			}
			for _, id := range c.Absent {
				if got[id] != nil {
					t.Errorf("unexpected unit %s", id)
				}
			}
			reasons := map[string]string{}
			for _, u := range r.Unassigned {
				reasons[u.Path] = u.Reason
			}
			for name, want := range c.Unassigned {
				if reasons[name] != want {
					t.Errorf("unassigned %s: %q, want %q", name, reasons[name], want)
				}
			}
		})
	}
}

// checkAbsence reports a file of the repository that an answer calls absent. An
// observed unit lists confirmed gaps, so its state alone does not show this.
func checkAbsence(t *testing.T, name string, r *Fragment, files map[string]string) {
	t.Helper()
	for id, l := range lockfilesByUnit(r) {
		if l.State == lockIndeterminate {
			continue
		}
		for _, p := range l.ExpectedPaths {
			if _, exists := files[p]; exists {
				t.Errorf("%s: %s calls %s absent: %s", name, id, p, lockSummary(l))
			}
		}
	}
}

// A file that could not be read, or that the inventory left out, must never
// turn an uncertain answer into a missing lockfile.
func TestHiddenInputsNeverProveAbsence(t *testing.T) {
	for _, c := range lockfileCases(t) {
		before := lockfilesByUnit(lockUnits(t, c.Files, AdapterLimits{}))
		for _, hidden := range slices.Sorted(maps.Keys(c.Files)) {
			for _, status := range []string{"oversize", "nonregular", "unreadable"} {
				files := adapterFiles(c.Files)
				for i := range files {
					if files[i].Path == hidden {
						files[i].Data, files[i].SHA256, files[i].Status = nil, "", status
					}
				}
				r := &Fragment{Version: Version, RuleSet: RuleSet, Units: []Unit{}, Unassigned: []Unassigned{}, InventoryComplete: true}
				Extend(r, files, nil, AdapterLimits{})
				validateLockDocument(t, r)
				checkAbsence(t, c.Name+" "+hidden+" "+status, r, c.Files)
				for id, l := range lockfilesByUnit(r) {
					if old := before[id]; old != nil && old.State != "missing" && l.State == "missing" {
						t.Errorf("%s: %s %s turned %s into %s", c.Name, hidden, status, lockSummary(old), lockSummary(l))
					}
					if status == "nonregular" && slices.Contains(l.Paths, hidden) {
						t.Errorf("%s: a link counts as an observed lockfile: %s", c.Name, lockSummary(l))
					}
				}
			}
		}
	}
}

// A map holds at most 4096 lockfiles for one unit.
func TestObservedLockfilesAreBounded(t *testing.T) {
	files := map[string]string{"build.gradle": "dependencies { implementation 'a:b:1.0' }\n"}
	for i := range 4097 {
		files[fmt.Sprintf("gradle/dependency-locks/c%04d.lockfile", i)] = ""
	}
	r := lockUnits(t, files, AdapterLimits{MaxFiles: 8192})
	validateLockDocument(t, r)
	l := lockfilesByUnit(r)["gradle:build.gradle"]
	if l == nil || l.State != lockObserved || len(l.Paths) != 4096 || !slices.Contains(l.Reasons, "paths_truncated") {
		t.Errorf("state %+v", l)
	}
}

// cutInventory drops every file of a group after the first keep, as a file limit
// does during a scan.
func cutInventory(files []AdapterFile, keep int) ([]AdapterFile, AdapterLimits) {
	slices.SortFunc(files, func(x, y AdapterFile) int { return strings.Compare(x.Path, y.Path) })
	limits := AdapterLimits{Omitted: map[string]string{}}
	count := map[string]int{}
	files = slices.DeleteFunc(files, func(f AdapterFile) bool {
		group := AdapterGroup(f.Path)
		count[group]++
		if group == "" || count[group] <= keep {
			return false
		}
		if _, known := limits.Omitted[group]; !known {
			limits.Omitted[group] = f.Path
		}
		return true
	})
	return files, limits
}

// A smaller inventory can lose an answer, but it never gives a firmer one.
func TestOmittedInputsNeverStrengthenAnswers(t *testing.T) {
	cuts := 0
	for _, c := range lockfileCases(t) {
		full := lockfilesByUnit(lockUnits(t, c.Files, AdapterLimits{}))
		for keep := range len(c.Files) {
			files, limits := cutInventory(adapterFiles(c.Files), keep)
			if len(limits.Omitted) == 0 {
				continue
			}
			cuts++
			r := &Fragment{Version: Version, RuleSet: RuleSet, Units: []Unit{}, Unassigned: []Unassigned{}, InventoryComplete: true}
			Extend(r, files, nil, limits)
			validateLockDocument(t, r)
			checkAbsence(t, fmt.Sprintf("%s with %d files of each group", c.Name, keep), r, c.Files)
			for id, l := range lockfilesByUnit(r) {
				old := full[id]
				if old == nil || l.State == lockIndeterminate || slices.Contains(l.Reasons, "inventory_incomplete") {
					continue
				}
				if lockSummary(old) != lockSummary(l) {
					t.Errorf("%s: %d files of each group turned %s into %s", c.Name, keep, lockSummary(old), lockSummary(l))
				}
			}
		}
	}
	if cuts < 100 {
		t.Errorf("only %d cut inventories", cuts)
	}
}

// Whatever a setting says, the map that holds the answer can be read back.
func FuzzLockfileSettings(f *testing.F) {
	for _, value := range []string{"a.lock.json", `locks\a.lock.json`, "./C:/a.lock.json", "../a", "https://u:p@h/a?b=c", "a\tb", "a%2Fb", "$(X)/a", "é", "", "{{ .a }}", "{{ if .a }}", "\n---\na: 1", "common --lockfile_mode=off", "dev", "both"} {
		f.Add(value)
	}
	f.Fuzz(func(t *testing.T, value string) {
		var text strings.Builder
		if xml.EscapeText(&text, []byte(value)) != nil {
			return
		}
		quoted, err := json.Marshal(value)
		if err != nil {
			return
		}
		q := string(quoted)
		r := lockUnits(t, map[string]string{
			"n/A.csproj":               `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework><NuGetLockFilePath>` + text.String() + `</NuGetLockFilePath></PropertyGroup><ItemGroup><PackageReference Include="X" Version="1.0.0" /></ItemGroup></Project>`,
			"n/packages.lock.json":     `{"version":1,"dependencies":{"net8.0":{}}}`,
			"p/package.json":           `{"packageManager":` + q + `,"dependencies":{"x":"1.0.0"}}`,
			"p/pnpm-workspace.yaml":    "lockfileDir: " + q + "\n",
			"p/pnpm-lock.yaml":         "lockfileVersion: '9.0'\n",
			"v/package.json":           `{"devEngines":{"packageManager":{"name":` + q + `}},"dependencies":{"x":"1.0.0"}}`,
			"y/package.json":           `{"packageManager":"yarn@3.6.0","dependencies":{"x":"1.0.0"}}`,
			"y/.yarnrc.yml":            "lockfileFilename: " + q + "\n",
			"c/package.json":           `{"packageManager":"yarn@1.22.22","dependencies":{"x":"1.0.0"}}`,
			"c/.yarnrc":                value + "\n--install.lockfile " + value + "\n",
			"e/Pipfile":                "[packages]\nx='*'\n[pipenv]\nlock_format='pylock'\npylock_name=" + q + "\n",
			"e/pylock.toml":            "lock-version = '1.0'\n",
			"f/Pipfile":                "[packages]\nx='*'\n[pipenv]\nlock_format=" + q + "\n",
			"b/MODULE.bazel":           "bazel_dep(name = \"a\", version = \"1\")\n",
			"b/.bazelrc":               value + "\ncommon --config=" + value + "\n",
			"l/helmfile.yaml.gotmpl":   "repositories:\n- name: a\nreleases:\n- chart: a/b\n  version: " + value + "\nlockFilePath: " + q + "\n",
			"d/deno.json":              `{"imports":{"x":"npm:x@1"},"lock":` + q + `}`,
			"r/rush.json":              `{"pnpmVersion":"9.0.0","projects":[{"projectFolder":` + q + `,"subspaceName":` + q + `},{"projectFolder":"a","subspaceName":` + q + `}]}`,
			"r/a/package.json":         `{"dependencies":{"x":"1.0.0"}}`,
			"g/settings.gradle":        "include(" + q + ")\n",
			"g/build.gradle":           "dependencyLocking { lockFile = file(" + q + ") }\n",
			"g/a/gradle.lockfile":      "empty=\n",
			"u/pyproject.toml":         "[project]\ndependencies=['x']\n[tool.pdm.lock]\nformat=" + q + "\n",
			"u/pylock.toml":            "lock-version = '1.0'\n",
			"h/helmfile.yaml":          "repositories:\n- name: a\nlockFilePath: " + q + "\n",
			"k/Packages/manifest.json": `{"dependencies":{"com.a":"1.0.0"},"enableLockFile":` + q + `}`,
		}, AdapterLimits{})
		validateLockDocument(t, r)
	})
}

// The name of a directory is ordinary text, so it never changes an answer.
// MSBuild gives $ and % a meaning, so a NuGet answer can become less certain.
func TestDirectoryNamesDoNotChangeAnswers(t *testing.T) {
	below := func(c lockfileCase, dir string) map[string]string {
		files := map[string]string{}
		for name, text := range c.Files {
			files[dir+"/"+name] = text
		}
		got := map[string]string{}
		first := regexp.MustCompile(`([=>,])` + regexp.QuoteMeta(dir+"/"))
		r := lockUnits(t, files, AdapterLimits{})
		validateLockDocument(t, r)
		for id, l := range lockfilesByUnit(r) {
			got[strings.Replace(id, dir+"/", "", 1)] = first.ReplaceAllString(lockSummary(l), "$1")
		}
		for _, u := range r.Unassigned {
			got["unassigned "+strings.TrimPrefix(u.Path, dir+"/")] = u.Reason
		}
		return got
	}
	for _, c := range lockfileCases(t) {
		want := below(c, "plain")
		for _, dir := range []string{"C#", "a*b", "[x]", "{stem}", "{file}", "a b", "$(X)", "${x}", ".dot", "é", "a.lock", "x.csproj", "a%20b", "!a", "#"} {
			got := below(c, dir)
			for id := range got {
				if _, exists := want[id]; !exists {
					want[id] = "nothing"
				}
			}
			for _, id := range slices.Sorted(maps.Keys(want)) {
				weaker := strings.ContainsAny(dir, "$%") && (strings.Contains(got[id], " indeterminate") && strings.HasPrefix(id, "nuget:") || got[id] == "unowned_lockfile")
				if got[id] != want[id] && !weaker {
					t.Errorf("%s in %s: %s is %q, not %q", c.Name, dir, id, got[id], want[id])
				}
			}
			maps.DeleteFunc(want, func(_, v string) bool { return v == "nothing" })
		}
	}
}
