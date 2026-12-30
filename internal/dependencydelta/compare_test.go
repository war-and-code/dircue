package dependencydelta

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/manifestfacts"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func saved(t *testing.T, ecosystem, name, src string) (*mapdoc.ResolutionUnit, *Index) {
	t.Helper()
	data := []byte(src)
	c := declarations.New("directory", "", 0)
	c.Add(name, &declarations.Candidate{Path: name, Size: int64(len(data)), Read: func(context.Context, int64) ([]byte, int64, error) { return data, int64(len(data)), nil }})
	r, err := c.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	facts := manifestfacts.New()
	facts.Observe(name, "complete", data)
	sum := sha256.Sum256(data)
	h := hex.EncodeToString(sum[:])
	u := &mapdoc.ResolutionUnit{Ecosystem: ecosystem, Members: []string{name}, Inputs: []mapdoc.ResolutionInput{{Path: name, Status: "complete", SHA256: h, Roles: []string{"manifest"}}}, Coverage: mapdoc.ResolutionCoverage{LocalMembership: "complete", LocalInputs: "complete"}}
	return u, NewIndex(r, facts.Result())
}
func signal(d Delta, s string) bool {
	return slices.ContainsFunc(d.StructuralChanges, func(v Signal) bool { return v.Code == s })
}
func TestLiteralEcosystemChanges(t *testing.T) {
	tests := []struct{ ecosystem, name, base, head, key string }{
		{"npm", "package.json", `{"name":"app","dependencies":{"@scope/lib":"^1"}}`, `{"name":"app","dependencies":{"@scope/lib":"^2"}}`, "@scope/lib"},
		{"pnpm", "package.json", `{"name":"app","dependencies":{"a":"1"}}`, `{"name":"app","dependencies":{"a":"2"}}`, "a"},
		{"yarn", "package.json", `{"name":"app","dependencies":{"a":"1"}}`, `{"name":"app","dependencies":{"a":"2"}}`, "a"},
		{"go", "go.mod", "module example.org/app\n\ngo 1.26\nrequire example.org/lib v1.0.0\n", "module example.org/app\n\ngo 1.26\nrequire example.org/lib v1.1.0\n", "example.org/lib"},
		{"python", "requirements.txt", "Example_Pkg==1\n", "example-pkg==2\n", "example-pkg"},
		{"cargo", "Cargo.toml", "[package]\nname = 'app'\nversion = '0.1.0'\n[dependencies]\nfoo_bar = '1'\n", "[package]\nname = 'app'\nversion = '0.1.0'\n[dependencies]\nfoo-bar = '2'\n", "foo-bar"},
		{"nuget", "app.csproj", `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="Example.Pkg" VersionOverride="1" /></ItemGroup></Project>`, `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="example.pkg" VersionOverride="2" /></ItemGroup></Project>`, "example.pkg"},
	}
	for _, tt := range tests {
		t.Run(tt.ecosystem, func(t *testing.T) {
			a, x := saved(t, tt.ecosystem, tt.name, tt.base)
			b, y := saved(t, tt.ecosystem, tt.name, tt.head)
			d := Compare(a, b, x, y, Limits{})
			if len(d.Changed) != 1 || d.Changed[0].HeadValue.Key != tt.key || len(d.Added) != 0 || len(d.Removed) != 0 {
				t.Fatalf("delta: %+v; projects: %+v / %+v", d, x.projects, y.projects)
			}
			// Reordering retained observations must not alter comparison output.
			before, _ := json.Marshal(d)
			for _, p := range x.projects {
				slices.Reverse(p.records)
			}
			slices.Reverse(a.Inputs)
			after, _ := json.Marshal(Compare(a, b, x, y, Limits{}))
			if string(before) != string(after) {
				t.Fatal("attachment ordering changed delta")
			}
		})
	}
}
func TestMavenMediationOrderRemovalAndStructuralRemainder(t *testing.T) {
	dep := func(name string) string {
		return `<dependency><groupId>g</groupId><artifactId>` + name + `</artifactId><version>1</version></dependency>`
	}
	pom := func(body string) string {
		return `<project><modelVersion>4.0.0</modelVersion><groupId>g</groupId><artifactId>app</artifactId><version>1</version><dependencies>` + body + `</dependencies></project>`
	}
	// A and B may introduce different X versions at equal depth. Saved direct
	// declarations cannot determine X; only the mediation-sensitive order is kept.
	a, x := saved(t, "maven", "pom.xml", pom(dep("A")+dep("B")))
	b, y := saved(t, "maven", "pom.xml", pom(dep("B")+dep("A")))
	d := Compare(a, b, x, y, Limits{})
	if !signal(d, "declaration_order_changed") || len(d.Changed) != 0 || d.Coverage != "complete" {
		t.Fatalf("order: %+v", d)
	}
	b, y = saved(t, "maven", "pom.xml", pom(dep("B")))
	d = Compare(a, b, x, y, Limits{})
	if len(d.Removed) != 1 || d.Removed[0].Coordinate != "g:A" || signal(d, "declaration_order_changed") {
		t.Fatalf("removal: %+v", d)
	}
	b, y = saved(t, "maven", "pom.xml", strings.Replace(pom(dep("A")+dep("B")), "<version>1</version></dependency>", "<version>2</version></dependency>", 1))
	d = Compare(a, b, x, y, Limits{})
	if len(d.Changed) != 1 || len(d.StructuralChanges) != 0 || d.Coverage != "complete" {
		t.Fatalf("literal bump: %+v", d)
	}
	b, y = saved(t, "maven", "pom.xml", strings.Replace(pom(dep("A")+dep("B")), "</project>", "<properties><x.version>2</x.version></properties></project>", 1))
	d = Compare(a, b, x, y, Limits{})
	if !signal(d, "unexplained_input_change") || d.Coverage != "partial" {
		t.Fatalf("property: %+v", d)
	}
	b, y = saved(t, "maven", "pom.xml", strings.Replace(pom(dep("A")+dep("B")), "</dependency>", "<exclusions><exclusion><groupId>g</groupId><artifactId>X</artifactId></exclusion></exclusions></dependency>", 1))
	d = Compare(a, b, x, y, Limits{})
	if d.Coverage != "partial" || !signal(d, "exclusions_changed") {
		t.Fatalf("exclusion: %+v", d)
	}
	a, x = saved(t, "maven", "pom.xml", pom(dep("A")+dep("B")+dep("C")))
	b, y = saved(t, "maven", "pom.xml", pom(dep("C")+dep("B")))
	d = Compare(a, b, x, y, Limits{})
	if len(d.Removed) != 1 || !signal(d, "declaration_order_changed") {
		t.Fatalf("mixed removal and reorder: %+v", d)
	}
	a, x = saved(t, "maven", "pom.xml", pom(dep("A")+dep("B")))
	combined := strings.Replace(pom(dep("A")+dep("B")), "<version>1</version></dependency>", "<version>2</version></dependency>", 1)
	combined = strings.Replace(combined, "</dependencies>", "</dependencies><properties><x.version>2</x.version></properties><description>changed</description>", 1)
	combined = strings.Replace(combined, "<artifactId>B</artifactId><version>1</version></dependency>", "<artifactId>B</artifactId><version>1</version><exclusions><exclusion><groupId>g</groupId><artifactId>X</artifactId></exclusion></exclusions></dependency>", 1)
	b, y = saved(t, "maven", "pom.xml", combined)
	d = Compare(a, b, x, y, Limits{})
	if len(d.Changed) != 1 || !signal(d, "exclusions_changed") || !signal(d, "property_or_version_indirection_changed") || !signal(d, "unexplained_input_change") || d.Coverage != "partial" {
		t.Fatalf("combined independent structural and direct evidence: %+v", d)
	}
}
func TestVariantMatchingAndBounds(t *testing.T) {
	a, x := saved(t, "maven", "pom.xml", `<project><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version>1</version><type>jar</type></dependency></dependencies></project>`)
	b, y := saved(t, "maven", "pom.xml", `<project><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version>1</version><type>zip</type></dependency></dependencies></project>`)
	d := Compare(a, b, x, y, Limits{})
	if len(d.Changed) != 1 || d.Changed[0].HeadValue.Type != "zip" {
		t.Fatalf("variant: %+v", d)
	}
	b, y = saved(t, "npm", "package.json", `{"name":"app","dependencies":{"a":"1","b":"2","c":"3"}}`)
	d = Compare(nil, b, nil, y, Limits{Rows: 1, OutputBytes: 1024})
	if !signal(d, "delta_limit_reached") || d.Coverage != "partial" || len(d.Added)+len(d.StructuralChanges) > 1 {
		t.Fatalf("limit: %+v", d)
	}
	d = Compare(nil, b, nil, y, Limits{ValueBytes: 1})
	if d.Coverage != "partial" || len(d.Added) > 0 {
		t.Fatalf("value bound: %+v", d)
	}
}
func TestUncertaintyAndCredentialWithholding(t *testing.T) {
	a, x := saved(t, "npm", "package.json", `{"dependencies":{"a":"1"}}`)
	b, y := saved(t, "npm", "package.json", `{"dependencies":{"a":"2","private":"https://user:secret-token@example.com/a"},"scripts":{"build":"secret-token"}}`)
	d := Compare(a, b, x, y, Limits{})
	v, _ := json.Marshal(d)
	if strings.Contains(string(v), "secret-token") || strings.Contains(string(v), "user:") {
		t.Fatalf("leak: %s", v)
	}
	if d.Coverage != "partial" || len(d.Changed) != 1 || !signal(d, "unexplained_input_change") {
		t.Fatalf("combined: %+v", d)
	}
	y.files = map[string]manifestfacts.File{}
	d = Compare(a, b, x, y, Limits{})
	if !signal(d, "unmodeled_or_conditional_declaration") || d.Coverage != "partial" {
		t.Fatal(d)
	}
	if d = Compare(a, b, nil, y, Limits{}); d.Coverage != "unavailable" || len(d.Added) > 0 {
		t.Fatal(d)
	}
}
func TestNuGetDirectOverrideRemoval(t *testing.T) {
	a, x := saved(t, "nuget", "app.csproj", `<Project><ItemGroup><PackageReference Include="Pkg" VersionOverride="1" /></ItemGroup></Project>`)
	b, y := saved(t, "nuget", "app.csproj", `<Project><ItemGroup><PackageReference Include="Pkg" /></ItemGroup></Project>`)
	d := Compare(a, b, x, y, Limits{})
	if len(d.Changed) != 1 || d.Changed[0].BaseValue.Version != "1" || d.Changed[0].HeadValue.Version != "" {
		t.Fatalf("override: %+v", d)
	}
	b, y = saved(t, "nuget", "app.csproj", `<Project><Import Project="Other.props" Condition="'$(X)' == '1'"/><ItemGroup><PackageReference Include="Pkg" VersionOverride="2" /></ItemGroup></Project>`)
	d = Compare(a, b, x, y, Limits{})
	if d.Coverage != "partial" || len(d.Changed) != 1 || len(d.StructuralChanges) == 0 {
		t.Fatalf("import: %+v", d)
	}
}
func TestGradleLiteralAndAmbiguity(t *testing.T) {
	a, x := saved(t, "gradle", "build.gradle", `dependencies { implementation 'g:a:1' }`)
	b, y := saved(t, "gradle", "build.gradle", `dependencies { implementation 'g:a:2' }`)
	a.GradleDependencies = []mapdoc.GradleDependency{{Kind: "dependency", State: "declared", Configuration: "implementation", Value: "g:a:1", Evidence: "build.gradle"}}
	b.GradleDependencies = []mapdoc.GradleDependency{{Kind: "dependency", State: "declared", Configuration: "implementation", Value: "g:a:2", Evidence: "build.gradle"}}
	d := Compare(a, b, x, y, Limits{})
	if len(d.Changed) != 1 || d.Coverage != "partial" {
		t.Fatalf("gradle: %+v", d)
	}
	for _, spec := range []string{"[1,2)", "]1,2[", "1.+"} {
		b.GradleDependencies[0].Value = "g:a:" + spec
		d := Compare(a, b, x, y, Limits{})
		if len(d.Changed) != 1 || d.Changed[0].HeadValue.Version != spec {
			t.Fatalf("gradle version %q: %+v", spec, d)
		}
	}
	q := x.projects["build.gradle"]
	q.records = []Declaration{{Manifest: "build.gradle", Ecosystem: "maven", Key: "g:a:jar", Coordinate: "g:a", Version: "1"}, {Manifest: "build.gradle", Ecosystem: "maven", Key: "g:a:zip", Coordinate: "g:a", Version: "2"}}
	x.projects["build.gradle"] = q
	q = y.projects["build.gradle"]
	q.records = []Declaration{{Manifest: "build.gradle", Ecosystem: "maven", Key: "g:a:jar", Coordinate: "g:a", Version: "3"}, {Manifest: "build.gradle", Ecosystem: "maven", Key: "g:a:zip", Coordinate: "g:a", Version: "4"}}
	y.projects["build.gradle"] = q
	d = Compare(a, b, x, y, Limits{})
	if !signal(d, "ambiguous_declaration_match") || len(d.Removed) != 2 || len(d.Added) != 2 {
		t.Fatalf("ambiguous: %+v", d)
	}
}

