package resolution

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/gradlelexer"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func Gradle(files []AdapterFile) ([]mapdoc.ResolutionUnit, []mapdoc.ResolutionUnassigned) {
	u, a, _ := buildGradle(files, AdapterLimits{Work: DefaultWork})
	return u, a
}

func gradleFile(p, s string) AdapterFile {
	h := sha256.Sum256([]byte(s))
	return AdapterFile{Path: p, Status: "complete", SHA256: hex.EncodeToString(h[:]), Data: []byte(s)}
}
func TestGradleSettingsCatalogAndFingerprintIsolation(t *testing.T) {
	files := []AdapterFile{
		gradleFile("settings.gradle.kts", "include(\":api\", \":web\")\n"),
		gradleFile("api/build.gradle.kts", "dependencies {\n testImplementation(\"org.example:helper:3\")\n api(libs.example.core)\n constraints {\n customRuntime(platform(\"org.example:platform:2\"))\n }\n}\n"),
		gradleFile("web/build.gradle", "dependencies {\n implementation 'org.example:web:1'\n}\n"),
		gradleFile("gradle/libs.versions.toml", "[libraries]\nexample-core = \"org.example:core:1\"\n"),
		gradleFile("other/settings.gradle", ""), gradleFile("other/build.gradle", ""),
	}
	units, unassigned := Gradle(files)
	if len(units) != 2 || len(unassigned) != 0 {
		t.Fatalf("units=%+v unassigned=%+v", units, unassigned)
	}
	a, b := units[1], units[0]
	if a.Root != "." || len(a.Members) != 3 || len(a.GradleDependencies) != 4 || a.Fingerprint.Status != "complete" {
		t.Fatalf("root unit: %+v", a)
	}
	seen := map[string]bool{}
	for _, d := range a.GradleDependencies {
		seen[d.Configuration+":"+d.Kind+":"+d.Value] = true
	}
	for _, want := range []string{"testImplementation:dependency:org.example:helper:3", "api:dependency:libs.example.core", "customRuntime:constraint_platform:org.example:platform:2", "implementation:dependency:org.example:web:1"} {
		if !seen[want] {
			t.Fatalf("missing %s: %+v", want, a.GradleDependencies)
		}
	}
	files[3] = gradleFile("gradle/libs.versions.toml", "[libraries]\nexample-core = \"org.example:core:2\"\n")
	changed, _ := Gradle(files)
	if a.Fingerprint.Digest == changed[1].Fingerprint.Digest || b.Fingerprint.Digest != changed[0].Fingerprint.Digest {
		t.Fatal("catalog edit did not affect only its build")
	}
	reversed := append([]AdapterFile(nil), files...)
	for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
		reversed[i], reversed[j] = reversed[j], reversed[i]
	}
	other, _ := Gradle(reversed)
	if !reflect.DeepEqual(changed, other) {
		t.Fatal("order changed output")
	}
}
func TestGradleUnknownAndAmbiguousEvidence(t *testing.T) {
	files := []AdapterFile{gradleFile("settings.gradle", "include ':api'\n"), gradleFile("settings.gradle.kts", "include(\":api\")\n"), gradleFile("api/build.gradle", "dependencies {\n implementation(libs.unknown.alias)\n}\n")}
	units, unassigned := Gradle(files)
	if len(units) != 2 || len(unassigned) != 1 || unassigned[0].Path != "api/build.gradle" {
		t.Fatalf("units=%+v unassigned=%+v", units, unassigned)
	}
	for _, u := range units {
		if u.Fingerprint.Status != "partial" {
			t.Fatalf("ambiguous fingerprint: %+v", u)
		}
	}
	units, _ = Gradle([]AdapterFile{gradleFile("build.gradle", "dependencies {\n special(libs.missing)\n runtimeOnly(compute())\n}\n")})
	if len(units) != 1 || len(units[0].GradleDependencies) != 2 || units[0].Fingerprint.Status != "partial" {
		t.Fatalf("unresolved: %+v", units)
	}
}
func TestGradleProjectDirOverrideAndSettingsOnly(t *testing.T) {
	files := []AdapterFile{gradleFile("settings.gradle.kts", "include(\":api\")\nproject(\":api\").projectDir = file(\"custom\")\n"), gradleFile("custom/build.gradle.kts", "")}
	units, _ := Gradle(files)
	if len(units) != 1 || len(units[0].Members) != 2 || units[0].Members[0] != "custom/build.gradle.kts" {
		t.Fatalf("override: %+v", units)
	}
	units, _ = Gradle([]AdapterFile{gradleFile("settings.gradle", "")})
	if len(units) != 1 || len(units[0].Members) != 1 || units[0].Members[0] != "settings.gradle" {
		t.Fatalf("settings-only: %+v", units)
	}
}

