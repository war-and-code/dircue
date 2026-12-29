package resolution

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func cargoFiles() map[string]string {
	return map[string]string{
		"Cargo.toml":               "[workspace]\nmembers=['crates/*']\nexclude=['crates/skip']\n[workspace.dependencies]\nserde='1'\n",
		"Cargo.lock":               "version = 3\n",
		"crates/app/Cargo.toml":    "[package]\nname='app'\nversion='1.0.0'\n[dependencies]\nserde.workspace=true\n",
		"crates/skip/Cargo.toml":   "[package]\nname='skip'\nversion='1.0.0'\n",
		"nested/Cargo.toml":        "[workspace]\nmembers=['member']\n",
		"nested/member/Cargo.toml": "[package]\nname='member'\nversion='1.0.0'\n",
	}
}
func TestCargoWorkspaceInputsAndFingerprints(t *testing.T) {
	files := cargoFiles()
	root := adapterUnit(t, files, "cargo:Cargo.toml")
	if root.Coverage.LocalMembership != "complete" || root.Fingerprint.Status != "complete" || !slices.Contains(root.Members, "crates/app/Cargo.toml") || slices.Contains(root.Members, "crates/skip/Cargo.toml") {
		t.Fatalf("root: %+v", root)
	}
	for _, want := range []string{"Cargo.toml", "Cargo.lock", "crates/app/Cargo.toml"} {
		found := false
		for _, in := range root.Inputs {
			if in.Path == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing %s: %+v", want, root.Inputs)
		}
	}
	independent := adapterUnit(t, files, "cargo:nested/Cargo.toml")
	edit := cargoFiles()
	edit["Cargo.toml"] = strings.Replace(edit["Cargo.toml"], "serde='1'", "serde='2'", 1)
	if next := adapterUnit(t, edit, "cargo:Cargo.toml"); next.Fingerprint.Digest == root.Fingerprint.Digest {
		t.Fatal("shared dependency change ignored")
	}
	if next := adapterUnit(t, edit, "cargo:nested/Cargo.toml"); next.Fingerprint.Digest != independent.Fingerprint.Digest {
		t.Fatal("independent workspace changed")
	}
	edit = cargoFiles()
	edit["Cargo.lock"] = "version = 4\n"
	if adapterUnit(t, edit, "cargo:Cargo.toml").Fingerprint.Digest == root.Fingerprint.Digest {
		t.Fatal("lock edit ignored")
	}
	delete(edit, "Cargo.lock")
	if adapterUnit(t, edit, "cargo:Cargo.toml").Fingerprint.Digest == root.Fingerprint.Digest {
		t.Fatal("lock deletion ignored")
	}
	edit = cargoFiles()
	edit["README.md"] = "different"
	if adapterUnit(t, edit, "cargo:Cargo.toml").Fingerprint.Digest != root.Fingerprint.Digest {
		t.Fatal("README changed fingerprint")
	}
	edit = cargoFiles()
	edit["crates/new/Cargo.toml"] = edit["crates/app/Cargo.toml"]
	delete(edit, "crates/app/Cargo.toml")
	if adapterUnit(t, edit, "cargo:Cargo.toml").Fingerprint.Digest == root.Fingerprint.Digest {
		t.Fatal("member move ignored")
	}
}
func TestCargoDeterministicAndPathEvidence(t *testing.T) {
	files := cargoFiles()
	files["Cargo.toml"] = strings.Replace(files["Cargo.toml"], "'crates/skip'", "'crates/skip','external'", 1)
	files["crates/app/Cargo.toml"] += "[target.'cfg(unix)'.dependencies]\nlocal={path='../../external',optional=true}\n"
	files["external/Cargo.toml"] = "[package]\nname='local'\nversion='1.0.0'\n"
	ordered := adapterFiles(files)
	u, ua := Adapters(ordered, nil)
	slices.Reverse(ordered)
	v, va := Adapters(ordered, nil)
	if !reflect.DeepEqual(u, v) || !reflect.DeepEqual(ua, va) {
		t.Fatal("input order changes output")
	}
	root := adapterUnit(t, files, "cargo:Cargo.toml")
	if slices.Contains(root.Members, "external/Cargo.toml") {
		t.Fatal("external path dependency merged into workspace")
	}
	found := false
	for _, r := range root.Relationships {
		if r.Kind == "local-path-dependency" && r.To == "external/Cargo.toml" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing local path evidence: %+v", root)
	}
}
func BenchmarkCargoWorkspace(b *testing.B) {
	files := cargoFiles()
	for i := 0; i < b.N; i++ {
		Adapters(adapterFiles(files), nil)
	}
}