func TestUnsupportedSensitiveAndMalformedSavedObservations(t *testing.T) {
	u, x := saved(t, "ruby", "Gemfile", "source 'https://example.org'\ngem 'rake'\n")
	d := Compare(u, u, x, x, Limits{})
	if d.Coverage != "partial" || !signal(d, "unmodeled_or_conditional_declaration") {
		t.Fatalf("unsupported appeared complete: %+v", d)
	}
	for _, r := range []declarations.Requirement{
		{Kind: "maven-dependency", Value: "g:a:token=private-canary", State: "declared"},
		{Kind: "npm-dependency", Value: "a@1", State: "declared", Condition: "evilDependencies"},
	} {
		if _, relevant, ok := parse("package.json", r); !relevant || ok {
			t.Fatalf("unsafe saved requirement accepted: %+v", r)
		}
	}
	u, x = saved(t, "gradle", "build.gradle", "dependencies {}")
	for _, v := range []string{"g:a:", "g:a:token=private-canary", "g:a:1; secret=private-canary", "g:a:ghp_private-canary", "g:a:https://example.org"} {
		u.GradleDependencies = []mapdoc.GradleDependency{{Kind: "dependency", State: "declared", Configuration: "implementation", Value: v, Evidence: "build.gradle"}}
		d = Compare(nil, u, nil, x, Limits{})
		data, _ := json.Marshal(d)
		if len(d.Added) != 0 || strings.Contains(string(data), "private-canary") {
			t.Fatalf("unsafe Gradle value: %s", data)
		}
	}
}

