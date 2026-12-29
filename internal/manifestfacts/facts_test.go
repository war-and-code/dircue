package manifestfacts

import (
	"encoding/json"
	"strings"
	"testing"
)

func maven(data []byte) (string, string) {
	f := mavenDetails(data)
	return f.RemainderSHA256, f.OrderSHA256
}

func nugetDetails(data []byte) File {
	f := File{Path: "app.csproj", SHA256: digest(data)}
	f.observeNuGet(data)
	return f
}

func nuget(data []byte) (string, string) {
	f := nugetDetails(data)
	return f.RemainderSHA256, f.OrderSHA256
}

func catalog(data []byte) (string, string) {
	var f File
	f.observeCatalog(data)
	return f.RemainderSHA256, f.OrderSHA256
}

func TestMavenSeparation(t *testing.T) {
	mk := func(deps string) (string, string) {
		return maven([]byte("<project><modelVersion>4</modelVersion><dependencies>" + deps + "</dependencies></project>"))
	}
	a := `<dependency><groupId>g</groupId><artifactId>a</artifactId><version>1</version></dependency>`
	b := `<dependency><groupId>g</groupId><artifactId>b</artifactId><version>1</version></dependency>`
	r1, o1 := mk(a + b)
	r2, o2 := mk(b + a)
	if r1 == "" || r1 != r2 || o1 == o2 {
		t.Fatal("reorder evidence missing")
	}
	r3, _ := mk(b)
	if r1 != r3 {
		t.Fatal("direct removal changed remainder")
	}
	r4, o4 := mk(strings.Replace(a, "<version>1", "<version>2", 1) + b)
	if r1 != r4 || o1 != o4 {
		t.Fatal("version changed structural evidence")
	}
	r5, _ := mk(strings.Replace(a, "</dependency>", "<exclusions/></dependency>", 1))
	if r5 == "" {
		t.Fatal("exclusion prevented independent remainder")
	}
}
func TestCollectorBoundAndNoSourceLeak(t *testing.T) {
	c := New()
	c.Observe("pom.xml", "complete", []byte(`<project><secret>token-value</secret></project>`))
	c.Observe("unknown", "complete", []byte("token-value"))
	b, _ := json.Marshal(c.Result())
	if strings.Contains(string(b), "token-value") {
		t.Fatal("source leaked")
	}
	for i := MaxFiles + 2; i >= 0; i-- {
		c.Observe(strings.Repeat("z", 1)+string(rune(i+100)), "complete", nil)
	}
	if !c.Result().Truncated || len(c.Result().Files) != 0 {
		t.Fatal("missing bound")
	}
}

func TestNPMSeparation(t *testing.T) {
	a, o := npm([]byte(`{"name":"app","dependencies":{"a":"1"},"scripts":{"x":"echo ok"}}`))
	b, p := npm([]byte(`{"name":"app","dependencies":{"b":"2"},"scripts":{"x":"echo ok"}}`))
	if a == "" || a != b || o != p {
		t.Fatal("dependency changes affected structural evidence")
	}
	c, _ := npm([]byte(`{"name":"app","dependencies":{"a":"1"},"scripts":{"x":"different"}}`))
	if a == c {
		t.Fatal("missed script change")
	}
	d, _ := npm([]byte(`{"dependencies":{},"dependencies":{}}`))
	if d != "" {
		t.Fatal("duplicate keys accepted")
	}
}

func hashes(parse func([]byte) (string, string, []string)) func([]byte) (string, string) {
	return func(data []byte) (string, string) {
		remainder, order, _ := parse(data)
		return remainder, order
	}
}