func TestGradleCommentsAndUninspectedInputs(t *testing.T) {
	source := `// dependencies { implementation("evil:fake:1") }
val example = "dependencies { implementation('evil:fake:2') }"
dependencies {
 implementation("example:real:1")
}`
	units, _ := Gradle([]AdapterFile{gradleFile("build.gradle.kts", source)})
	if len(units) != 1 || len(units[0].GradleDependencies) != 1 || units[0].GradleDependencies[0].Value != "example:real:1" {
		t.Fatalf("comments or strings recognized: %+v", units)
	}
	settings := gradleFile("settings.gradle", "include ':api'\n")
	settings.Status = "oversize"
	settings.Data = nil
	settings.SHA256 = ""
	units, unassigned := Gradle([]AdapterFile{settings, gradleFile("build.gradle", ""), gradleFile("api/build.gradle", "")})
	if len(units) != 1 || units[0].Fingerprint.Status != "partial" || len(unassigned) != 1 || unassigned[0].Path != "api/build.gradle" {
		t.Fatalf("uninspected settings: %+v %+v", units, unassigned)
	}
	if !slices.Contains(units[0].ReasonCodes, "gradle_build_logic_unresolved") {
		t.Fatalf("unread settings can still affect root versions: %v", units[0].ReasonCodes)
	}
}

func TestGradleMalformedAndChecksumMismatch(t *testing.T) {
	units, _ := Gradle([]AdapterFile{gradleFile("build.gradle", `dependencies { implementation("unclosed)`)})
	if len(units) != 1 || units[0].Fingerprint.Status != "partial" {
		t.Fatalf("malformed build: %+v", units)
	}
	f := gradleFile("settings.gradle", "")
	f.SHA256 = "bad"
	units, _ = Gradle([]AdapterFile{f})
	if len(units) != 1 || units[0].Fingerprint.Status != "partial" || units[0].Inputs[0].Status != "invalid_digest" {
		t.Fatalf("invalid checksum: %+v", units)
	}
}

func TestGradleUnbalancedInput(t *testing.T) {
	for _, text := range []string{"dependencies {", "}", "plugins { id 'fixture' }\ndependencies { implementation(unknown) }"} {
		units, _ := Gradle([]AdapterFile{gradleFile("build.gradle", text)})
		if len(units) != 1 || units[0].Fingerprint.Status != "partial" || len(units[0].Conditions) == 0 {
			t.Fatalf("unqualified logic %q: %+v", text, units)
		}
	}
}

func TestGradleMemberLegacyLocksAndConditionalBlocks(t *testing.T) {
	files := []AdapterFile{
		gradleFile("settings.gradle", "include ':api'\n"),
		gradleFile("api/build.gradle", "if (flag) { dependencies { implementation('bad:conditional:1') } }\ndependencies { custom 'ok:direct:1' }\n"),
		gradleFile("api/gradle/dependency-locks/custom.lockfile", "one\n"),
		gradleFile("independent/build.gradle", ""),
		gradleFile("api/gradle/dependency-locks/gradle.lockfile", "legacy"),
	}
	units, _ := Gradle(files)
	var root, other = units[1], units[0]
	if !hasAdapterInput(root, "api/gradle/dependency-locks/gradle.lockfile") {
		t.Error("legacy lock named gradle.lockfile omitted")
	}
	if root.Root != "." || len(root.GradleDependencies) != 1 || root.GradleDependencies[0].Value != "ok:direct:1" {
		t.Fatalf("conditional declarations: %+v", root)
	}
	if root.Fingerprint.Status != "partial" {
		t.Fatalf("conditional block unqualified: %+v", root)
	}
	// With no computed logic, a legacy member lock contributes to the fingerprint.
	files[1] = gradleFile("api/build.gradle", "dependencies { custom 'ok:direct:1' }\n")
	before, _ := Gradle(files)
	files[2] = gradleFile("api/gradle/dependency-locks/custom.lockfile", "two\n")
	after, _ := Gradle(files)
	if before[1].Fingerprint.Status != "complete" || before[1].Fingerprint.Digest == after[1].Fingerprint.Digest || before[0].Fingerprint.Digest != after[0].Fingerprint.Digest || other.Root != "independent" {
		t.Fatalf("member lock impact: before=%+v after=%+v", before, after)
	}
}