func TestMixedPopulationCommonOrderAndLimitedVariants(t *testing.T) {
	if changed, ambiguous := commonOrderChanged([]string{"A", "B", "C"}, []string{"C", "B", "D"}); !changed || ambiguous {
		t.Fatal("lost common relative reorder")
	}
	if changed, ambiguous := commonOrderChanged([]string{"A", "B", "C"}, []string{"B", "C", "D"}); changed || ambiguous {
		t.Fatal("addition/removal manufactured order change")
	}
	if _, ambiguous := commonOrderChanged([]string{"A", "A", "B"}, []string{"B", "A"}); !ambiguous {
		t.Fatal("duplicate occurrence matching unqualified")
	}
	a, x := saved(t, "maven", "pom.xml", `<project><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version>1</version><type>jar</type></dependency></dependencies></project>`)
	b, y := saved(t, "maven", "pom.xml", `<project><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version>1</version><type>zip</type></dependency></dependencies></project>`)
	y.partial = true
	d := Compare(a, b, x, y, Limits{})
	if len(d.Changed) != 0 || len(d.Added) != 1 || len(d.Removed) != 1 || !signal(d, "ambiguous_declaration_match") {
		t.Fatalf("limited variant guessed pairing: %+v", d)
	}
}
func TestNormalizedSpellingAloneIsNotDependencyChange(t *testing.T) {
	for _, tt := range []struct{ ecosystem, name, base, head string }{
		{"nuget", "app.csproj", `<Project><ItemGroup><PackageReference Include="Example.Pkg" Version="1"/></ItemGroup></Project>`, `<Project><ItemGroup><PackageReference Include="example.pkg" Version="1"/></ItemGroup></Project>`},
		{"python", "requirements.txt", "Example_Pkg==1\n", "example-pkg==1\n"},
		{"cargo", "Cargo.toml", "[package]\nname='app'\nversion='1'\n[dependencies]\nfoo_bar='1'\n", "[package]\nname='app'\nversion='1'\n[dependencies]\nfoo-bar='1'\n"},
	} {
		t.Run(tt.ecosystem, func(t *testing.T) {
			a, x := saved(t, tt.ecosystem, tt.name, tt.base)
			b, y := saved(t, tt.ecosystem, tt.name, tt.head)
			d := Compare(a, b, x, y, Limits{})
			if len(d.Added)+len(d.Removed)+len(d.Changed) != 0 {
				t.Fatalf("normalized spelling manufactured dependency change: %+v", d)
			}
		})
	}
}
func TestUnchangedDirectDeclarationsNeedBoundManifestFacts(t *testing.T) {
	u, x := saved(t, "npm", "package.json", `{"name":"app","dependencies":{"a":"1"}}`)
	for _, kind := range []string{"missing", "conflicting", "unseparated"} {
		t.Run(kind, func(t *testing.T) {
			_, y := saved(t, "npm", "package.json", `{"name":"app","dependencies":{"a":"1"}}`)
			f := y.files["package.json"]
			switch kind {
			case "missing":
				delete(y.files, "package.json")
			case "conflicting":
				f.SHA256 = strings.Repeat("f", 64)
				y.files["package.json"] = f
			case "unseparated":
				f.RemainderSHA256 = ""
				y.files["package.json"] = f
			}
			d := Compare(u, u, x, y, Limits{})
			if d.Coverage != "partial" || len(d.Added)+len(d.Removed)+len(d.Changed) != 0 || len(d.StructuralChanges) == 0 {
				t.Fatalf("missing bound structural evidence appeared complete: %+v", d)
			}
		})
	}
}
func TestDuplicateMavenRemovalDoesNotAssertReorder(t *testing.T) {
	dep := `<dependency><groupId>g</groupId><artifactId>a</artifactId><version>1</version></dependency>`
	pom := func(s string) string { return `<project><dependencies>` + s + `</dependencies></project>` }
	a, x := saved(t, "maven", "pom.xml", pom(dep+dep))
	b, y := saved(t, "maven", "pom.xml", pom(dep))
	d := Compare(a, b, x, y, Limits{})
	if signal(d, "declaration_order_changed") || !signal(d, "declaration_order_unknown") || d.Coverage != "partial" {
		t.Fatalf("duplicate removal asserted reorder: %+v", d)
	}
}
func TestConflictingDeclarationsRequireIdenticalSupportingInputs(t *testing.T) {
	u, x := saved(t, "npm", "package.json", `{"name":"app","dependencies":{"a":"1"}}`)
	_, y := saved(t, "npm", "package.json", `{"name":"app","dependencies":{"a":"1"}}`)
	q := y.projects["package.json"]
	q.records[0].Version = "9"
	y.projects["package.json"] = q
	d := Compare(u, u, x, y, Limits{})
	if !signal(d, "conflicting_declaration_evidence") || d.Coverage != "partial" || len(d.Changed) != 1 {
		t.Fatalf("contradictory declaration evidence unqualified: %+v", d)
	}
	a := *u
	b := *u
	a.Inputs = append(slices.Clone(u.Inputs), mapdoc.ResolutionInput{Path: "catalog.toml", Status: "complete", SHA256: strings.Repeat("a", 64), Roles: []string{"catalog"}})
	b.Inputs = append(slices.Clone(u.Inputs), mapdoc.ResolutionInput{Path: "catalog.toml", Status: "complete", SHA256: strings.Repeat("b", 64), Roles: []string{"catalog"}})
	d = Compare(&a, &b, x, y, Limits{})
	if signal(d, "conflicting_declaration_evidence") || len(d.Changed) != 1 {
		t.Fatalf("changed supporting input manufactured contradiction: %+v", d)
	}
}

