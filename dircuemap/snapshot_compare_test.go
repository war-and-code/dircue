package dircuemap_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/schema"
)

const fixturePOM = "<project><groupId>example</groupId><artifactId>demo</artifactId><version>1</version><dependencies><dependency><groupId>org.example</groupId><artifactId>lib</artifactId><version>1</version></dependency></dependencies></project>\n"

func snapshotBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func saveFixture(t *testing.T, files map[string]string, opts dircuemap.SnapshotOptions) []byte {
	t.Helper()
	root := t.TempDir()
	writeInventoryFiles(t, root, files)
	s, err := dircuemap.Snapshot(t.Context(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	data := snapshotBytes(t, s)
	if _, err := dircuemap.ReadSnapshot(data); err != nil {
		t.Fatalf("cannot re-read snapshot: %v", err)
	}
	return data
}
func compareSaved(t *testing.T, a, b []byte) *dircuemap.SnapshotComparison {
	t.Helper()
	v, err := dircuemap.CompareSnapshots(a, b)
	if err != nil {
		t.Fatal(err)
	}
	var decoded any
	if err := json.Unmarshal(snapshotBytes(t, v), &decoded); err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateSnapshotComparison(decoded); err != nil {
		t.Fatal(err)
	}
	return v
}
func snapshotOptions() dircuemap.SnapshotOptions {
	return dircuemap.SnapshotOptions{Map: dircuemap.Options{Source: "directory"}, Targets: &dircuemap.TargetLimits{}}
}
func zipFixture(t *testing.T, name string) string {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, err := z.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write([]byte("nested")); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestCompareInventoryProofAndPartialPopulations(t *testing.T) {
	files := map[string]string{"lib/app.jar": "sameA", "stable.dll": "MZ", "old.nupkg": "old", "Containerfile": "FROM scratch\nCOPY . /app", "install.sh": "v1", "bundle.war": zipFixture(t, "lib/a.jar")}
	o := snapshotOptions()
	a := saveFixture(t, files, o)
	delete(files, "old.nupkg")
	files["lib/app.jar"] = "sameB"
	files["install.sh"] = "v2"
	files["bundle.war"] = zipFixture(t, "lib/b.jar")
	files["added.whl"] = "new"
	b := saveFixture(t, files, o)
	c := compareSaved(t, a, b)
	if c.Targets.Coverage != "partial" || !slices.Contains(c.Targets.Reasons, "container_context_unknown") {
		t.Fatal(c.Targets.ComparisonCoverage)
	}
	want := map[string]string{"lib/app.jar": "changed", "stable.dll": "unchanged", "old.nupkg": "removed", "added.whl": "added", "Containerfile": "unchanged", "lib/a.jar": "removed", "lib/b.jar": "added", "bundle.war": "changed"}
	for _, v := range c.Targets.Entries {
		if v.Status != want[v.Path] {
			t.Errorf("%s: %s", v.Path, v.Status)
		}
		delete(want, v.Path)
		if v.Path == "Containerfile" && v.ContextCoverage != "unknown" {
			t.Error("context equality inferred")
		}
		if v.Path == "lib/b.jar" && v.ParentArchive == "" {
			t.Error("missing parent")
		}
	}
	if len(want) > 0 {
		t.Fatal(want)
	}
	o.Targets = &dircuemap.TargetLimits{FileBytes: 4}
	partial := saveFixture(t, files, o)
	for _, v := range compareSaved(t, a, partial).Targets.Entries {
		if (v.Path == "lib/app.jar" || v.Path == "lib/a.jar") && v.Status != "unverified" {
			t.Errorf("prefix or opaque membership treated as proof: %+v", v)
		}
	}
	o.Targets = &dircuemap.TargetLimits{Rows: 1}
	limited := saveFixture(t, files, o)
	for _, v := range compareSaved(t, limited, b).Targets.Entries {
		if v.Base == nil && v.Status != "unverified" {
			t.Errorf("false addition: %+v", v)
		}
	}
	o.Map.MaxFiles = 2
	capped := saveFixture(t, files, o)
	if got := compareSaved(t, capped, b).Targets; !slices.Contains(got.Reasons, "tree_size_limit") || got.Coverage != "partial" {
		t.Errorf("tree cap: %+v", got)
	}
}

func TestCompareMixedUnitArtifactAndUnassigned(t *testing.T) {
	root := "<project><artifactId>parent</artifactId><modules><module>../child</module></modules></project>"
	files := map[string]string{"0.jar": "123x", "a/pom.xml": root, "b/pom.xml": root, "child/pom.xml": fixturePOM, "gone/pom.xml": fixturePOM}
	opts := snapshotOptions()
	opts.Targets.Rows = 1
	a := saveFixture(t, files, opts)
	delete(files, "gone/pom.xml")
	files["0.jar"] = "123y"
	files["child/pom.xml"] = strings.ReplaceAll(fixturePOM, ">1<", ">2<")
	b := saveFixture(t, files, opts)
	c := compareSaved(t, a, b)
	if len(c.Targets.Entries) != 1 || c.Targets.Entries[0].Status != "changed" || !slices.Contains(c.Targets.Reasons, "row_limit") {
		t.Fatal(c.Targets)
	}
	if len(c.Unassigned.Entries) != 1 || c.Unassigned.Entries[0].ObservedBytes != "different" || c.Unassigned.Entries[0].Status != "changed" {
		t.Fatal(c.Unassigned)
	}
	if !slices.ContainsFunc(c.ResolutionUnits.Units, func(v dircuemap.UnitChange) bool { return v.ID == "maven:gone/pom.xml" && v.Status == "removed" }) {
		t.Fatal(c.ResolutionUnits)
	}
	without := saveFixture(t, map[string]string{}, opts)
	if compareSaved(t, without, b).Unassigned.Entries[0].Status != "added" || compareSaved(t, b, without).Unassigned.Entries[0].Status != "removed" {
		t.Fatal("one-sided unassigned observations")
	}
}

func TestSelectionAndGenerationContexts(t *testing.T) {
	files := map[string]string{"pom.xml": fixturePOM, "tool.jar": "binary"}
	o := snapshotOptions()
	a := saveFixture(t, files, o)
	saved, err := dircuemap.ReadSnapshot(a)
	if err != nil {
		t.Fatal(err)
	}
	x, y := strings.Repeat("a", 64), strings.Repeat("b", 64)
	contexts := []dircuemap.GenerationContext{
		{Kind: "unit", ID: "maven:pom.xml", Scope: "runtime", SHA256: x},
		{Kind: "target", ID: saved.Targets.Entries[0].ID, Scope: "build", SHA256: y},
		{Kind: "member", ID: "pom.xml", Scope: "profile-a", SHA256: x},
	}
	o.Contexts = contexts
	base := saveFixture(t, files, o)
	o.Map.Workers = 8
	slices.Reverse(contexts)
	if z := saveFixture(t, files, o); !bytes.Equal(z, base) {
		t.Fatal("worker or context order changed observations")
	}
	contexts[0].Scope = "profile-b"
	contexts[2].SHA256 = y
	head := saveFixture(t, files, o)
	c := compareSaved(t, base, head)
	var states []string
	for _, v := range c.Contexts.Entries {
		states = append(states, v.Status)
	}
	if !slices.Equal(states, []string{"unavailable", "unavailable", "equal", "different"}) || c.ResolutionUnits.Units[0].Status != "unchanged" {
		t.Fatalf("%+v", c)
	}
	if got := compareSaved(t, a, base).Contexts; got.Coverage != "unavailable" || len(got.Entries) != 3 {
		t.Fatal(got)
	}
	o.ScopeSHA256 = x
	changed := compareSaved(t, head, saveFixture(t, files, o))
	if changed.Targets.Compatibility != "incompatible" || changed.ResolutionUnits.Units[0].Status != "unmappable" || changed.Contexts.Entries[0].Status != "incompatible" {
		t.Fatal(changed)
	}
	o.ScopeSHA256 = ""
	o.Map.MaxFiles = 80
	o.Map.ResolutionMaxFiles = 100
	o.Map.DeclarationMaxDocuments = 1
	bounded := compareSaved(t, head, saveFixture(t, files, o))
	if bounded.ResolutionUnits.Units[0].DependencyDelta.Coverage == "complete" || bounded.Targets.Coverage == "complete" {
		t.Fatal(bounded)
	}
	legacy := *saved
	legacy.Selection = nil
	legacy.ManifestFacts = nil
	legacy.Targets = nil
	old := compareSaved(t, snapshotBytes(t, legacy), a)
	if old.Targets.Coverage != "unavailable" || old.ResolutionUnits.Units[0].DependencyDelta.Coverage != "unavailable" {
		t.Fatal(old)
	}
	missing := saveFixture(t, files, dircuemap.SnapshotOptions{})
	if r := compareSaved(t, missing, missing); r.Targets.Coverage != "unavailable" || r.ResolutionUnits.Coverage != "unavailable" {
		t.Fatal(r)
	}
}

func TestReadSnapshotStrictOfflineContract(t *testing.T) {
	a := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	for _, b := range [][]byte{append([]byte(`{"kind":"snapshot",`), a[1:]...), append(slices.Clone(a), '0'), []byte(`{"kind":"secret","x":1e999999999}`), []byte(strings.Repeat("[", 80))} {
		if _, err := dircuemap.CompareSnapshots(a, b); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("accepted malformed head or leaked input: %v", err)
		}
	}
	for _, mutate := range []func(*dircuemap.SnapshotReport){
		func(s *dircuemap.SnapshotReport) { s.Targets.Entries[0].Identity.SHA256 = "" },
		func(s *dircuemap.SnapshotReport) {
			s.ManifestFacts.Files = append(s.ManifestFacts.Files, s.ManifestFacts.Files[0])
		},
		func(s *dircuemap.SnapshotReport) { s.Profile.Declarations.Source = "git" },
		func(s *dircuemap.SnapshotReport) { s.Selection.AncestorInputsUninspected = true },
		func(s *dircuemap.SnapshotReport) {
			s.Contexts = []dircuemap.GenerationContext{{Kind: "target", ID: "secret", Scope: "all", SHA256: strings.Repeat("0", 64)}}
		},
		func(s *dircuemap.SnapshotReport) {
			s.Map.ResolutionUnits.Units[0].Fingerprint.Digest = strings.Repeat("b", 64)
		},
	} {
		s, err := dircuemap.ReadSnapshot(a)
		if err != nil {
			t.Fatal(err)
		}
		mutate(s)
		if _, err = dircuemap.CompareSnapshots(snapshotBytes(t, s), a); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("invalid base: %v", err)
		}
	}
	for _, raw := range []string{"null", "{}", "[null]", `[{"id":"x","id":"y"}]`, `[{"id":"x","Kind":"unit","scope":"all","sha256":"na"}]`, strings.Repeat(" ", dircuemap.MaxContextBytes+1)} {
		if _, err := dircuemap.ParseGenerationContexts([]byte(raw)); err == nil {
			t.Error("accepted malformed context")
		}
	}
	o := snapshotOptions()
	for _, mutate := range []func(*dircuemap.SnapshotOptions){
		func(s *dircuemap.SnapshotOptions) { s.ScopeSHA256 = "invalid" },
		func(s *dircuemap.SnapshotOptions) { s.Targets = &dircuemap.TargetLimits{Rows: -1} },
		func(s *dircuemap.SnapshotOptions) {
			s.Contexts = make([]dircuemap.GenerationContext, dircuemap.MaxContexts+1)
		},
		func(s *dircuemap.SnapshotOptions) {
			s.Contexts = []dircuemap.GenerationContext{{Kind: "unit", ID: "unknown", Scope: "all", SHA256: strings.Repeat("a", 64)}}
		},
	} {
		opts := o
		mutate(&opts)
		if _, err := dircuemap.Snapshot(t.Context(), t.TempDir(), opts); err == nil {
			t.Error("accepted invalid snapshot controls")
		}
	}
}

func TestSavedGitSourceDistinctFromLocalInputs(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{"pom.xml": fixturePOM, "file.jar": "bytes"})
	run := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = root
		c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	run("init", "-q")
	take := func() []byte {
		run("add", ".")
		run("-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "fixture")
		o := snapshotOptions()
		o.Map.Source = "git"
		o.Map.Revision = "HEAD"
		s, err := dircuemap.Snapshot(t.Context(), root, o)
		if err != nil {
			t.Fatal(err)
		}
		return snapshotBytes(t, s)
	}
	a := take()
	writeInventoryFiles(t, root, map[string]string{"pom.xml": strings.Replace(fixturePOM, ">1</version></dependency>", ">2</version></dependency>", 1)})
	b := take()
	writeInventoryFiles(t, root, map[string]string{"README.md": "docs"})
	c := take()
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	ab, bc, ac := compareSaved(t, a, b), compareSaved(t, b, c), compareSaved(t, a, c)
	if bc.Base.Tree == bc.Head.Tree || bc.ResolutionUnits.Units[0].Status != "unchanged" {
		t.Fatal(bc)
	}
	if ac.Base.SHA256 != fmt.Sprintf("%x", sha256.Sum256(a)) || ac.Head.SHA256 != fmt.Sprintf("%x", sha256.Sum256(c)) || len(ac.ResolutionUnits.Units[0].DependencyDelta.Changed) != 1 || !reflect.DeepEqual(ab.ResolutionUnits, ac.ResolutionUnits) {
		t.Fatal(ac)
	}
	s, err := dircuemap.ReadSnapshot(c)
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(s.Targets.Entries)
	slices.Reverse(s.Profile.Declarations.Projects[0].Requirements)
	reordered := compareSaved(t, a, snapshotBytes(t, s))
	reordered.Head.SHA256 = ac.Head.SHA256
	if !reflect.DeepEqual(ac, reordered) {
		t.Fatal("serialization order changed comparison")
	}
}

func TestSnapshotStructuralEvidenceRoundTrip(t *testing.T) {
	dep := func(name, extra string) string {
		return "<dependency><groupId>example</groupId><artifactId>" + name + "</artifactId><version>1</version>" + extra + "</dependency>"
	}
	pom := func(deps, more string) []byte {
		return saveFixture(t, map[string]string{"pom.xml": "<project><groupId>example</groupId><artifactId>app</artifactId><version>1</version>" + more + "<dependencies>" + deps + "</dependencies></project>"}, snapshotOptions())
	}
	a, b := dep("a", ""), dep("b", "")
	base := pom(a+b, "")
	check := func(old, next []byte) dircuemap.DependencyDelta {
		t.Helper()
		return compareSaved(t, old, next).ResolutionUnits.Units[0].DependencyDelta
	}
	has := func(d dircuemap.DependencyDelta, code string) bool {
		return slices.ContainsFunc(d.StructuralChanges, func(c dircuemap.StructuralChange) bool { return c.Code == code })
	}
	// A and B may introduce different versions of X at equal depth. Neither
	// order nor removal evidence can identify the resulting transitive version.
	d := check(base, pom(b+a, ""))
	if !has(d, "declaration_order_changed") || len(d.Changed)+len(d.Added)+len(d.Removed) != 0 {
		t.Fatal(d)
	}
	d = check(base, pom(b, ""))
	if len(d.Removed) != 1 || d.Removed[0].Key != "example:a:jar" || has(d, "declaration_order_changed") {
		t.Fatal(d)
	}
	changed := strings.Replace(dep("a", "<exclusions><exclusion><groupId>example</groupId><artifactId>x</artifactId></exclusion></exclusions>"), "<version>1", "<version>2", 1)
	d = check(base, pom(changed+b, "<properties><revision>2</revision></properties>"))
	if len(d.Changed) != 1 || !has(d, "property_or_version_indirection_changed") || !has(d, "exclusions_changed") || d.Coverage != "partial" {
		t.Fatal(d)
	}
	d = check(base, pom(a+b, "<!-- comment -->"))
	if !has(d, "unexplained_input_change") || d.Coverage != "partial" {
		t.Fatal(d)
	}
	var big strings.Builder
	for i := 0; i < 129; i++ {
		big.WriteString(dep(fmt.Sprintf("lib-%d", i), ""))
	}
	d = check(pom(big.String()+a, ""), pom(a+big.String(), ""))
	if !has(d, "declaration_order_unknown") || d.Coverage != "partial" {
		t.Fatal(d)
	}
}

func TestUnreadableManifestCannotCarryDerivedEvidence(t *testing.T) {
	s, err := dircuemap.ReadSnapshot(saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions()))
	if err != nil {
		t.Fatal(err)
	}
	f := &s.ManifestFacts.Files[0]
	f.SHA256 = ""
	f.Status = "unreadable"
	f.RemainderSHA256 = ""
	f.OrderSHA256 = ""
	if _, err := dircuemap.ReadSnapshot(snapshotBytes(t, s)); err == nil {
		t.Fatal("accepted structural evidence on an unreadable manifest")
	}
}