func TestGradleExpressionsAreUnresolved(t *testing.T) {
	for _, text := range []string{
		`dependencies { implementation("g:a:1" ?: fallback) }`,
		`dependencies { implementation("g:a:1" + version) }`,
		`dependencies { implementation("g:a:1", extra) }`,
	} {
		deps, reasons := testGradleDependencies("build.gradle", []byte(text), nil)
		if len(deps) != 1 || deps[0].State != "unresolved" || len(reasons) == 0 {
			t.Fatalf("expression %q: %+v %v", text, deps, reasons)
		}
	}
}

func TestGradleDuplicateConflictingInputStaysChanged(t *testing.T) {
	a := gradleFile("build.gradle", "one")
	b := gradleFile("build.gradle", "two")
	units, _ := Gradle([]AdapterFile{a, b, a})
	if len(units) != 1 || units[0].Fingerprint.Status != "partial" || units[0].Inputs[0].Status != "changed" {
		t.Fatalf("duplicate conflict: %+v", units)
	}
}

func FuzzGradleDependencies(f *testing.F) {
	for _, s := range []string{
		`dependencies { implementation("org.example:lib:1") }`,
		`dependencies { constraints { custom(platform("g:a:1")) } }`,
		`if (flag) { dependencies { custom(libs.foo) } }`,
		`// dependencies { fake("x:y:1") }`,
		`dependencies { custom("x:y:1" + version) }`,
		`dependencies { custom(libs.foo.bar) }`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 1<<20 {
			t.Skip()
		}
		a, ar := testGradleDependencies("build.gradle", []byte(s), map[string]bool{"foo.bar": true})
		b, br := testGradleDependencies("build.gradle", []byte(s), map[string]bool{"foo.bar": true})
		if !reflect.DeepEqual(a, b) || !reflect.DeepEqual(ar, br) {
			t.Fatal("nondeterministic parser")
		}
		for _, d := range a {
			if d.Evidence != "build.gradle" || !gradleConfigName.MatchString(d.Configuration) {
				t.Fatalf("invalid evidence: %+v", d)
			}
			if d.State == "declared" && !gradleCoordinate.MatchString(d.Value) && d.Value != "libs.foo.bar" {
				t.Fatalf("unexpected declared value: %+v", d)
			}
		}
	})
}

func TestGradleAmbiguousMemberBuildsRemainUnassigned(t *testing.T) {
	units, unassigned := Gradle([]AdapterFile{gradleFile("settings.gradle", "include ':api'\n"), gradleFile("api/build.gradle", ""), gradleFile("api/build.gradle.kts", "")})
	if len(units) != 1 || units[0].Fingerprint.Status != "partial" || len(unassigned) != 2 {
		t.Fatalf("ambiguous membership: %+v %+v", units, unassigned)
	}
}

func TestGradleTokenLimit(t *testing.T) {
	if _, ok := gradlelexer.Script(make([]byte, (1<<20)+1), false); ok {
		t.Fatal("oversized token input accepted")
	}
}

func TestGradleCatalogAliasCollisionIsUnresolved(t *testing.T) {
	files := []AdapterFile{gradleFile("build.gradle", "dependencies { implementation(libs.foo.bar) }"), gradleFile("gradle/libs.versions.toml", "[libraries]\nfoo-bar = 'g:a:1'\nfoo_bar = 'g:b:1'\n")}
	units, _ := Gradle(files)
	if len(units) != 1 || len(units[0].GradleDependencies) != 1 || units[0].GradleDependencies[0].State != "unresolved" || units[0].Fingerprint.Status != "partial" {
		t.Fatalf("alias collision: %+v", units)
	}
}

