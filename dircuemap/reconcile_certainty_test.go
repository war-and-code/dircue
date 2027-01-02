package dircuemap_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

// certainty reconciles one member against one report and returns its result.
func certainty(t *testing.T, files map[string]string, member, scope string, report dircuemap.ReportAttachment) *dircuemap.Reconciliation {
	t.Helper()
	s := saveFixture(t, files, snapshotOptions())
	b := bind(s, report, member)
	b.Scope = scope
	return reconcile(t, s, []dircuemap.ReportAttachment{report}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{b}})
}

func purlReport(purls ...string) dircuemap.ReportAttachment {
	var components []string
	for _, purl := range purls {
		name, _, _ := strings.Cut(purl[strings.LastIndex(purl, "/")+1:], "@")
		components = append(components, fmt.Sprintf(`{"type":"library","name":%q,"purl":"pkg:%s"}`, name, purl))
	}
	return cyclone(strings.Join(components, ","), "")
}

func outcomes(out *dircuemap.Reconciliation) []string {
	rows := []string{}
	for _, row := range out.Reports[0].Comparisons {
		rows = append(rows, strings.TrimSpace(row.Key+" "+row.Status+" "+row.Reason))
	}
	return rows
}

func expect(t *testing.T, name string, out *dircuemap.Reconciliation, want ...string) {
	t.Helper()
	if got := outcomes(out); !slices.Equal(got, want) {
		t.Errorf("%s: got %q, want %q", name, got, want)
	}
}

const (
	gradlePlugins = "plugins { id 'java' }\n"
	gradleLib     = "dependencies { implementation 'org.example:lib:1.0' }\n"
	kotlinPlugins = "plugins { java }\n"
	kotlinLib     = "dependencies { implementation(\"org.example:lib:1.0\") }\n"
)

func gradleProject(script string, kotlin bool) (map[string]string, string) {
	if kotlin {
		return map[string]string{"build.gradle.kts": script, "settings.gradle.kts": "rootProject.name = \"app\"\n"}, "build.gradle.kts"
	}
	return map[string]string{"build.gradle": script, "settings.gradle": "rootProject.name = 'app'\n"}, "build.gradle"
}

// Rules in the build script can replace, raise or remove the declared module.
func TestReconcileGradleResolutionRules(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		kotlin       bool
	}{
		{"force", gradlePlugins + "configurations.all { resolutionStrategy { force 'org.example:lib:2.0' } }\n" + gradleLib, false},
		{"force_property", gradlePlugins + "configurations.all { resolutionStrategy.force 'org.example:lib:2.0' }\n" + gradleLib, false},
		{"each_dependency", gradlePlugins + "configurations.all { resolutionStrategy.eachDependency { d -> if (d.requested.name == 'lib') d.useVersion '2.0' } }\n" + gradleLib, false},
		{"substitution", gradlePlugins + "configurations.all { resolutionStrategy.dependencySubstitution { substitute module('org.example:lib') using module('org.example:other:1') } }\n" + gradleLib, false},
		{"exclude_all", gradlePlugins + "configurations.all { exclude group: 'org.example', module: 'lib' }\n" + gradleLib, false},
		{"exclude_block", gradlePlugins + "configurations { runtimeClasspath { exclude group: 'org.example', module: 'lib' } }\n" + gradleLib, false},
		{"exclude_call", gradlePlugins + "configurations.implementation.exclude(group: 'org.example', module: 'lib')\n" + gradleLib, false},
		{"clear", gradlePlugins + gradleLib + "configurations.implementation.dependencies.clear()\n", false},
		{"locking", gradlePlugins + "dependencyLocking { lockAllConfigurations() }\n" + gradleLib, false},
		{"replaced_module", gradlePlugins + "dependencies {\n implementation 'org.example:lib:1.0'\n modules { module('org.example:lib') { replacedBy 'org.example:other' } }\n}\n", false},
		{"detached", gradlePlugins + "configurations.runtimeClasspath.extendsFrom = []\n" + gradleLib, false},
		{"no_plugins", "configurations.all { exclude group: 'org.example', module: 'lib' }\n" + gradleLib, false},
		{"kotlin_force", kotlinPlugins + "configurations.all { resolutionStrategy { force(\"org.example:lib:2.0\") } }\n" + kotlinLib, true},
		{"kotlin_exclude", kotlinPlugins + "configurations.all { exclude(group = \"org.example\", module = \"lib\") }\n" + kotlinLib, true},
		{"kotlin_named", kotlinPlugins + "configurations.named(\"implementation\") { exclude(mapOf(\"group\" to \"org.example\")) }\n" + kotlinLib, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files, member := gradleProject(tc.script, tc.kotlin)
			for _, report := range []dircuemap.ReportAttachment{purlReport(), purlReport("maven/org.example/lib@1.0"), purlReport("maven/org.example/lib@2.0")} {
				out := certainty(t, files, member, "runtime", report)
				if out.Coverage != "partial" {
					t.Errorf("coverage: %s %q", out.Coverage, out.Reasons)
				}
				for _, row := range out.Reports[0].Comparisons {
					if row.Status != "indeterminate" {
						t.Errorf("script can change this result: %+v", row)
					}
				}
			}
		})
	}
}

