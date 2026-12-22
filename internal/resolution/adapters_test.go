package resolution

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/declarations"
)

type adapterFixture struct {
	Files  map[string]string
	Roots  []string
	Shared string
}

func adapterFiles(contents map[string]string) []AdapterFile {
	files := []AdapterFile{}
	for p, s := range contents {
		hash := sha256.Sum256([]byte(s))
		files = append(files, AdapterFile{Path: p, Data: []byte(s), SHA256: hex.EncodeToString(hash[:]), Status: "complete"})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files
}

func loadAdapterFixture(t *testing.T, name string) adapterFixture {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "adapters", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var f adapterFixture
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestAdapterGoldenInventory(t *testing.T) {
	for _, name := range []string{"npm", "pnpm", "yarn", "nuget", "go", "python", "ruby", "pub"} {
		t.Run(name, func(t *testing.T) {
			fixture := loadAdapterFixture(t, name)
			files := adapterFiles(fixture.Files)
			units, unassigned := Adapters(files, nil)
			roots := []string{}
			for _, u := range units {
				roots = append(roots, u.ID)
				if u.AdapterVersion != u.Ecosystem+"-local-inputs-v1" {
					t.Fatal(u.AdapterVersion)
				}
				if len(u.Inputs) == 0 {
					t.Fatal("empty inputs")
				}
			}
			if !reflect.DeepEqual(roots, fixture.Roots) {
				t.Fatalf("roots %v want %v; unassigned %+v", roots, fixture.Roots, unassigned)
			}
			raw, _ := json.MarshalIndent(struct {
				Units      any `json:"units"`
				Unassigned any `json:"unassigned"`
			}{units, unassigned}, "", "  ")
			golden := filepath.Join("testdata", "adapters", name+".golden.json")
			if os.Getenv("UPDATE_ADAPTER_GOLDENS") == "1" {
				if err := os.WriteFile(golden, append(raw, '\n'), 0600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(string(want)) != string(raw) {
				t.Fatalf("golden changed: %s", raw)
			}
			// The adapter receives selected bytes only: Git and directory callers with
			// equivalent observations, or different ordering, must yield identical data.
			reversed := append([]AdapterFile{}, files...)
			for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
				reversed[i], reversed[j] = reversed[j], reversed[i]
			}
			again, ua := Adapters(reversed, nil)
			if !reflect.DeepEqual(units, again) || !reflect.DeepEqual(unassigned, ua) {
				t.Fatal("source/order parity")
			}
			for _, status := range []string{"unreadable", "oversize", "nonregular", "changed"} {
				broken := append([]AdapterFile{}, files...)
				for i := range broken {
					if broken[i].Path == fixture.Shared {
						broken[i].Status = status
						broken[i].Data = nil
					}
				}
				got, _ := Adapters(broken, nil)
				for _, u := range got {
					for _, in := range u.Inputs {
						if in.Path == fixture.Shared && u.Fingerprint.Digest != "" {
							t.Fatalf("%s incomplete input retained digest", status)
						}
					}
				}
			}
			// Editing an unrelated selected non-input never affects a unit fingerprint.
			again, _ = Adapters(append(files, AdapterFile{Path: "README.md", Data: []byte("changed"), Status: "complete"}), nil)
			if !reflect.DeepEqual(units, again) {
				t.Fatal("unrelated file affected unit")
			}
			// Shared-input edits affect exactly units that retained those bytes; partial
			// adapters expose the changed per-input digest while withholding unit equality.
			changed := map[string]string{}
			for p, s := range fixture.Files {
				changed[p] = s
			}
			changed[fixture.Shared] += "\n"
			got, _ := Adapters(adapterFiles(changed), nil)
			byID := map[string]Unit{}
			for _, u := range got {
				byID[u.ID] = u
			}
			for _, before := range units {
				after, ok := byID[before.ID]
				if !ok {
					continue
				}
				uses := false
				for _, in := range before.Inputs {
					uses = uses || in.Path == fixture.Shared
				}
				if before.Fingerprint.Status == "complete" && after.Fingerprint.Status == "complete" && (before.Fingerprint.Digest != after.Fingerprint.Digest) != uses {
					t.Fatal("shared edit isolation", before.ID)
				}
			}
		})
	}
}

func TestAdapterOwnershipEdges(t *testing.T) {
	cases := []struct {
		name        string
		files       map[string]string
		wantMembers map[string][]string
	}{
		{"npm workspace exclusions", map[string]string{"package.json": `{"name":"root","workspaces":["packages/*","!packages/excluded"]}`, "packages/a/package.json": `{"name":"a"}`, "packages/excluded/package.json": `{"name":"excluded"}`}, map[string][]string{"npm:package.json": {"package.json", "packages/a/package.json"}, "npm:packages/excluded/package.json": {"packages/excluded/package.json"}}},
		{"pnpm ignores npm workspace field", map[string]string{"package.json": `{"name":"root","packageManager":"pnpm@10","workspaces":["other/*"]}`, "pnpm-workspace.yaml": "packages:\n - packages/*\n", "packages/a/package.json": `{"name":"a"}`, "other/b/package.json": `{"name":"b"}`}, map[string][]string{"pnpm:package.json": {"package.json", "packages/a/package.json"}, "npm:other/b/package.json": {"other/b/package.json"}}},
		{"go standalone replacement shared", map[string]string{"a/go.mod": "module example.test/a\ngo 1.23\nreplace example.test/shared => ../shared\n", "b/go.mod": "module example.test/b\ngo 1.23\nreplace example.test/shared => ../shared\n", "shared/go.mod": "module example.test/shared\ngo 1.23\n"}, map[string][]string{"go:a/go.mod": {"a/go.mod"}, "go:b/go.mod": {"b/go.mod"}, "go:shared/go.mod": {"shared/go.mod"}}},
		{"pub workspace", map[string]string{"pubspec.yaml": "name: root\nworkspace:\n - a\n - b\n", "a/pubspec.yaml": "name: a\nresolution: workspace\n", "b/pubspec.yaml": "name: b\nresolution: workspace\n"}, map[string][]string{"pub:pubspec.yaml": {"a/pubspec.yaml", "b/pubspec.yaml", "pubspec.yaml"}}},
		{"nuget import", map[string]string{"a/A.csproj": "<Project><Import Project=\"../shared/versions.props\"/></Project>", "shared/versions.props": "<Project/>"}, map[string][]string{"nuget:a/A.csproj": {"a/A.csproj"}}},
		{"requirements include constraints", map[string]string{"requirements.txt": "-r shared/base.txt\n-c shared/limits.txt\n", "shared/base.txt": "requests[security]==2; python_version >= '3.9'\n", "shared/limits.txt": "requests<3\n"}, map[string][]string{"python:requirements.txt": {"requirements.txt"}}},
		{"python uv workspace", map[string]string{"pyproject.toml": "[project]\nname='root'\nversion='1'\n[tool.uv.workspace]\nmembers=['packages/*']\nexclude=['packages/excluded']\n", "packages/a/pyproject.toml": "[project]\nname='a'\nversion='1'\n", "packages/excluded/pyproject.toml": "[project]\nname='excluded'\nversion='1'\n"}, map[string][]string{"python:pyproject.toml": {"packages/a/pyproject.toml", "pyproject.toml"}, "python:packages/excluded/pyproject.toml": {"packages/excluded/pyproject.toml"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			units, _ := Adapters(adapterFiles(tc.files), nil)
			got := map[string][]string{}
			for _, u := range units {
				got[u.ID] = u.Members
			}
			if !reflect.DeepEqual(got, tc.wantMembers) {
				t.Fatalf("members %+v want %+v", got, tc.wantMembers)
			}
			if tc.name == "requirements include constraints" {
				if len(units[0].Inputs) != 3 || units[0].Fingerprint.Status != "complete" {
					t.Fatalf("%+v", units[0])
				}
			}
		})
	}
}

func TestAdapterUnsupportedSyntaxAndAmbiguity(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
	}{
		{"npm dynamic pattern", map[string]string{"package.json": `{"workspaces":["{a,b}"]}`}},
		{"npm lifecycle", map[string]string{"package.json": `{"scripts":{"install":"node install.js"}}`}},
		{"pnpm alias yaml", map[string]string{"package.json": `{}`, "pnpm-workspace.yaml": "packages: &p [a]\nother: *p\n"}},
		{"yarn invalid lock", map[string]string{"package.json": `{"packageManager":"yarn@4"}`, "yarn.lock": "not a lock"}},
		{"nuget conditional import", map[string]string{"a.csproj": "<Project><Import Project=\"versions.props\" Condition=\"'$(TF)'=='net8.0'\"/></Project>", "versions.props": "<Project/>"}},
		{"nuget property import", map[string]string{"a.csproj": "<Project><Import Project=\"$(Dynamic)/versions.props\"/></Project>"}},
		{"go outside", map[string]string{"go.mod": "module example.test/a\ngo 1.23\nreplace example.test/shared => ../outside\n"}},
		{"python setup", map[string]string{"setup.py": "from setuptools import setup\nsetup(name='x',install_requires=['requests'])\n"}},
		{"python include cycle", map[string]string{"requirements.txt": "-r requirements.txt\n"}},
		{"ruby dynamic", map[string]string{"Gemfile": "eval ENV.fetch('DEPENDENCIES')\n"}},
		{"pub glob workspace", map[string]string{"pubspec.yaml": "name: root\nworkspace:\n - packages/*\n"}},
		{"pub invalid yaml", map[string]string{"pubspec.yaml": "name: one\nname: two\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			units, _ := Adapters(adapterFiles(tc.files), nil)
			if len(units) == 0 {
				t.Fatal("missing partial unit")
			}
			for _, u := range units {
				if u.Fingerprint.Digest != "" || u.Coverage.LocalInputs != "partial" {
					t.Fatalf("unsupported syntax has full fingerprint: %+v", u)
				}
			}
		})
	}
	nested := map[string]string{"package.json": `{"workspaces":["nested"]}`, "nested/package.json": `{"workspaces":["child"]}`, "nested/child/package.json": `{}`}
	units, unassigned := Adapters(adapterFiles(nested), nil)
	if len(unassigned) != 2 || len(units) != 1 || units[0].Fingerprint.Digest != "" {
		t.Fatalf("nested competing roots: %+v %+v", units, unassigned)
	}
	for _, p := range []string{"node_modules/x/package.json", "a/node_modules/x/pnpm-lock.yaml", "a/node_modules/x/.npmrc"} {
		if IsAdapterInput(p) {
			t.Fatal("installed inputs admitted", p)
		}
	}
	ignored, unassigned := Adapters(adapterFiles(map[string]string{"node_modules/x/package.json": `{}`}), nil)
	if len(ignored) != 0 || len(unassigned) != 0 {
		t.Fatal("installed candidate retained")
	}
}

func TestAdapterNearestConfigurationAndDeletion(t *testing.T) {
	files := map[string]string{"a/A.csproj": "<Project/>", "b/B.csproj": "<Project/>", "Directory.Packages.props": "<Project/>", "b/Directory.Packages.props": "<Project/>"}
	units, _ := Adapters(adapterFiles(files), nil)
	for _, u := range units {
		found := ""
		for _, in := range u.Inputs {
			if strings.HasSuffix(in.Path, "Directory.Packages.props") {
				found = in.Path
			}
		}
		want := "Directory.Packages.props"
		if u.Root == "b" {
			want = "b/Directory.Packages.props"
		}
		if found != want {
			t.Fatal("nearest props", u.ID, found)
		}
	}
	delete(files, "b/Directory.Packages.props")
	next, _ := Adapters(adapterFiles(files), nil)
	if next[1].Fingerprint.Digest == units[1].Fingerprint.Digest {
		t.Fatal("deletion did not select farther props")
	}
	f := loadAdapterFixture(t, "npm")
	before, _ := Adapters(adapterFiles(f.Files), nil)
	delete(f.Files, "shared/package.json")
	after, _ := Adapters(adapterFiles(f.Files), nil)
	for _, u := range after {
		if u.ID == before[0].ID && u.Fingerprint.Digest != "" {
			t.Fatal("deleted required local input has complete fingerprint")
		}
	}
}

func TestAdapterDeletionAcrossFormats(t *testing.T) {
	for _, name := range []string{"npm", "pnpm", "yarn", "nuget", "go", "python", "ruby", "pub"} {
		t.Run(name, func(t *testing.T) {
			f := loadAdapterFixture(t, name)
			before, _ := Adapters(adapterFiles(f.Files), nil)
			delete(f.Files, f.Shared)
			after, _ := Adapters(adapterFiles(f.Files), nil)
			if reflect.DeepEqual(before, after) {
				t.Fatal("deleted input not reflected")
			}
			for _, u := range after {
				for _, in := range u.Inputs {
					if in.Path == f.Shared && in.Status == "complete" {
						t.Fatal("deleted input retained as complete")
					}
				}
			}
		})
	}
}

func TestAdapterBudgetAndMalformedInputs(t *testing.T) {
	files := []AdapterFile{}
	for i := 0; i < DefaultAdapterFiles+1; i++ {
		files = append(files, adapterFiles(map[string]string{fmt.Sprintf("p%05d/package.json", i): `{}`})...)
	}
	units, unassigned := Adapters(files, nil)
	if len(units) > DefaultAdapterFiles || len(unassigned) == 0 {
		t.Fatal("candidate cap missing")
	}
	for _, u := range units {
		if u.Fingerprint.Digest != "" {
			t.Fatal("limited inventory has full fingerprint")
		}
	}
	// Deliberately repeated recursive globs exhaust a shared work budget rather
	// than multiplying membership observations without limit.
	raw := map[string]string{"package.json": `{"workspaces":["**/**/**/**/**/**/**/**/**/**/**/missing"]}`}
	for i := 0; i < 200; i++ {
		raw[fmt.Sprintf("a/b/c/d/e/f/g/h/i/j/p%d/package.json", i)] = `{}`
	}
	units, _, limited := buildAdapters(adapterFiles(raw), nil, AdapterLimits{Work: 64})
	if !limited {
		t.Fatal("expected work limit")
	}
	for _, u := range units {
		if u.Fingerprint.Digest != "" {
			t.Fatal("work-capped inventory has digest")
		}
	}
	for _, value := range []string{`{`, strings.Repeat("x", (1<<20)+1)} {
		units, _ = Adapters(adapterFiles(map[string]string{"package.json": value}), nil)
		if len(units) != 1 || units[0].Fingerprint.Digest != "" {
			t.Fatal("bad manifest unqualified")
		}
	}
}

func TestPNPMLockDoesNotInterpretNPMWorkspaceField(t *testing.T) {
	units, _ := Adapters(adapterFiles(map[string]string{"package.json": `{"packageManager":"pnpm@10","workspaces":["packages/*"]}`, "pnpm-lock.yaml": "lockfileVersion: '9.0'\n", "packages/a/package.json": `{}`}), nil)
	if len(units) != 2 {
		t.Fatalf("pnpm applied npm membership %+v", units)
	}
	for _, u := range units {
		if u.ID == "pnpm:package.json" && len(u.Members) != 1 {
			t.Fatal("npm workspace grouped by pnpm")
		}
	}
}

func TestPythonAdjacentInputsAreAccounted(t *testing.T) {
	units, unassigned := Adapters(adapterFiles(map[string]string{"pyproject.toml": "[project]\nname='x'\nversion='1'\n", "setup.py": "from setuptools import setup\nsetup(name='x')\n", "setup.cfg": "[metadata]\nname=x\n"}), nil)
	if len(units) != 1 || len(unassigned) != 0 || len(units[0].Inputs) != 3 {
		t.Fatalf("adjacent manifests unassigned %+v %+v", units, unassigned)
	}
}

func TestPythonConstraintVariantsAreTrackedOrQualified(t *testing.T) {
	for _, directive := range []string{"-c constraints.txt", "-cconstraints.txt", "--constraint=constraints.txt", "--constraint constraints.txt"} {
		t.Run(directive, func(t *testing.T) {
			units, _ := Adapters(adapterFiles(map[string]string{"requirements.txt": directive + "\n", "constraints.txt": "requests<3\n"}), nil)
			var unit Unit
			for _, u := range units {
				if u.ID == "python:requirements.txt" {
					unit = u
				}
			}
			found := false
			for _, in := range unit.Inputs {
				found = found || in.Path == "constraints.txt"
			}
			if !found && unit.Coverage.LocalInputs != "partial" {
				t.Fatalf("constraint silently ignored %+v", unit)
			}
		})
	}
}

func TestPythonSharedUVSource(t *testing.T) {
	files := map[string]string{"a/pyproject.toml": "[project]\nname='a'\nversion='1'\ndependencies=['shared']\n[tool.uv.sources]\nshared={path='../shared'}\n", "b/pyproject.toml": "[project]\nname='b'\nversion='1'\ndependencies=['shared']\n[tool.uv.sources]\nshared={path='../shared'}\n", "shared/pyproject.toml": "[project]\nname='shared'\nversion='1'\n"}
	units, _ := Adapters(adapterFiles(files), nil)
	for _, u := range units {
		if u.ID == "python:shared/pyproject.toml" {
			continue
		}
		found := false
		for _, in := range u.Inputs {
			found = found || in.Path == "shared/pyproject.toml"
		}
		if !found {
			t.Fatal("shared uv source omitted", u.ID)
		}
	}
}

func Adapters(files []AdapterFile, facts map[string]declarations.PythonInputFacts) ([]Unit, []Unassigned) {
	u, ua, _ := buildAdapters(files, facts, AdapterLimits{Work: DefaultWork})
	return u, ua
}

func TestAdapterConflictingBytesWithIdenticalDigestField(t *testing.T) {
	first := adapterFiles(map[string]string{"package.json": "{}"})[0]
	second := first
	second.Data = []byte(`{"unexpected":true}`)
	for _, files := range [][]AdapterFile{{first, second, first}, {second, first, first}, {second}} {
		units, _ := Adapters(files, nil)
		if len(units) != 1 || units[0].Fingerprint.Digest != "" || units[0].Inputs[0].SHA256 != "" {
			t.Fatalf("trusted mismatched bytes: %+v", units)
		}
	}
}

func TestAdapterLimitsQualifySharedInventory(t *testing.T) {
	for _, files := range []map[string]string{
		{"a/package.json": "{}", "b/package.json": "{}"},
		{"settings.gradle": "include ':a', ':b'\n", "a/build.gradle": "", "b/build.gradle": ""},
	} {
		r := &Fragment{InventoryComplete: true}
		Extend(r, adapterFiles(files), nil, AdapterLimits{Work: 1})
		if r.InventoryComplete {
			t.Fatal("work limit did not qualify inventory")
		}
		for _, u := range r.Units {
			if u.Fingerprint.Digest != "" || u.Coverage.LocalInputs != "partial" || u.Coverage.LocalMembership != "partial" {
				t.Fatalf("overclaimed bounded result %+v", u)
			}
		}
	}
}

func adapterUnit(t *testing.T, files map[string]string, id string) Unit {
	t.Helper()
	units, _ := Adapters(adapterFiles(files), nil)
	for _, u := range units {
		if u.ID == id {
			return u
		}
	}
	t.Fatalf("unit %s not found: %+v", id, units)
	return Unit{}
}

func hasAdapterInput(u Unit, name string) bool {
	for _, in := range u.Inputs {
		if in.Path == name {
			return true
		}
	}
	return false
}

func hasAdapterRelation(u Unit, kind string) bool {
	for _, r := range u.Relationships {
		if r.Kind == kind {
			return true
		}
	}
	return false
}

func TestAdapterRecordBudgetBoundsShortPaths(t *testing.T) {
	a := adapterInventory{limits: AdapterLimits{Work: MaxWork}, textRemaining: 1024}
	p := a.newPlan("npm", "package.json")
	for i := range 32 {
		name := fmt.Sprintf("%d/package.json", i)
		a.add(p, name, "manifest")
		a.relation(p, "package.json", name, "workspace-member")
	}
	if !a.limited || len(p.inputs) == 0 || len(p.inputs) > 6 || len(p.unit.Relationships) > 6 {
		t.Fatalf("metadata budget ineffective: %d inputs and %d relationships", len(p.inputs), len(p.unit.Relationships))
	}
}