func TestGradleWorkAndOutputLimits(t *testing.T) {
	settings := gradleFile("settings.gradle", "include(':a', ':b')\n")
	files := []AdapterFile{settings, gradleFile("a/build.gradle", ""), gradleFile("b/build.gradle", "")}
	units, _, limited := buildGradle(files, AdapterLimits{Work: 1})
	if !limited {
		t.Fatal("work budget not enforced")
	}
	for _, u := range units {
		if u.Fingerprint.Status != "partial" {
			t.Fatalf("complete unit after work limit: %+v", u)
		}
	}
	longPath := strings.Repeat("a/", 3900) + "build.gradle"
	script := "dependencies {\n" + strings.Repeat("implementation('g:a:1')\n", 4000) + "}\n"
	units, omitted, limited := buildGradle([]AdapterFile{gradleFile(longPath, script)}, AdapterLimits{Work: DefaultWork})
	if !limited || len(omitted) != 1 || omitted[0].Path != longPath || omitted[0].Reason != "resolution_limit" {
		t.Fatalf("repeated evidence exceeded output budget: %d units, omitted=%+v", len(units), omitted)
	}
	for _, u := range units {
		if u.Fingerprint.Status != "partial" {
			t.Fatalf("complete unit after output limit: %+v", u)
		}
	}
}

func TestGradleSettingsConditionsHaveEvidence(t *testing.T) {
	units, _ := Gradle([]AdapterFile{gradleFile("settings.gradle", "include(computed)\nincludeBuild('elsewhere')\n")})
	if len(units) != 1 || len(units[0].Conditions) != 1 {
		t.Fatalf("settings conditions: %+v", units)
	}
	c := units[0].Conditions[0]
	if c.Path != "settings.gradle" || c.Code != "gradle_build_logic_unresolved" || c.State != "unevaluated" {
		t.Fatalf("settings condition: %+v", c)
	}
}

func TestGradleAmbiguousRootScripts(t *testing.T) {
	for _, settings := range []bool{false, true} {
		files := []AdapterFile{gradleFile("build.gradle", ""), gradleFile("build.gradle.kts", "")}
		if settings {
			files = append(files, gradleFile("settings.gradle", ""))
		}
		units, unassigned := Gradle(files)
		if len(unassigned) != 2 || (!settings && len(units) != 0) || (settings && (len(units) != 1 || units[0].Fingerprint.Status != "partial")) {
			t.Fatalf("settings=%v units=%+v unassigned=%+v", settings, units, unassigned)
		}
	}
}

func TestGradleCustomCatalogWiringRemainsQualified(t *testing.T) {
	files := []AdapterFile{
		gradleFile("settings.gradle.kts", `dependencyResolutionManagement { versionCatalogs { create("shared") { from(files("../catalog.toml")) } } }`),
		gradleFile("build.gradle.kts", `dependencies { implementation(shared.example) }`),
	}
	units, _ := Gradle(files)
	if len(units) != 1 || units[0].Fingerprint.Status != "partial" || len(units[0].GradleDependencies) != 1 || units[0].GradleDependencies[0].State != "unresolved" {
		t.Fatalf("custom catalog: %+v", units)
	}
	found := false
	for _, c := range units[0].Conditions {
		if c.Path == "settings.gradle.kts" && c.Code == "gradle_build_logic_unresolved" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing settings condition: %+v", units[0].Conditions)
	}
}

func testGradleDependencies(filename string, data []byte, aliases map[string]bool) ([]mapdoc.GradleDependency, []string) {
	budget := gradleOutputBytes
	return gradleDependencies(filename, data, aliases, &budget)
}

func TestGradleInvalidCatalogEntryDoesNotDeclareAlias(t *testing.T) {
	for _, entry := range []string{"foo = 42", "foo = {}", "foo = { module = 1 }", "foo = 'not-a-coordinate'"} {
		files := []AdapterFile{gradleFile("build.gradle", "dependencies { implementation(libs.foo) }"), gradleFile("gradle/libs.versions.toml", "[libraries]\n"+entry+"\n")}
		units, _ := Gradle(files)
		if len(units) != 1 || len(units[0].GradleDependencies) != 1 || units[0].GradleDependencies[0].State != "unresolved" || units[0].Fingerprint.Status != "partial" {
			t.Errorf("invalid catalog entry %q claimed declared: %+v", entry, units)
		}
	}
}