// Ordinary scripts must keep their exact matches and absences.
func TestReconcileGradleOrdinaryBuilds(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		kotlin       bool
	}{
		{"plain", gradlePlugins + gradleLib, false},
		{"settings", gradlePlugins + "group = 'x'\nversion = '1'\nrepositories { mavenCentral() }\njava { toolchain { languageVersion = JavaLanguageVersion.of(17) } }\ntasks.named('test') { useJUnitPlatform() }\n" + gradleLib, false},
		{"file_filter", gradlePlugins + "test { exclude '**/Slow*' }\n" + gradleLib, false},
		{"configuration", gradlePlugins + "configurations { compileOnly { extendsFrom annotationProcessor } }\n" + gradleLib, false},
		{"cache", gradlePlugins + "configurations.all { resolutionStrategy.cacheChangingModulesFor 0, 'seconds' }\n" + gradleLib, false},
		{"fat_jar", gradlePlugins + "jar { from { configurations.runtimeClasspath.collect { it.isDirectory() ? it : zipTree(it) } } }\n" + gradleLib, false},
		{"kotlin", kotlinPlugins + "val extra by configurations.creating\ntasks.test { useJUnitPlatform() }\n" + kotlinLib, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files, member := gradleProject(tc.script, tc.kotlin)
			out := certainty(t, files, member, "runtime", purlReport("maven/org.example/lib@1.0"))
			expect(t, "present", out, "org.example:lib supported_match")
			if out.Coverage != "complete" {
				t.Errorf("coverage: %s %q", out.Coverage, out.Reasons)
			}
			expect(t, "absent", certainty(t, files, member, "runtime", purlReport()), "org.example:lib missing_from_report")
			// Another dependency can raise a plain Gradle version.
			expect(t, "raised", certainty(t, files, member, "runtime", purlReport("maven/org.example/lib@1.1")), "org.example:lib indeterminate version_comparison_unresolved")
		})
	}
}