func TestMissingOrPartialDeclarationsCannotProveRemoval(t *testing.T) {
	a, x := saved(t, "npm", "package.json", `{"name":"app","dependencies":{"keep":"1","gone":"1"}}`)
	b, y := saved(t, "npm", "package.json", `{"name":"app","dependencies":{"keep":"2"}}`)
	for _, mode := range []string{"missing", "manifest_partial", "report_partial"} {
		t.Run(mode, func(t *testing.T) {
			limited := *y
			limited.projects = map[string]project{}
			for p, q := range y.projects {
				limited.projects[p] = q
			}
			switch mode {
			case "missing":
				delete(limited.projects, "package.json")
			case "manifest_partial":
				q := limited.projects["package.json"]
				q.partial = true
				q.absencePartial = true
				limited.projects["package.json"] = q
			case "report_partial":
				limited.partial = true
				limited.absenceGaps = true
			}
			d := Compare(a, b, x, &limited, Limits{})
			if len(d.Removed) != 0 || len(d.Added) != 0 || d.Coverage != "partial" || !slices.Contains(d.Reasons, "declaration_absence_unverified") {
				t.Fatalf("false absence with %s: %+v", mode, d)
			}
			if mode != "missing" && len(d.Changed) != 1 {
				t.Fatalf("known paired change lost: %+v", d)
			}
			reverse := Compare(b, a, &limited, x, Limits{})
			if len(reverse.Added) != 0 || len(reverse.Removed) != 0 {
				t.Fatalf("reverse false addition: %+v", reverse)
			}
		})
	}
}