func TestGradleConditionalSingleStatementIsNotDeclared(t *testing.T) {
	for _, source := range []string{
		"if (enabled())\n dependencies { implementation('g:a:1') }",
		"dependencies {\n if (flag)\n implementation('g:a:1')\n}",
		"dependencies {\n if (flag) implementation('g:a:1')\n}",
	} {
		deps, reasons := testGradleDependencies("build.gradle", []byte(source), nil)
		for _, dep := range deps {
			if dep.Value == "g:a:1" && dep.State == "declared" {
				t.Errorf("conditional declaration claimed unconditional: %+v", deps)
			}
		}
		if len(reasons) == 0 {
			t.Errorf("conditional dependency unqualified: %s", source)
		}
	}
}

func TestGradleDependencyHandlerCallsAreQualified(t *testing.T) {
	for _, source := range []string{
		`dependencies.add("implementation", "g:a:1")`,
		`dependencies.add('implementation', computedVersion)`,
	} {
		units, _ := Gradle([]AdapterFile{gradleFile("build.gradle", source)})
		if len(units) != 1 || units[0].Fingerprint.Status != "partial" || !slices.Contains(units[0].ReasonCodes, "gradle_build_logic_unresolved") {
			t.Fatalf("dependency handler call must be qualified: %q: %+v", source, units)
		}
		if len(units[0].Conditions) != 1 || units[0].Conditions[0].Path != "build.gradle" || units[0].Conditions[0].Code != "gradle_build_logic_unresolved" {
			t.Fatalf("missing source-attributed condition: %+v", units[0].Conditions)
		}
	}
}

func TestGradleCatalogVersionReferences(t *testing.T) {
	for _, tc := range []struct {
		catalog  string
		declared bool
	}{
		{"[versions]\ncore='1.1'\n[libraries]\nfoo={module='g:a',version.ref='core'}", true},
		{"[libraries]\nfoo={module='g:a',version.ref='missing'}", false},
		{"[versions]\ncore=42\n[libraries]\nfoo={module='g:a',version.ref='core'}", false},
		{"[libraries]\nfoo={module='g:a',version={strictly='1.0',prefer='1.1'}}", true},
		{"[versions]\ncore={strictly=42}\n[libraries]\nfoo={module='g:a',version.ref='core'}", false},
		{"[libraries]\nfoo={group='g:other', name='a'}", false},
		{"[libraries]\nfoo={module='g:a',version='  '}", false},
	} {
		units, _ := Gradle([]AdapterFile{gradleFile("build.gradle", "dependencies { implementation(libs.foo) }"), gradleFile("gradle/libs.versions.toml", tc.catalog)})
		if len(units) != 1 || len(units[0].GradleDependencies) != 1 || (units[0].GradleDependencies[0].State == "declared") != tc.declared || (units[0].Fingerprint.Status == "complete") != tc.declared {
			t.Errorf("catalog %q: %+v", tc.catalog, units)
		}
	}
}

func TestGradleRepeatedQualificationsStayScopedToEachScript(t *testing.T) {
	units, _ := Gradle([]AdapterFile{
		gradleFile("settings.gradle", "include ':app'"),
		gradleFile("build.gradle", "plugins { id 'java' }\napply plugin: 'idea'"),
		gradleFile("app/build.gradle.kts", `dependencies {
    implementation(libs.unknown)
    testImplementation(libs.missing)
}`),
	})
	if len(units) != 1 {
		t.Fatalf("units: %+v", units)
	}
	u := units[0]
	want := []string{"gradle_build_logic_unresolved", "gradle_catalog_alias_unresolved"}
	if u.Fingerprint.Status != "partial" || !reflect.DeepEqual(u.ReasonCodes, want) {
		t.Fatalf("fingerprint %+v, qualifications %q", u.Fingerprint, u.ReasonCodes)
	}
	got := map[string]string{}
	for _, c := range u.Conditions {
		got[c.Path] = c.Code
	}
	if len(u.Conditions) != 2 || got["build.gradle"] != want[0] || got["app/build.gradle.kts"] != want[1] {
		t.Fatalf("expected one condition per script, got %+v", u.Conditions)
	}
}