// A declaration without a row must still show up in the coverage.
func TestReconcileUnseenDeclarations(t *testing.T) {
	const reason = "incomplete_static_declarations"
	gradle := func(body string) map[string]string {
		files, _ := gradleProject(gradlePlugins+body, false)
		return files
	}
	for _, tc := range []struct {
		name, member string
		files        map[string]string
		partial      bool
	}{
		{"npm_value", "package.json", map[string]string{"package.json": `{"name":"app","dependencies":{"lib":5}}`}, true},
		{"npm_empty", "package.json", map[string]string{"package.json": `{"name":"app"}`}, false},
		{"requirements_line", "requirements.txt", map[string]string{"requirements.txt": "lib 1.0 ???\n"}, true},
		{"requirements_include", "requirements.txt", map[string]string{"requirements.txt": "-r missing.txt\n"}, true},
		{"requirements_empty", "requirements.txt", map[string]string{"requirements.txt": "# none\n"}, false},
		{"python_dynamic", "pyproject.toml", map[string]string{"pyproject.toml": "[project]\nname='app'\ndynamic=['dependencies']\n"}, true},
		{"python_dynamic_version", "pyproject.toml", map[string]string{"pyproject.toml": "[project]\nname='app'\ndynamic=['version']\ndependencies=[]\n"}, false},
		{"poetry", "pyproject.toml", map[string]string{"pyproject.toml": "[tool.poetry]\nname='app'\n[tool.poetry.dependencies]\npython='^3.10'\nlib='1.0'\n"}, true},
		{"poetry_group", "pyproject.toml", map[string]string{"pyproject.toml": "[tool.poetry.group.main.dependencies]\nlib='1.0'\n"}, true},
		{"poetry_python_only", "pyproject.toml", map[string]string{"pyproject.toml": "[tool.poetry]\nname='app'\n[tool.poetry.dependencies]\npython='^3.10'\n"}, false},
		{"hatch", "pyproject.toml", map[string]string{"pyproject.toml": "[project]\nname='app'\ndependencies=[]\n[tool.hatch.envs.test]\ndependencies=['lib==1']\n"}, true},
		{"cargo_value", "Cargo.toml", map[string]string{"Cargo.toml": "[package]\nname='app'\nversion='0.1.0'\n[dependencies]\nlib=5\n"}, true},
		{"go_version", "go.mod", map[string]string{"go.mod": "module example.test/app\n\ngo 1.22\n\nrequire example.test/lib BAD\n"}, true},
		{"go_empty", "go.mod", map[string]string{"go.mod": "module example.test/app\n\ngo 1.22\n"}, false},
		{"nuget_list", "app.csproj", map[string]string{"app.csproj": `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup><ItemGroup><PackageReference Include="A;B" Version="1.0.0" /></ItemGroup></Project>`}, true},
		{"nuget_empty", "app.csproj", map[string]string{"app.csproj": `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup></Project>`}, false},
		{"maven_parent", "pom.xml", map[string]string{"pom.xml": "<project><parent>" + parentGAV + "<relativePath/></parent><artifactId>app</artifactId></project>"}, true},
		{"gradle_if", "build.gradle", gradle("dependencies {\n if (x) {\n  implementation 'org.example:lib:1'\n }\n}\n"), true},
		{"gradle_each", "build.gradle", gradle("dependencies {\n ['a'].each { implementation \"org.example:$it:1\" }\n}\n"), true},
		{"gradle_list", "build.gradle", gradle("dependencies {\n implementation 'org.example:lib:1', 'org.example:other:1'\n}\n"), true},
		{"gradle_bundle", "build.gradle", gradle("dependencies {\n implementation libs.bundles.all\n}\n"), true},
		{"gradle_map", "build.gradle", gradle("dependencies {\n implementation group: 'org.example', name: 'lib', version: '1'\n}\n"), false},
		{"gradle_project", "build.gradle", gradle("dependencies {\n implementation project(':lib')\n}\n"), false},
		{"gradle_after_evaluate", "build.gradle", gradle("afterEvaluate {\n dependencies {\n  implementation 'org.example:lib:1'\n }\n}\n"), true},
		{"gradle_empty", "build.gradle", gradle(""), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := certainty(t, tc.files, tc.member, "runtime", purlReport())
			if (out.Coverage == "partial") != tc.partial || slices.Contains(out.Reasons, reason) != tc.partial {
				t.Errorf("coverage: %s %q", out.Coverage, out.Reasons)
			}
		})
	}

	// Declarations that were read stay comparable.
	files := map[string]string{"pyproject.toml": "[project]\nname='app'\nversion='1'\ndependencies=['lib==1.0.0']\n[tool.hatch.envs.test]\ndependencies=['other==1']\n"}
	expect(t, "present", certainty(t, files, "pyproject.toml", "runtime", purlReport("pypi/lib@1.0.0")), "lib supported_match")
	expect(t, "absent", certainty(t, files, "pyproject.toml", "runtime", purlReport()), "lib missing_from_report")

	// MSBuild can add items from an imported file.
	out := certainty(t, map[string]string{
		"App.csproj": `<Project Sdk="Microsoft.NET.Sdk"><Import Project="deps.props"/></Project>`,
		"deps.props": `<Project><ItemGroup><PackageReference Include="Lib" Version="1.0.0"/></ItemGroup></Project>`,
	}, "App.csproj", "all", purlReport())
	if out.Coverage != "partial" || !slices.Contains(out.Reasons, "inherited_declarations_unreconciled") {
		t.Errorf("imported MSBuild file: %s %q", out.Coverage, out.Reasons)
	}
}

