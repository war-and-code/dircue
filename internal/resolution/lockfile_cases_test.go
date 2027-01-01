package resolution

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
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