func TestGradleUncertainSettings(t *testing.T) {
	for _, body := range []string{
		"if (flag) {\n include(':api')\n}",
		"if (flag)\n include(':api')",
		"plugins { id('example') }",
	} {
		units, _ := Gradle([]AdapterFile{gradleFile("settings.gradle", body), gradleFile("api/build.gradle", "")})
		for _, u := range units {
			if u.Fingerprint.Status == "complete" {
				t.Errorf("complete unit for conditional or computed membership %q: %s", body, u.ID)
			}
		}
	}
	units, _ := Gradle([]AdapterFile{gradleFile("settings.gradle", ""), gradleFile("settings.gradle.kts", "")})
	if len(units) != 2 || units[0].Fingerprint.Status != "partial" || units[1].Fingerprint.Status != "partial" {
		t.Errorf("competing settings roots: %+v", units)
	}
}

func TestGradlePropertiesRespectIndependentBuilds(t *testing.T) {
	files := []AdapterFile{
		gradleFile("settings.gradle", ""),
		gradleFile("gradle/settings.gradle.kts", ""),
		gradleFile("gradle/gradle.properties", "version=1"),
		gradleFile("gradle/gradle.lockfile", ""),
	}
	units, _ := Gradle(files)
	if len(units) != 2 {
		t.Fatal(units)
	}
	for _, u := range units {
		for _, name := range []string{"gradle/gradle.properties", "gradle/gradle.lockfile"} {
			if hasAdapterInput(u, name) != (u.Root == "gradle") {
				t.Errorf("%s incorrectly scoped in %s", name, u.ID)
			}
		}
	}
}

func TestManyIndependentGradleBuilds(t *testing.T) {
	files := make([]AdapterFile, 512)
	for i := range files {
		files[i] = gradleFile(fmt.Sprintf("lib%d/build.gradle", i), "")
	}
	units, unassigned, limited := buildGradle(files, AdapterLimits{Work: DefaultWork})
	if limited || len(units) != len(files) || len(unassigned) != 0 {
		t.Fatalf("unrelated builds exhausted work: %d units, %d unassigned", len(units), len(unassigned))
	}
}

func TestGradleMultilineCatalogCall(t *testing.T) {
	source := "dependencies {\n implementation(\n libs.core\n )\n}"
	deps, reasons := testGradleDependencies("build.gradle.kts", []byte(source), map[string]bool{"core": true})
	if len(reasons) != 0 || len(deps) != 1 || deps[0].Configuration != "implementation" || deps[0].Value != "libs.core" || deps[0].State != "declared" {
		t.Fatalf("multiline alias parsed as a second declaration: %+v %v", deps, reasons)
	}
}

func TestGradleReviewRegressions(t *testing.T) {
	t.Run("multiline include", func(t *testing.T) {
		files := []AdapterFile{gradleFile("settings.gradle.kts", "include(\n \":app\",\n \":lib\",\n)\n"), gradleFile("app/build.gradle.kts", ""), gradleFile("lib/build.gradle.kts", "")}
		units, unassigned := Gradle(files)
		if len(units) != 1 || len(unassigned) != 0 || len(units[0].Members) != 3 || units[0].Fingerprint.Status != "complete" {
			t.Fatalf("units=%+v unassigned=%+v", units, unassigned)
		}
	})
	t.Run("division and comments", func(t *testing.T) {
		for _, tc := range []struct{ name, source string }{
			{"build.gradle.kts", "val cpus = Runtime.getRuntime().availableProcessors() / 2\ndependencies { implementation(\"g:a:1\") }"},
			{"build.gradle", "/* comment /* nested marker */\ndependencies { implementation 'g:a:1' }"},
		} {
			units, _ := Gradle([]AdapterFile{gradleFile(tc.name, tc.source)})
			if len(units) != 1 || units[0].Fingerprint.Status != "complete" || len(units[0].GradleDependencies) != 1 {
				t.Errorf("%s: %+v", tc.name, units)
			}
		}
	})
	t.Run("unmodeled build logic", func(t *testing.T) {
		for _, tc := range []struct{ name, source, reason string }{
			{"build.gradle.kts", `dependencies { "implementation-${variant}"("g:a:1") }`, "gradle_dependency_unresolved"},
			{"settings.gradle.kts", `buildscript { dependencies { classpath("g:a:1") } }`, "settings_build_logic_unresolved"},
			{"settings.gradle.kts", `dependencyResolutionManagement { repositories { mavenCentral() } }`, "settings_build_logic_unresolved"},
		} {
			units, _ := Gradle([]AdapterFile{gradleFile(tc.name, tc.source)})
			if len(units) != 1 || units[0].Fingerprint.Status != "partial" || !slices.Contains(units[0].ReasonCodes, tc.reason) {
				t.Errorf("%s: %+v", tc.source, units)
			}
		}
	})
	t.Run("buildSrc", func(t *testing.T) {
		for _, evidence := range []AdapterFile{{Path: "buildSrc", Status: "directory"}, {Path: "buildSrc/src/main/kotlin/Deps.kt", Status: "complete"}} {
			for _, root := range []string{"settings.gradle.kts", "build.gradle.kts"} {
				units, _ := Gradle([]AdapterFile{gradleFile(root, ""), evidence})
				if len(units) != 1 || units[0].Fingerprint.Status != "partial" || !slices.Contains(units[0].ReasonCodes, "gradle_buildsrc_uninspected") {
					t.Errorf("%s %+v: %+v", root, evidence, units)
				}
			}
		}
	})
	t.Run("rich versions", func(t *testing.T) {
		catalog := "[versions]\ncore = { strictly = '2.0.9', reject = ['2.0.8'] }\n[libraries]\nfoo = { module = 'g:a', version.ref = 'core' }\n"
		units, _ := Gradle([]AdapterFile{gradleFile("build.gradle.kts", `dependencies { implementation(libs.foo) }`), gradleFile("gradle/libs.versions.toml", catalog)})
		if len(units) != 1 || units[0].Fingerprint.Status != "complete" || len(units[0].GradleDependencies) != 1 || units[0].GradleDependencies[0].State != "declared" {
			t.Fatalf("%+v", units)
		}
	})
}