// Maven arguments and settings can change a property, never a literal.
func TestReconcileMavenConfiguration(t *testing.T) {
	const matched, changed = "org.example:lib supported_match", "org.example:lib indeterminate maven_config_uninspected"
	property := strings.Replace(strings.Replace(fixturePOM, "<version>1</version></dependency>", "<version>${v}</version></dependency>", 1), "<dependencies>", "<properties><v>1</v></properties><dependencies>", 1)
	identity := strings.Replace(strings.Replace(fixturePOM, "<groupId>org.example", "<groupId>${g}", 1), "<dependencies>", "<properties><g>org.example</g></properties><dependencies>", 1)
	present, absent := purlReport("maven/org.example/lib@1"), purlReport()
	for _, config := range []string{".mvn/maven.config", ".mvn/jvm.config", "settings.xml"} {
		run := func(pom string, report dircuemap.ReportAttachment) *dircuemap.Reconciliation {
			return certainty(t, map[string]string{"pom.xml": pom, config: "<settings/>"}, "pom.xml", "runtime", report)
		}
		expect(t, config+" literal", run(fixturePOM, present), matched)
		expect(t, config+" literal absent", run(fixturePOM, absent), "org.example:lib missing_from_report")
		expect(t, config+" property", run(property, present), changed)
		expect(t, config+" property absent", run(property, absent), changed)
		expect(t, config+" property identity", run(identity, present), changed)
	}
	const child = `<project><modelVersion>4.0.0</modelVersion><parent><groupId>g</groupId><artifactId>p</artifactId><version>1</version></parent><artifactId>c</artifactId></project>`
	inherited := func(from, to string) *dircuemap.Reconciliation {
		parent := strings.Replace(`<project><modelVersion>4.0.0</modelVersion><groupId>g</groupId><artifactId>p</artifactId><version>1</version><packaging>pom</packaging><properties><v>1</v></properties><dependencies><dependency><groupId>org.example</groupId><artifactId>lib</artifactId><version>1</version></dependency></dependencies></project>`, from, to, 1)
		return certainty(t, map[string]string{"pom.xml": parent, "c/pom.xml": child, ".mvn/maven.config": "-Dv=2"}, "c/pom.xml", "runtime", present)
	}
	expect(t, "inherited literal", inherited("", ""), matched, "org.example:lib indeterminate dependency_scope_not_attested")
	expect(t, "inherited property", inherited("lib</artifactId><version>1", "lib</artifactId><version>${v}"), changed, changed)
	expect(t, "property without configuration", certainty(t, map[string]string{"pom.xml": property}, "pom.xml", "runtime", present), matched)
	// Extensions run code, so they still qualify a literal.
	expect(t, "extensions", certainty(t, map[string]string{"pom.xml": fixturePOM, ".mvn/extensions.xml": "<extensions/>", ".mvn/maven.config": "-q"}, "pom.xml", "runtime", present), changed)
}