func TestSavedCatalogScopeAndConsistency(t *testing.T) {
	files := map[string]string{"settings.gradle": "rootProject.name = 'app'\n", "build.gradle": "dependencies { implementation(libs.core) }\n"}
	opts := snapshotOptions()
	opts.Projects = true
	makeSnap := func(version string) []byte {
		files["gradle/libs.versions.toml"] = "[versions]\ncore='" + version + "'\n[libraries]\ncore={module='g:a',version.ref='core'}\n"
		return saveFixture(t, files, opts)
	}
	a := makeSnap("1")
	opts.Map.RegistryMaxConfigurations = 2
	b := makeSnap("2")
	c := compareSaved(t, a, b)
	d := c.ResolutionUnits.Units[0].DependencyDelta
	if len(d.Changed) != 1 || d.Changed[0].BaseValue.Version != "1" || d.Changed[0].HeadValue.Version != "2" || !slices.Contains(d.Reasons, "registry_observer_changed") {
		t.Fatal(d)
	}
	report, err := dircuemap.ReadSnapshot(a)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(d.StructuralChanges, func(s dircuemap.StructuralChange) bool {
		return s.Code == "central_management_changed" && s.Path == "gradle/libs.versions.toml"
	}) || slices.ContainsFunc(d.StructuralChanges, func(s dircuemap.StructuralChange) bool {
		return s.Code != "central_management_changed" && s.Path == "gradle/libs.versions.toml"
	}) {
		t.Fatalf("catalog failed to isolate the referenced version change: %+v", d)
	}
	for i := range report.ManifestFacts.Files {
		f := &report.ManifestFacts.Files[i]
		if len(f.CatalogEntries) > 0 {
			f.CatalogEntries = append(f.CatalogEntries, f.CatalogEntries[0])
			if _, err = dircuemap.ReadSnapshot(snapshotBytes(t, report)); err == nil {
				t.Fatal("accepted duplicate alias")
			}
			return
		}
	}
	t.Fatal("missing catalog")
}