func TestKotlinStringConfigurations(t *testing.T) {
	for _, tc := range []struct {
		source      string
		aliases     map[string]bool
		kind, value string
		complete    bool
	}{
		{`dependencies { "implementation"("g:a:1") }`, nil, "dependency", "g:a:1", true},
		{`dependencies { "customRuntime"(libs.core) }`, map[string]bool{"core": true}, "dependency", "libs.core", true},
		{`dependencies { constraints { "runtimeOnly"(platform("g:p:1")) } }`, nil, "constraint_platform", "g:p:1", true},
		{`dependencies { "implementation"(libs.missing) }`, nil, "dependency", "libs.missing", false},
		{`dependencies { "invalid-name"("g:a:1") }`, nil, "", "", false},
		{`dependencies { "${config}"("g:a:1") }`, nil, "", "", false},
		{`dependencies { ("impl" + suffix)("g:a:1") }`, nil, "", "", false},
		{`dependencies { "implementation"(computed()) }`, nil, "dependency", "<unresolved>", false},
	} {
		deps, reasons := testGradleDependencies("build.gradle.kts", []byte(tc.source), tc.aliases)
		if (len(reasons) == 0) != tc.complete {
			t.Errorf("%s: deps=%+v reasons=%v", tc.source, deps, reasons)
			continue
		}
		if tc.kind != "" && (len(deps) != 1 || deps[0].Kind != tc.kind || deps[0].Value != tc.value) {
			t.Errorf("%s: %+v", tc.source, deps)
		}
	}
}

func TestGradleMultilineIncludeTrailingExpression(t *testing.T) {
	for _, source := range []string{
		"include(\n ':app',\n) + computed\n",
		"include(\n ':app',\n)\n + computed\n",
		"include(\n ':app',\n).also { include(':other') }\n",
	} {
		units, _ := Gradle([]AdapterFile{gradleFile("settings.gradle.kts", source), gradleFile("app/build.gradle.kts", "")})
		for _, unit := range units {
			if unit.Fingerprint.Status == "complete" {
				t.Errorf("%q: %+v", source, unit)
			}
		}
	}
}

func TestGradleNestedAndUnparsedIncludes(t *testing.T) {
	for _, tc := range []struct{ settings, body string }{
		{"settings.gradle.kts", "with(settings) {\n include(\":b\")\n}"},
		{"settings.gradle.kts", "run {\n include(\":b\")\n}"},
		{"settings.gradle", "['b'].each {\n include ':b'\n}"},
		{"settings.gradle.kts", "include(\":b\"); println(1)"},
	} {
		source := "include(\":a\")\n" + tc.body
		units, unassigned := Gradle([]AdapterFile{gradleFile(tc.settings, source), gradleFile("a/build.gradle.kts", ""), gradleFile("b/build.gradle.kts", "")})
		if len(units) != 1 || units[0].Fingerprint.Status != "partial" || !slices.Contains(units[0].ReasonCodes, "gradle_member_unresolved") ||
			!slices.Contains(units[0].Members, "a/build.gradle.kts") || len(unassigned) != 1 || unassigned[0].Path != "b/build.gradle.kts" {
			t.Fatalf("%q: units=%+v unassigned=%+v", source, units, unassigned)
		}
	}
}