func TestReconcileNodeOverridesByPackage(t *testing.T) {
	const reason = " indeterminate node_overrides_unevaluated"
	const both = `"dependencies":{"a":"1.0.0","b":"1.0.0"}`
	report := purlReport("npm/a@1.0.0", "npm/b@1.0.0")
	for _, tc := range []struct {
		name  string
		files map[string]string
		a, b  string
	}{
		{"npm", map[string]string{"package.json": `{"name":"app",` + both + `,"overrides":{"a":"2.0.0"}}`}, reason, " supported_match"},
		{"npm_unrelated", map[string]string{"package.json": `{"name":"app",` + both + `,"overrides":{"other":"2.0.0"}}`}, " supported_match", " supported_match"},
		{"npm_nested", map[string]string{"package.json": `{"name":"app",` + both + `,"overrides":{"other":{".":"1.0.0","a@^1":"2.0.0"}}}`}, reason, " supported_match"},
		{"npm_invalid", map[string]string{"package.json": `{"name":"app",` + both + `,"overrides":{"a":5}}`}, reason, reason},
		{"yarn", map[string]string{"yarn.lock": "", "package.json": `{"name":"app",` + both + `,"resolutions":{"other/**/b":"2.0.0"}}`}, " supported_match", reason},
		{"yarn_glob", map[string]string{"yarn.lock": "", "package.json": `{"name":"app",` + both + `,"resolutions":{"**/*":"2.0.0"}}`}, reason, reason},
		{"pnpm", map[string]string{"package.json": `{"name":"app",` + both + `}`, "pnpm-workspace.yaml": "packages: []\noverrides:\n  'other@>=1 <2>b@1': 2.0.0\n"}, " supported_match", reason},
		{"pnpm_spaced", map[string]string{"package.json": `{"name":"app",` + both + `,"pnpm":{"overrides":{"foo@1.0.0 > b":"2.0.0"}}}`}, " supported_match", reason},
		{"pnpm_scoped", map[string]string{"package.json": `{"name":"app",` + both + `}`, "pnpm-workspace.yaml": "packages: []\noverrides:\n  '@scope/foo@1.0.0 > a': 2.0.0\n"}, reason, " supported_match"},
		{"pnpm_unknown", map[string]string{"package.json": `{"name":"app",` + both + `,"pnpm":{"overrides":{"foo@1 -> b":"2.0.0"}}}`}, reason, reason},
		{"pnpm_field", map[string]string{"pnpm-lock.yaml": "lockfileVersion: '9.0'\n", "package.json": `{"name":"app",` + both + `,"pnpm":{"overrides":{"a":"2.0.0"}}}`}, reason, " supported_match"},
		{"patched", map[string]string{"package.json": `{"name":"app",` + both + `}`, "pnpm-workspace.yaml": "packages: []\npatchedDependencies:\n  b@1.0.0: b.patch\n"}, " supported_match", reason},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expect(t, tc.name, certainty(t, tc.files, "package.json", "runtime", report), "a"+tc.a, "b"+tc.b)
		})
	}
}

// npm removes the regular entry when an optional entry has the same name.
func TestReconcileNodeOptionalDuplicate(t *testing.T) {
	const optional = "lib indeterminate optional_or_peer_dependency"
	manifest := func(version string) map[string]string {
		return map[string]string{"package.json": `{"name":"app","dependencies":{"lib":"1.0.0"},"optionalDependencies":{"lib":"` + version + `"}}`}
	}
	expect(t, "absent", certainty(t, manifest("1.0.0"), "package.json", "runtime", purlReport()), optional, optional)
	expect(t, "present", certainty(t, manifest("1.0.0"), "package.json", "runtime", purlReport("npm/lib@1.0.0")), "lib supported_match", optional)
	expect(t, "other version", certainty(t, manifest("2.0.0"), "package.json", "runtime", purlReport("npm/lib@2.0.0")), optional, optional)
}