func TestLiteralSeparations(t *testing.T) {
	tests := []struct {
		name                                  string
		parse                                 func([]byte) (string, string)
		base, change, structural, unsupported string
	}{
		{"nuget", nuget, `<Project><ItemGroup><PackageReference Include="A" Version="1" /></ItemGroup><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup></Project>`, `<Project><ItemGroup><PackageReference Include="B" Version="2" /></ItemGroup><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup></Project>`, `<Project><ItemGroup><PackageReference Include="A" Version="2" /></ItemGroup><PropertyGroup><TargetFramework>net9.0</TargetFramework></PropertyGroup></Project>`, `<Project><ItemGroup Condition="x"><PackageReference Include="A" Version="1" /></ItemGroup></Project>`},
		{"go", gomod, "module example.com/app\n\ngo 1.22\n\nrequire example.com/a v1.0.0\n", "module example.com/app\n\ngo 1.22\n\nrequire example.com/b v1.0.0\n", "module example.com/app\n\ngo 1.23\n\nrequire example.com/a v1.0.0\n", "module example.com/app\nrequire (\n"},
		{"cargo", cargo, "[package]\nname='app'\nversion='1'\n[dependencies]\na='1'\n", "[package]\nname='app'\nversion='1'\n[dependencies]\nb='2'\n", "[package]\nname='app'\nversion='2'\n[dependencies]\na='1'\n", "[dependencies]\na={version='1',features=['x']}\n"},
		{"requirements", hashes(requirements), "# stable\na==1\n", "# stable\nb==2\n", "# changed\na==1\n", "-r other.txt\n"},
		{"gradle", hashes(gradle), "plugins { id('x') }\ndependencies {\n implementation('g:a:1')\n}\n", "plugins { id('x') }\ndependencies {\n implementation('g:b:2')\n}\n", "plugins { id('y') }\ndependencies {\n implementation('g:a:1')\n}\n", "dependencies {\n implementation(libs.foo)\n}\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, o := tc.parse([]byte(tc.base))
			r2, o2 := tc.parse([]byte(tc.change))
			if r == "" || r != r2 || o == "" || o2 == "" {
				t.Fatalf("direct changes: %q %q", r, r2)
			}
			r3, _ := tc.parse([]byte(tc.structural))
			if r3 == "" || r3 == r {
				t.Fatal("structural edit not detected")
			}
			r4, _ := tc.parse([]byte(tc.unsupported))
			if r4 != "" {
				t.Fatal("unsupported syntax accepted")
			}
		})
	}
}

func TestMavenTrailingWhitespaceAndLimits(t *testing.T) {
	r, _ := maven([]byte("<project/>\n"))
	if r == "" {
		t.Fatal("trailing newline rejected")
	}
	r, _ = maven([]byte(strings.Repeat("<x>", 130) + strings.Repeat("</x>", 130)))
	if r != "" {
		t.Fatal("excessive depth accepted")
	}
}

func TestCatalogLiteralAndMavenProperties(t *testing.T) {
	a, _ := catalog([]byte("[versions]\nv='1'\n[libraries]\na='g:a:1'\n"))
	b, _ := catalog([]byte("[versions]\nv='1'\n[libraries]\na='g:a:2'\n"))
	if a == "" || a != b {
		t.Fatal("catalog literals not separated")
	}
	c, _ := catalog([]byte("[libraries]\na={module='g:a',version.ref='v'}\n"))
	if c != "" {
		t.Fatal("indirect catalog accepted")
	}
	m := mavenDetails([]byte(`<project><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version>${v}</version></dependency></dependencies></project>`))
	if !m.Unmodeled || m.IndirectionSHA256 == "" {
		t.Fatal("Maven indirection not qualified")
	}
}

func TestLiteralOrderIsIndependentOfVersions(t *testing.T) {
	tests := []struct {
		name                 string
		parse                func([]byte) (string, string)
		first, bump, reorder string
	}{
		{"requirements", hashes(requirements), "a==1\nb==1\n", "a==2\nb==1\n", "b==1\na==1\n"},
		{"gradle", hashes(gradle), "dependencies {\n implementation('g:a:1')\n implementation('g:b:1')\n}\n", "dependencies {\n implementation('g:a:2')\n implementation('g:b:1')\n}\n", "dependencies {\n implementation('g:b:1')\n implementation('g:a:1')\n}\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, o := tc.parse([]byte(tc.first))
			rb, ob := tc.parse([]byte(tc.bump))
			rr, or := tc.parse([]byte(tc.reorder))
			if r == "" || r != rb || r != rr || o != ob || o == or {
				t.Fatal("order and version evidence not independent")
			}
		})
	}
}