func TestGradleSettingsBuildLogic(t *testing.T) {
	for _, source := range []string{
		`rootProject.buildFileName = "root.gradle.kts"`, `rootProject.setBuildFileName("root.gradle.kts")`,
		`project(":a").buildFileName = "a.gradle.kts"`, `gradle.allprojects { }`, `gradle.subprojects { }`,
		`gradle.beforeProject { }`, `gradle.afterProject { }`, `gradle.projectsLoaded { }`, `gradle.projectsEvaluated { }`, `gradle.settingsEvaluated { }`,
	} {
		units, _ := Gradle([]AdapterFile{gradleFile("settings.gradle.kts", "include(\":a\")\n"+source), gradleFile("a/build.gradle.kts", "")})
		if len(units) != 1 || units[0].Fingerprint.Status != "partial" || !slices.Contains(units[0].ReasonCodes, "settings_build_logic_unresolved") {
			t.Fatalf("%q: %+v", source, units)
		}
	}
}

func TestGradleIncludeFlatSiblingUncertainty(t *testing.T) {
	for _, source := range []string{`includeFlat("sibling")`, "includeFlat 'sibling'", "includeFlat(\n \"sibling\",\n \"other\"\n)"} {
		files := []AdapterFile{gradleFile("main/settings.gradle.kts", source), gradleFile("sibling/build.gradle.kts", ""), gradleFile("independent/build.gradle.kts", "")}
		units, unassigned := Gradle(files)
		foundRoot, foundIndependent, foundSibling := false, false, false
		for _, u := range units {
			if u.ID == "gradle:main/settings.gradle.kts" {
				foundRoot = u.Fingerprint.Status == "partial"
			}
			if u.ID == "gradle:independent/build.gradle.kts" {
				foundIndependent = u.Fingerprint.Status == "complete"
			}
			if u.ID == "gradle:sibling/build.gradle.kts" {
				t.Fatalf("sibling reported independent: %+v", u)
			}
		}
		for _, u := range unassigned {
			if u.Path == "sibling/build.gradle.kts" && u.Reason == "gradle_membership_unresolved" {
				foundSibling = true
			}
		}
		if !foundRoot || !foundIndependent || !foundSibling {
			t.Fatalf("%q: units=%+v unassigned=%+v", source, units, unassigned)
		}
	}
	units, _ := Gradle([]AdapterFile{
		gradleFile("main/settings.gradle.kts", `includeFlat("sibling")`),
		gradleFile("sibling/settings.gradle.kts", ""),
		gradleFile("sibling/build.gradle.kts", ""),
	})
	if len(units) != 2 || units[0].Fingerprint.Status != "partial" || units[1].Fingerprint.Status != "partial" {
		t.Fatalf("claimed flat sibling reported complete: %+v", units)
	}
}

func TestGradleFlatClaimsAndScope(t *testing.T) {
	files := []AdapterFile{
		gradleFile("settings.gradle.kts", `include(":sibling")`),
		gradleFile("sibling/build.gradle.kts", ""),
		gradleFile("main/settings.gradle.kts", `includeFlat("sibling")`),
	}
	units, _ := Gradle(files)
	if len(units) != 2 || units[0].Fingerprint.Status != "partial" || units[1].Fingerprint.Status != "partial" {
		t.Fatalf("competing flat claim: %+v", units)
	}
	units, unassigned := Gradle([]AdapterFile{
		gradleFile("group/main/settings.gradle.kts", "includeFlat(name)"),
		gradleFile("group/sibling/build.gradle.kts", ""),
		gradleFile("elsewhere/build.gradle.kts", ""),
	})
	if len(units) != 2 || units[0].Root != "elsewhere" || units[0].Fingerprint.Status != "complete" || len(unassigned) != 1 || unassigned[0].Path != "group/sibling/build.gradle.kts" {
		t.Fatalf("computed flat scope: %+v %+v", units, unassigned)
	}
}