func TestStructuralRolesAndManifestPaths(t *testing.T) {
	for _, name := range []string{"Clock.csproj", "Toolchain.csproj", "My#Lib/Project.csproj"} {
		project := "<Project><ItemGroup><PackageReference Include=\"Example\" Version=\"1\"/></ItemGroup></Project>"
		a, x := saved(t, "nuget", name, project)
		b, y := saved(t, "nuget", name, strings.Replace(project, "1", "2", 1))
		d := Compare(a, b, x, y, Limits{})
		if len(d.Changed) != 1 || d.Changed[0].BaseValue.Manifest != name || len(d.StructuralChanges) != 0 {
			t.Fatalf("%s: %+v", name, d)
		}
	}
	for _, p := range []string{"packages.App.lock.json", "Package.resolved", "go.work.sum", "pnpm-lock.yaml"} {
		if structuralRole(p, nil) != "lockfile_changed" {
			t.Fatal(p)
		}
	}
	if structuralRole("gradle/wrapper/gradle-wrapper.properties", []string{"wrapper-properties"}) != "build_or_toolchain_config_changed" {
		t.Fatal("wrapper")
	}
}

func TestDeltaExactByteBoundary(t *testing.T) {
	b, y := saved(t, "npm", "package.json", "{\"name\":\"app\",\"dependencies\":{\"a\":\"1\",\"b\":\"2\",\"c\":\"3\",\"d\":\"4\",\"e\":\"5\"}}")
	want := Compare(nil, b, nil, y, Limits{}, "selection_limits_changed")
	want.limit(want.rows() - 1)
	data, _ := json.Marshal(want)
	got := Compare(nil, b, nil, y, Limits{OutputBytes: len(data)}, "selection_limits_changed")
	encoded, _ := json.Marshal(got)
	if string(encoded) != string(data) || len(got.Added) == 0 {
		t.Fatalf("wanted %s, got %s", data, encoded)
	}
}