func TestSnapshotNugetOverrideAndConditionalImport(t *testing.T) {
	save := func(override, extra string) []byte {
		return saveFixture(t, map[string]string{"app.csproj": `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="Example" ` + override + ` /></ItemGroup>` + extra + `</Project>`}, snapshotOptions())
	}
	c := compareSaved(t, save(`VersionOverride="1"`, ""), save("", `<Import Project="Other.props" Condition="'$(X)'=='1'" />`))
	d := c.ResolutionUnits.Units[0].DependencyDelta
	if len(d.Changed) != 1 || d.Changed[0].BaseValue.Version != "1" || d.Changed[0].HeadValue.Version != "" || d.Coverage != "partial" || !slices.ContainsFunc(d.StructuralChanges, func(s dircuemap.StructuralChange) bool { return s.Code == "conditional_imports_changed" }) {
		t.Fatal(d)
	}
}

func TestJarMetadataChangesDespiteWithheldFields(t *testing.T) {
	save := func(version string) []byte {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		for _, part := range [][2]string{
			{"META-INF/MANIFEST.MF", "Manifest-Version: 1.0\nPrivate-Field: private-canary\n\n"},
			{"META-INF/maven/example/app/pom.properties", "groupId=example\nartifactId=app\nversion=" + version + "\n"},
		} {
			w, err := z.Create(part[0])
			if err != nil {
				t.Fatal(err)
			}
			if _, err = w.Write([]byte(part[1])); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return saveFixture(t, map[string]string{"lib.jar": buf.String()}, snapshotOptions())
	}
	a, b := save("1"), save("2")
	if bytes.Contains(a, []byte("private-canary")) {
		t.Fatal("retained private field")
	}
	c := compareSaved(t, a, b).Targets
	if c.Coverage != "partial" || len(c.Entries) != 1 || c.Entries[0].Status != "changed" || c.Entries[0].MetadataStatus != "changed" {
		t.Fatal(c)
	}
	if compareSaved(t, a, a).Targets.Entries[0].MetadataStatus != "unverified" {
		t.Fatal("partial metadata equality")
	}
	if compareSaved(t, a, save("2\nversion=3")).Targets.Entries[0].MetadataStatus != "unverified" {
		t.Fatal("ambiguous metadata pair")
	}
}

func TestEmbeddedMemberIdentityFollowsCompleteArchiveBytes(t *testing.T) {
	const member = "BOOT-INF/lib/inner.jar"
	archive := zipFixture(t, member)
	save := func(data, doc string, hashLimit int64) []byte {
		opts := snapshotOptions()
		opts.Targets.HashBytes = hashLimit
		return saveFixture(t, map[string]string{"app.jar": data, "README.md": doc}, opts)
	}
	base := save(archive, "before", 0)
	check := func(before, after []byte, want, reason string) {
		t.Helper()
		c := compareSaved(t, before, after).Targets
		for _, row := range c.Entries {
			if row.Path != member {
				continue
			}
			if row.Status != want || row.Reason != reason || row.MetadataStatus != "unverified" || row.Base.Identity.SHA256 != "" || row.Head.Identity.SHA256 != "" {
				t.Fatalf("member: %+v", row)
			}
			if slices.Contains(c.Reasons, "unverified_targets") != (want == "unverified") {
				t.Fatal(c.Reasons)
			}
			return
		}
		t.Fatal("missing embedded member")
	}
	check(base, save(archive, "after", 0), "unchanged", "enclosing_archive_unchanged")
	// Alter the ZIP comment without changing its member listing.
	changed := archive[:len(archive)-2] + "\x01\x00x"
	check(base, save(changed, "after", 0), "unverified", "enclosing_archive_changed")
	limited := save(archive, "after", 4)
	check(base, limited, "unverified", "enclosing_archive_digest_unavailable")
	check(limited, limited, "unverified", "enclosing_archive_digest_unavailable")
	for _, mutate := range []func(*dircuemap.Target){
		func(e *dircuemap.Target) { e.Size++ },
		func(e *dircuemap.Target) { e.Kind = "compiled_artifact"; e.Membership = "" },
	} {
		s, err := dircuemap.ReadSnapshot(base)
		if err != nil {
			t.Fatal(err)
		}
		for i := range s.Targets.Entries {
			if s.Targets.Entries[i].Path == member {
				mutate(&s.Targets.Entries[i])
			}
		}
		check(base, snapshotBytes(t, s), "unverified", "inconsistent_archive_member")
	}
}

func TestNonArtifactTargetsRetainByteIdentityWithoutInspection(t *testing.T) {
	files := map[string]string{"Dockerfile": "FROM scratch", "pom.xml": fixturePOM, "oci-layout": "{}", "index.json": "{}", "blobs/sha256/1234": "blob", "docs/index.json": "{}"}
	base := saveFixture(t, files, snapshotOptions())
	files["index.json"] = "{\"manifests\":[]}"
	c := compareSaved(t, base, saveFixture(t, files, snapshotOptions()))
	if len(c.Targets.Entries) != 5 || c.Base.TargetCoverage.Inspection != "complete" || c.Base.TargetCoverage.InspectionBytes != 0 || !slices.Contains(c.Targets.Reasons, "container_context_unknown") || !slices.Contains(c.Targets.Reasons, "membership_unknown") {
		t.Fatal(c.Targets, c.Base.TargetCoverage)
	}
	for _, e := range c.Targets.Entries {
		want := "unchanged"
		if e.Path == "index.json" {
			want = "changed"
		}
		if e.Status != want || e.MetadataStatus != "not_applicable" || e.Head.Inspection.Metadata != nil || e.Head.Identity.Status != "complete" {
			t.Fatal(e)
		}
	}
}

func TestGenerationContextDiagnostics(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{`[{"id":"private",]`, "context JSON"},
		{`[{"id":"private","id":"other"}]`, "context JSON"},
		{`[{"kind":"member","id":"private","scope":"runtime","sha256":"invalid"}]`, "lowercase SHA-256"},
		{`[{"kind":"member","id":"","scope":"private","sha256":"` + strings.Repeat("a", 64) + `"}]`, "unique unit"},
	} {
		_, err := dircuemap.ParseGenerationContexts([]byte(tc.input))
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private") {
			t.Errorf("expected redacted %q, got %v", tc.want, err)
		}
	}
}