func TestReconcileReportEvidenceLimits(t *testing.T) {
	const metadata = `,"metadata":{"component":{"type":"application","name":"app","bom-ref":"r"}}`
	const a = `{"type":"library","name":"a","bom-ref":"a","purl":"pkg:npm/a@1.0.0"}`
	const child = `,{"type":"library","name":"t","bom-ref":"t","purl":"pkg:npm/t@1.0.0"}`
	const edges = `{"ref":"r","dependsOn":["a"]},{"ref":"a","dependsOn":["t"]}`
	const missing, unknown = "b missing_from_report", "b indeterminate incomplete_package_evidence"
	graph := func(components, dependencies string) dircuemap.ReportAttachment {
		return cyclone(a+child+components, metadata+`,"dependencies":[`+dependencies+`]`)
	}
	syft := func(version string) dircuemap.ReportAttachment {
		return dircuemap.ReportAttachment{Kind: "syft-json", Data: []byte(`{"descriptor":{"name":"syft"},"schema":{"version":"` + version + `"},"artifacts":[{"id":"1","name":"a","version":"1.0.0","type":"npm","purl":"pkg:npm/a@1.0.0"}]}`)}
	}
	files := map[string]string{"package.json": `{"name":"app","dependencies":{"a":"1.0.0","b":"1.0.0"}}`}
	for _, tc := range []struct {
		name      string
		report    dircuemap.ReportAttachment
		b         string
		inventory string
	}{
		{"complete_graph", graph("", edges+`,{"ref":"t"}`), missing, "complete"},
		{"transitive_without_entry", graph("", edges), missing, "complete"},
		{"file_component", graph(`,{"type":"file","name":"f","bom-ref":"f"}`, edges+`,{"ref":"t"}`), missing, "complete"},
		{"operating_system", graph(`,{"type":"operating-system","name":"alpine","bom-ref":"o"}`, edges+`,{"ref":"t"}`), missing, "complete"},
		{"unidentified_library", graph(`,{"type":"library","name":"b","bom-ref":"q"}`, edges+`,{"ref":"t"}`), unknown, "complete"},
		{"unresolved_reference", graph("", edges+`,{"ref":"t","dependsOn":["gone"]}`), unknown, "complete"},
		{"composition_complete", cyclone(a, `,"compositions":[{"aggregate":"complete"}]`), missing, "complete"},
		{"composition_incomplete", cyclone(a, `,"compositions":[{"aggregate":"incomplete"}]`), unknown, "partial"},
		{"composition_new_value", cyclone(a, `,"compositions":[{"aggregate":"password=SECRET"}]`), unknown, "partial"},
		{"syft_tested", syft("16.1.10"), missing, "complete"},
		{"syft_same_revision", syft("16.1.9"), missing, "complete"},
		{"syft_other_revision", syft("16.2.0"), unknown, "complete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := certainty(t, files, "package.json", "runtime", tc.report)
			expect(t, tc.name, out, "a supported_match", tc.b)
			if got := out.Reports[0].InventoryCoverage; got != tc.inventory {
				t.Errorf("inventory coverage %s, want %s", got, tc.inventory)
			}
			if strings.Contains(string(snapshotBytes(t, out)), "SECRET") {
				t.Error("report text retained")
			}
		})
	}
}

// Without a parent, the scope is unknown and the package can still be matched.
func TestReconcileMavenUnknownScope(t *testing.T) {
	files := map[string]string{"pom.xml": "<project><parent>" + parentGAV + "<relativePath/></parent><artifactId>app</artifactId><dependencies>" + inheritedLib + "</dependencies></project>"}
	for _, scope := range []string{"compile", "runtime", "all"} {
		expect(t, scope+" present", certainty(t, files, "pom.xml", scope, purlReport("maven/org.example/lib@1")), "org.example:lib supported_match")
		expect(t, scope+" other version", certainty(t, files, "pom.xml", scope, purlReport("maven/org.example/lib@2")), "org.example:lib version_conflict different_literal_version")
		expect(t, scope+" absent", certainty(t, files, "pom.xml", scope, purlReport()), "org.example:lib indeterminate maven_inherited_scope_unknown")
	}
	withBOM := maps.Clone(files)
	withBOM["pom.xml"] = strings.Replace(fixturePOM, "<dependencies>", "<dependencyManagement><dependencies><dependency><groupId>org.example</groupId><artifactId>bom</artifactId><version>1</version><type>pom</type><scope>import</scope></dependency></dependencies></dependencyManagement><dependencies>", 1)
	expect(t, "external BOM present", certainty(t, withBOM, "pom.xml", "runtime", purlReport("maven/org.example/lib@1")), "org.example:lib supported_match")
	expect(t, "external BOM absent", certainty(t, withBOM, "pom.xml", "runtime", purlReport()), "org.example:lib indeterminate maven_inherited_scope_unknown")
}