func TestMavenVersionUncertainty(t *testing.T) {
	for _, version := range []string{"<version/>", "<version>LATEST</version>", "<version>RELEASE</version>"} {
		a, x := saved(t, "maven", "pom.xml", "<project><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId>"+version+"</dependency></dependencies></project>")
		d := Compare(a, a, x, x, Limits{})
		if d.Coverage != "partial" || !signal(d, "unmodeled_or_conditional_declaration") {
			t.Fatalf("%s: %+v", version, d)
		}
	}
}

func TestUnrelatedAmbiguityDoesNotChangeVariantPairing(t *testing.T) {
	for _, other := range []string{"a", "z"} {
		makePOM := func(variant, version string) string {
			dep := func(name, typ string) string {
				return "<dependency><groupId>g</groupId><artifactId>" + name + "</artifactId><type>" + typ + "</type><version>" + version + "</version></dependency>"
			}
			return "<project><dependencies>" + dep("m", variant) + dep(other, "jar") + dep(other, "zip") + "</dependencies></project>"
		}
		a, x := saved(t, "maven", "pom.xml", makePOM("jar", "1"))
		b, y := saved(t, "maven", "pom.xml", makePOM("war", "2"))
		d := Compare(a, b, x, y, Limits{})
		if len(d.Changed) != 1 || d.Changed[0].BaseValue.Coordinate != "g:m" || !signal(d, "ambiguous_declaration_match") {
			t.Fatalf("%s: %+v", other, d)
		}
	}
}