func TestTargetByteAndInspectionCoverage(t *testing.T) {
	opts := snapshotOptions()
	for name, data := range map[string]string{
		"opaque.jar": "opaque", "Dockerfile": "FROM scratch", "embedded.jar": zipFixture(t, "lib/a.jar"),
	} {
		t.Run(name, func(t *testing.T) {
			base := saveFixture(t, map[string]string{name: data}, opts)
			got := compareSaved(t, base, base).Targets
			if got.Coverage != "partial" || got.IdentityCoverage != "complete" || got.InspectionCoverage != "partial" {
				t.Fatal(got)
			}
			for _, e := range got.Entries {
				if e.Status != "unchanged" {
					t.Error(e)
				}
			}
		})
	}
	files := map[string]string{"pom.xml": fixturePOM}
	base := saveFixture(t, files, opts)
	if got := compareSaved(t, base, base).Targets; got.IdentityCoverage != "complete" || got.InspectionCoverage != "complete" || got.Coverage != "complete" {
		t.Fatal(got)
	}
	opts.Targets.HashBytes = 1
	if got := compareSaved(t, base, saveFixture(t, files, opts)).Targets; got.IdentityCoverage != "partial" || got.InspectionCoverage != "complete" || got.Coverage != "partial" {
		t.Fatal(got)
	}
	opts.Targets = nil
	if got := compareSaved(t, base, saveFixture(t, files, opts)).Targets; got.IdentityCoverage != "unavailable" || got.InspectionCoverage != "unavailable" {
		t.Fatal(got)
	}
}