func TestCargoExplicitWorkspacePointerAndIncompleteInputs(t *testing.T) {
	files := map[string]string{"Cargo.toml": "[workspace]\nmembers=['pkg']\n", "pkg/Cargo.toml": "[package]\nname='app'\nversion='1.0.0'\nworkspace='..'\n"}
	u := adapterUnit(t, files, "cargo:Cargo.toml")
	if u.Fingerprint.Status != "complete" || !slices.Contains(u.Members, "pkg/Cargo.toml") {
		t.Fatalf("explicit pointer: %+v", u)
	}
	list := adapterFiles(files)
	for i := range list {
		if list[i].Path == "pkg/Cargo.toml" {
			list[i].Status = "unreadable"
			list[i].Data = nil
			list[i].SHA256 = ""
		}
	}
	units, _ := Adapters(list, nil)
	for _, u := range units {
		if u.Ecosystem == "cargo" && u.Fingerprint.Status == "complete" {
			t.Fatalf("unreadable manifest accepted: %+v", u)
		}
	}
	files["Cargo.toml"] = "[workspace]\nmembers=['../../outside']\n"
	u = adapterUnit(t, files, "cargo:Cargo.toml")
	if u.Coverage.LocalMembership != "partial" || u.Fingerprint.Digest != "" {
		t.Fatalf("outside member accepted: %+v", u)
	}
}

func TestCargoOwnershipAndWorkLimits(t *testing.T) {
	files := map[string]string{"Cargo.toml": "[workspace]\nmembers=['pkg']\n", "other/Cargo.toml": "[workspace]\nmembers=['../pkg']\n", "pkg/Cargo.toml": "[package]\nname='pkg'\nversion='1.0.0'\n"}
	units, _ := Adapters(adapterFiles(files), nil)
	for _, u := range units {
		if u.Ecosystem == "cargo" && (u.Fingerprint.Status == "complete" || u.Coverage.LocalMembership != "partial") {
			t.Fatalf("competing roots accepted: %+v", u)
		}
		if u.Ecosystem == "cargo" && u.ID != "cargo:pkg/Cargo.toml" && slices.Contains(u.Members, "pkg/Cargo.toml") {
			t.Fatalf("ambiguous member assigned to root: %+v", u)
		}
	}
	files = cargoFiles()
	f := &Fragment{Version: Version, RuleSet: RuleSet, InventoryComplete: true, Units: []Unit{}, Unassigned: []Unassigned{}}
	Extend(f, adapterFiles(files), nil, AdapterLimits{Work: 1})
	if f.InventoryComplete {
		t.Fatal("work exhaustion omitted without qualifying inventory")
	}
	for _, u := range f.Units {
		if u.Ecosystem == "cargo" && u.Fingerprint.Status == "complete" {
			t.Fatal("bounded work accepted complete fingerprint")
		}
	}
}

func TestCargoUnlistedNestedMembershipIsPartial(t *testing.T) {
	files := map[string]string{
		"Cargo.toml":          "[workspace]\nmembers=[]\nexclude=['excluded']\n",
		"unlisted/Cargo.toml": "[package]\nname='unlisted'\nversion='1.0.0'\n",
		"excluded/Cargo.toml": "[package]\nname='excluded'\nversion='1.0.0'\n",
	}
	u := adapterUnit(t, files, "cargo:unlisted/Cargo.toml")
	if u.Coverage.LocalMembership != "partial" || u.Fingerprint.Status != "partial" {
		t.Fatalf("unlisted package has complete membership: %+v", u)
	}
	excluded := adapterUnit(t, files, "cargo:excluded/Cargo.toml")
	if excluded.Coverage.LocalMembership != "complete" {
		t.Fatalf("explicitly excluded package should remain independent: %+v", excluded)
	}
}