func TestCargoASCIIIdentity(t *testing.T) {
	cargo := func(name, version string) string {
		return "[package]\nname='app'\nversion='1'\n[dependencies]\n" + name + "='" + version + "'\n"
	}
	a, x := saved(t, "cargo", "Cargo.toml", cargo("My_Crate", "1"))
	b, y := saved(t, "cargo", "Cargo.toml", cargo("my-crate", "2"))
	d := Compare(a, b, x, y, Limits{})
	if len(d.Changed) != 1 || d.Changed[0].HeadValue.Key != "my-crate" || len(d.Added) != 0 || len(d.Removed) != 0 {
		t.Fatalf("cargo: %+v", d)
	}
	dcl, _, ok := parse("Cargo.toml", declarations.Requirement{Kind: "cargo-dependency", Value: "Ä_Crate 1"})
	if !ok || dcl.Key != "Ä-crate" {
		t.Fatalf("non-ASCII folding: %+v %v", dcl, ok)
	}
}

func TestPythonExtrasAreNotVersions(t *testing.T) {
	for _, pair := range [][2]string{{"requests[security]==1\n", "requests[security]==2\n"}, {"requests==1\n", "requests[security]==2\n"}, {"requests[security]==1\n", "requests==2\n"}} {
		a, x := saved(t, "python", "requirements.txt", pair[0])
		b, y := saved(t, "python", "requirements.txt", pair[1])
		d := Compare(a, b, x, y, Limits{})
		if len(d.Added) != 0 || len(d.Removed) != 0 || len(d.Changed) != 0 || d.Coverage != "partial" {
			t.Fatalf("extras: %+v", d)
		}
	}
	a, x := saved(t, "python", "requirements.txt", "requests==1\n")
	b, y := saved(t, "python", "requirements.txt", "requests==2\n")
	d := Compare(a, b, x, y, Limits{})
	if len(d.Changed) != 1 || d.Changed[0].HeadValue.Version != "==2" {
		t.Fatalf("plain requirement: %+v", d)
	}
}

func TestVersionWhitespaceIsNotAChange(t *testing.T) {
	for _, tc := range []struct{ ecosystem, manifest, spaced, compact string }{
		{"python", "requirements.txt", "Flask == 3.0.0\n", "Flask==3.0.0\n"},
		{"cargo", "Cargo.toml", "[package]\nname='app'\nversion='1.0.0'\n[dependencies]\nfoo='= 1.2.3'\n", "[package]\nname='app'\nversion='1.0.0'\n[dependencies]\nfoo='=1.2.3'\n"},
	} {
		t.Run(tc.ecosystem, func(t *testing.T) {
			a, x := saved(t, tc.ecosystem, tc.manifest, tc.spaced)
			b, y := saved(t, tc.ecosystem, tc.manifest, tc.compact)
			d := Compare(a, b, x, y, Limits{})
			if len(x.projects[tc.manifest].records) != 1 || len(y.projects[tc.manifest].records) != 1 || len(d.Added)+len(d.Removed)+len(d.Changed) != 0 {
				t.Fatalf("equivalent pins: %+v", d)
			}
		})
	}
}

func TestProfileOnlyDependencyCarriesCondition(t *testing.T) {
	a, x := saved(t, "maven", "pom.xml", "<project/>")
	b, y := saved(t, "maven", "pom.xml", `<project><profiles><profile><id>special</id><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version>1</version></dependency></dependencies></profile></profiles></project>`)
	d := Compare(a, b, x, y, Limits{})
	if len(d.Added) != 1 || d.Added[0].Condition != "condition-present; expression-withheld" || d.Coverage != "partial" {
		t.Fatalf("lost profile marker: %+v", d)
	}
	if limited := Compare(a, b, x, y, Limits{ValueBytes: 16}); len(limited.Added) != 0 || !signal(limited, "delta_limit_reached") {
		t.Fatalf("unbounded marker: %+v", limited)
	}
}

func TestWholeUnitAbsenceNeedsOnlyObservedSideEvidence(t *testing.T) {
	u, x := saved(t, "maven", "pom.xml", `<project><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version>1</version></dependency></dependencies></project>`)
	removed := Compare(u, nil, x, nil, Limits{})
	added := Compare(nil, u, nil, x, Limits{})
	if removed.Coverage != "complete" || added.Coverage != "complete" || len(removed.Removed) != 1 || len(added.Added) != 1 {
		t.Fatalf("whole unit: %+v / %+v", removed, added)
	}
	f := x.files["pom.xml"]
	f.RemainderSHA256 = ""
	x.files["pom.xml"] = f
	if partial := Compare(u, nil, x, nil, Limits{}); partial.Coverage != "partial" || !slices.Contains(partial.Reasons, "missing_structural_evidence") {
		t.Fatalf("missing observed evidence: %+v", partial)
	}
}