func TestIndependentXMLSignals(t *testing.T) {
	dep := func(version, extra string) string {
		return `<dependency><groupId>g</groupId><artifactId>a</artifactId><version>` + version + `</version>` + extra + `</dependency>`
	}
	pom := func(properties, deps, more string) File {
		return mavenDetails([]byte(`<project>` + properties + `<dependencies>` + deps + `</dependencies>` + more + `</project>`))
	}
	a := pom(`<properties><v>1</v></properties>`, dep("1", ""), "")
	bump := pom(`<properties><v>1</v></properties>`, dep("2", ""), "")
	exclusion := pom(`<properties><v>1</v></properties>`, dep("2", `<exclusions><exclusion><groupId>x</groupId><artifactId>y</artifactId></exclusion></exclusions>`), "")
	prop := pom(`<properties><v>2</v></properties>`, dep("2", ""), "")
	indirect := pom(`<properties><v>1</v></properties>`, dep("${v}", ""), "")
	profile := pom(`<properties><v>1</v></properties>`, dep("1", ""), `<profiles><profile><id>test</id></profile></profiles>`)
	bom := pom(`<properties><v>1</v></properties>`, dep("1", ""), `<dependencyManagement><dependencies><dependency><groupId>b</groupId><artifactId>bom</artifactId><version>1</version><scope>import</scope><type>pom</type></dependency></dependencies></dependencyManagement>`)
	if a.RemainderSHA256 == "" || a.RemainderSHA256 != bump.RemainderSHA256 || bump.RemainderSHA256 != exclusion.RemainderSHA256 {
		t.Fatal("direct and exclusion evidence not independent")
	}
	if a.ExclusionsSHA256 != bump.ExclusionsSHA256 || bump.ExclusionsSHA256 == exclusion.ExclusionsSHA256 {
		t.Fatal("exclusion signal")
	}
	if a.IndirectionSHA256 == prop.IndirectionSHA256 || a.IndirectionSHA256 == indirect.IndirectionSHA256 || !indirect.Unmodeled {
		t.Fatal("property signal")
	}
	if a.ProfilesSHA256 == profile.ProfilesSHA256 || !profile.Unmodeled {
		t.Fatal("profile signal")
	}
	if a.ImportsSHA256 == bom.ImportsSHA256 {
		t.Fatal("BOM signal")
	}
	n1 := nugetDetails([]byte(`<Project><Import Project="x.props" Condition="'$(TFM)' == 'net8'" /></Project>`))
	n2 := nugetDetails([]byte(`<Project><Import Project="x.props" Condition="'$(TFM)' == 'net9'" /></Project>`))
	if n1.ImportsSHA256 == "" || n1.ImportsSHA256 == n2.ImportsSHA256 || !n1.Unmodeled {
		t.Fatal("conditional import signal")
	}
	data, _ := json.Marshal(indirect)
	if strings.Contains(string(data), "${v}") {
		t.Fatal("expression leaked")
	}
}

func TestMavenOrderTokensMixedEdit(t *testing.T) {
	dep := func(name string) string {
		return `<dependency><groupId>g</groupId><artifactId>` + name + `</artifactId><version>1</version></dependency>`
	}
	makeFact := func(deps string) File {
		return mavenDetails([]byte(`<project><dependencies>` + deps + `</dependencies></project>`))
	}
	a := makeFact(dep("a") + dep("b") + dep("c"))
	b := makeFact(dep("b") + dep("a"))
	if len(a.Order) != 3 || len(b.Order) != 2 || a.Order[0] != b.Order[1] || a.Order[1] != b.Order[0] {
		t.Fatal("common declaration order cannot be compared")
	}
}