func TestCargoConditionalPathDependencyEvidence(t *testing.T) {
	files := map[string]string{
		"Cargo.toml":       "[package]\nname='app'\nversion='1.0.0'\n[target.'cfg(unix)'.dependencies]\nlocal={path='local',optional=true,features=['x']}\n",
		"local/Cargo.toml": "[package]\nname='local'\nversion='1.0.0'\n",
	}
	u := adapterUnit(t, files, "cargo:Cargo.toml")
	for _, code := range []string{"cargo_dependency_optional", "cargo_dependency_target", "cargo_dependency_features"} {
		if !slices.ContainsFunc(u.Conditions, func(c mapdoc.ResolutionCondition) bool {
			return c.Path == "Cargo.toml" && c.Code == code && c.State == "unevaluated"
		}) {
			t.Errorf("missing %s: %+v", code, u.Conditions)
		}
	}
	if !slices.ContainsFunc(u.Relationships, func(r Relationship) bool { return r.Kind == "local-path-dependency" && r.To == "local/Cargo.toml" }) {
		t.Fatalf("missing dependency relationship: %+v", u.Relationships)
	}
}

func TestCargoDefaultFeaturesDoesNotImplyFeaturesList(t *testing.T) {
	files := map[string]string{
		"Cargo.toml":       "[package]\nname='app'\nversion='1.0.0'\n[dependencies]\nlocal={path='local',default-features=false}\n",
		"local/Cargo.toml": "[package]\nname='local'\nversion='1.0.0'\n",
	}
	u := adapterUnit(t, files, "cargo:Cargo.toml")
	if slices.ContainsFunc(u.Conditions, func(c mapdoc.ResolutionCondition) bool { return c.Code == "cargo_dependency_features" }) {
		t.Fatalf("default-features misidentified as a features list: %+v", u.Conditions)
	}
}

func TestCargoBuildAndRegistryConditions(t *testing.T) {
	files := map[string]string{
		"Cargo.toml": `[package]
name = "app"
version = "1.0.0"
build = "build.rs"
[dependencies]
serde = { version="1", optional=true, features=["derive"] }
other = { version="1", optional=true }
[target.'cfg(unix)'.dependencies]
libc = "0.2"
`,
		"build.rs":   "fn main() {}",
		"Cargo.lock": "version = 3\n",
	}
	u := adapterUnit(t, files, "cargo:Cargo.toml")
	if u.Fingerprint.Status != "complete" || hasAdapterInput(u, "build.rs") {
		t.Fatal(u)
	}
	for _, code := range []string{"cargo_dependency_target", "cargo_dependency_features", "cargo_dependency_optional"} {
		if !slices.Contains(u.Conditions, mapdoc.ResolutionCondition{Path: "Cargo.toml", Code: code, State: "unevaluated"}) {
			t.Fatalf("missing %s: %+v", code, u)
		}
	}
	if len(u.Conditions) != 3 {
		t.Fatalf("duplicate conditions: %v", u.Conditions)
	}
	delete(files, "build.rs")
	if v := adapterUnit(t, files, "cargo:Cargo.toml"); v.Fingerprint != u.Fingerprint {
		t.Fatal("source-only build script affected local dependency inputs")
	}
}

func TestCargoPathInputRoleIndependentOfVisitOrder(t *testing.T) {
	files := map[string]string{
		"Cargo.toml":          "[workspace]\nmembers=['app','shared']\nexclude=['external']\n",
		"app/Cargo.toml":      "[package]\nname='app'\nversion='1.0.0'\n[dependencies]\nshared={path='../shared'}\nexternal={path='../external'}\n",
		"shared/Cargo.toml":   "[package]\nname='shared'\nversion='1.0.0'\n",
		"external/Cargo.toml": "[package]\nname='external'\nversion='1.0.0'\n",
	}
	u := adapterUnit(t, files, "cargo:Cargo.toml")
	roles := map[string][]string{}
	for _, in := range u.Inputs {
		roles[in.Path] = in.Roles
	}
	if !slices.Equal(roles["external/Cargo.toml"], []string{"dependency-input"}) || !slices.Equal(roles["shared/Cargo.toml"], []string{"dependency-input", "manifest"}) || slices.Contains(u.Members, "external/Cargo.toml") || u.Fingerprint.Status != "complete" {
		t.Fatalf("%+v", u)
	}
}