func TestXMLTriviaAndMixedContent(t *testing.T) {
	pom := func(comment, version string) File {
		return mavenDetails([]byte(`<project><dependencies><!--` + comment + `--><dependency><groupId>g</groupId><artifactId>a</artifactId><version>` + version + `</version></dependency></dependencies></project>`))
	}
	base, bump, edited := pom("first", "1"), pom("first", "2"), pom("second", "2")
	if base.RemainderSHA256 == "" || base.RemainderSHA256 != bump.RemainderSHA256 || bump.RemainderSHA256 == edited.RemainderSHA256 {
		t.Fatal("comments were lost or direct bump changed trivia")
	}
	mixed := mavenDetails([]byte(`<project><properties><x>a<y/>b</x></properties></project>`))
	if mixed.RemainderSHA256 != "" {
		t.Fatal("mixed text accepted after losing position")
	}
}

func TestNuGetImportGroupConditionSignal(t *testing.T) {
	project := func(condition string) File {
		return nugetDetails([]byte(`<Project><ImportGroup Condition="` + condition + `"><Import Project="s.props"/></ImportGroup></Project>`))
	}
	a, b := project("'$(TargetFramework)' == 'net8'"), project("'$(TargetFramework)' == 'net9'")
	if a.ImportsSHA256 == "" || a.ImportsSHA256 == b.ImportsSHA256 || !a.Unmodeled || !b.Unmodeled {
		t.Fatal("ancestor import condition was lost")
	}
}

func TestMavenOrderDefaultTypeIdentity(t *testing.T) {
	makeFact := func(typ string) File {
		return mavenDetails([]byte(`<project><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId>` + typ + `<version>1</version></dependency></dependencies></project>`))
	}
	a, b := makeFact(""), makeFact("<type>jar</type>")
	if len(a.Order) != 1 || len(b.Order) != 1 || a.Order[0] != b.Order[0] {
		t.Fatal("default jar changed the Maven identity token")
	}
}

func TestConflictingRepeatedReadDiscardsAffectedAggregate(t *testing.T) {
	pom := []byte(`<project><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version>1</version></dependency></dependencies></project>`)
	c := New()
	c.Observe("a/pom.xml", "complete", pom)
	c.Observe("b/pom.xml", "complete", pom)
	c.Observe("a/pom.xml", "unreadable", nil)
	result := c.Result()
	if len(result.Files) != 2 || result.Files[0].Status != "changed" || len(result.Files[1].Order) != 0 {
		t.Fatal("conflicting read left order budget dependent on arrival", result)
	}
	catalog := []byte("[libraries]\na='g:a:1'\n")
	d := New()
	d.Observe("a/gradle/libs.versions.toml", "complete", catalog)
	d.Observe("b/gradle/libs.versions.toml", "complete", catalog)
	d.Observe("a/gradle/libs.versions.toml", "unreadable", nil)
	files := d.Result().Files
	if len(files) != 2 || files[0].Status != "changed" || files[1].CatalogStatus != "partial" || len(files[1].CatalogEntries) != 0 {
		t.Fatal("conflicting read left catalog budget dependent on arrival", files)
	}
}

func TestDuplicateEmptyVersionIsUnmodeled(t *testing.T) {
	m := mavenDetails([]byte(`<project><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version/><version>1</version></dependency></dependencies></project>`))
	if m.RemainderSHA256 != "" {
		t.Fatal("duplicate Maven version fields accepted")
	}
	n := nugetDetails([]byte(`<Project><ItemGroup><PackageReference Include="A"><Version/><Version>1</Version></PackageReference></ItemGroup></Project>`))
	if n.RemainderSHA256 != "" {
		t.Fatal("duplicate NuGet version fields accepted")
	}
}
