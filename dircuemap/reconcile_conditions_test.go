package dircuemap_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func TestReconcileVersionAffectingUnitInputs(t *testing.T) {
	const py = "[project]\nname='app'\nversion='1.0'\ndependencies=['lib==1.0.0']\n"
	const cargo = "[package]\nname='app'\nversion='1.0.0'\n[dependencies]\nlib='=1.0.0'\n"
	const npm = `{"name":"app","dependencies":{"lib":"1.0.0"}}`
	const maven = "maven/org.example/lib@1"
	propertyPOM := strings.NewReplacer("<version>1</version></dependency>", "<version>${lib}</version></dependency>",
		"<dependencies>", "<properties><lib>1</lib></properties><dependencies>").Replace(fixturePOM)
	for _, tc := range []struct {
		name, member, manifest, purl, extra, content, reason string
	}{
		{"root", "pom.xml", fixturePOM, maven, "", "", ""},
		{"maven", "pom.xml", propertyPOM, maven, ".mvn/maven.config", "-Dversion=2", "maven_config_uninspected"},
		{"maven_literal", "pom.xml", fixturePOM, maven, ".mvn/maven.config", "-Dversion=2", ""},
		{"extensions", "pom.xml", fixturePOM, maven, ".mvn/extensions.xml", "<extensions/>", "maven_config_uninspected"},
		{"jvm", "pom.xml", propertyPOM, maven, ".mvn/jvm.config", "-Dversion=2", "maven_config_uninspected"},
		{"settings", "pom.xml", propertyPOM, maven, "settings.xml", "<settings/>", "maven_config_uninspected"},
		{"build_extension", "pom.xml", strings.Replace(fixturePOM, "</project>", "<build><extensions><extension><artifactId>x</artifactId></extension></extensions></build></project>", 1), maven, "", "", "maven_extension_uninspected"},
		{"cargo", "Cargo.toml", cargo, "cargo/lib@1.0.0", ".cargo/config.toml", "[patch.crates-io]\nlib={path='patched'}", "cargo_configuration_unevaluated"},
		{"uv", "pyproject.toml", py, "pypi/lib@1.0.0", "uv.toml", "override-dependencies=['lib==2']", "unsupported_python_environment_syntax"},
		{"pnpm", "package.json", npm, "npm/lib@1.0.0", "pnpm-workspace.yaml", "packages: []\noverrides:\n  lib: 2.0.0\n", "node_overrides_unevaluated"},
		{"pnpm_member", "a/package.json", npm, "npm/lib@1.0.0", "pnpm-workspace.yaml", "packages: ['a']\noverrides:\n  lib: 2.0.0\n", "node_overrides_unevaluated"},
		{"npm_member", "a/package.json", npm, "npm/lib@1.0.0", "package.json", `{"name":"root","workspaces":["a"],"overrides":{"lib":"2.0.0"}}`, "node_overrides_unevaluated"},
		{"hook", "package.json", npm, "npm/lib@1.0.0", ".pnpmfile.cjs", "", "manager_hook_unevaluated"},
		{"yarn_plugins", "package.json", `{"name":"app","packageManager":"yarn@3.6.0","dependencies":{"lib":"1.0.0"}}`, "npm/lib@1.0.0", ".yarnrc.yml", "plugins: []", "manager_plugins_unevaluated"},
		{"benign_uv", "pyproject.toml", py, "pypi/lib@1.0.0", "uv.toml", "compile-bytecode = true", ""},
		{"nonblocking_partial", "pyproject.toml", py, "pypi/lib@1.0.0", "pdm.lock", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{tc.member: tc.manifest}
			if tc.extra != "" {
				files[tc.extra] = tc.content
			}
			s := saveFixture(t, files, snapshotOptions())
			snap, err := dircuemap.ReadSnapshot(s)
			if err != nil {
				t.Fatal(err)
			}
			u := snap.Map.ResolutionUnits.Units[0]
			if tc.name == "root" && u.Fingerprint.Status != "complete" || tc.name != "root" && u.Fingerprint.Status != "partial" {
				t.Fatalf("unexpected fingerprint: %+v", u)
			}
			report := cyclone(fmt.Sprintf(`{"type":"library","name":"lib","purl":"pkg:%s"}`, tc.purl), "")
			out := reconcile(t, s, []dircuemap.ReportAttachment{report}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, report, tc.member)}})
			rows := out.Reports[0].Comparisons
			status := "indeterminate"
			if tc.reason == "" {
				status = "supported_match"
			}
			if len(rows) != 1 || rows[0].Reason != tc.reason || rows[0].Status != status {
				t.Fatalf("want %s %s, got %+v. conditions=%+v reasons=%v", status, tc.reason, rows, u.Conditions, u.ReasonCodes)
			}
		})
	}
}

func TestReconcileUVPackageConditions(t *testing.T) {
	const project = "[project]\nname='app'\nversion='1.0'\ndependencies=['My.pkg==1.0.0','Other==1.0.0']\n"
	for _, tc := range []struct{ name, config, code string }{
		{"override", "[tool.uv]\noverride-dependencies=['MY_pkg==2']", "uv_override_dependencies_unevaluated"},
		{"constraint", "[tool.uv]\nconstraint-dependencies=['MY_pkg<2']", "uv_constraint_dependencies_unevaluated"},
		{"exclude", "[tool.uv]\nexclude-dependencies=['MY_pkg']", "uv_exclude_dependencies_unevaluated"},
		{"override_url", "[tool.uv]\noverride-dependencies=['MY_PKG @ https://user:SECRET@example.test/lib.tar.gz']", "uv_override_dependencies_unevaluated"},
		{"sources", "[tool.uv.sources]\nmy-pkg={git='https://user:SECRET@example.test/lib.git'}", "uv_sources_unevaluated"},
		{"conditional", "[tool.uv.sources]\nmy-pkg=[{index='private', marker=\"sys_platform == 'linux'\"}]", "uv_sources_unevaluated"},
	} {
		for _, workspace := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/workspace=%v", tc.name, workspace), func(t *testing.T) {
				const root = "pyproject.toml"
				member := root
				files := map[string]string{root: project + tc.config}
				if workspace {
					member = "app/pyproject.toml"
					files[root] = tc.config + "\n[tool.uv.workspace]\nmembers=['app']\n"
					files[member] = project
				}
				s := saveFixture(t, files, snapshotOptions())
				if strings.Contains(string(s), "SECRET") {
					t.Fatal("source credentials disclosed")
				}
				snap, err := dircuemap.ReadSnapshot(s)
				if err != nil {
					t.Fatal(err)
				}
				u := snap.Map.ResolutionUnits.Units[0]
				if u.Fingerprint.Status != "partial" || u.Fingerprint.Digest != "" || !slices.Contains(u.ReasonCodes, tc.code) {
					t.Errorf("missing %s: %+v", tc.code, u)
				}
				if len(u.Conditions) != 1 || u.Conditions[0].Path != root || u.Conditions[0].Code != tc.code || u.Conditions[0].State != "unevaluated" {
					t.Errorf("wrong conditions: %+v", u.Conditions)
				}
				report := cyclone(`{"type":"library","name":"my-pkg","purl":"pkg:pypi/my-pkg@1.0.0"},{"type":"library","name":"other","purl":"pkg:pypi/other@1.0.0"}`, "")
				out := reconcile(t, s, []dircuemap.ReportAttachment{report}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, report, member)}})
				rows := out.Reports[0].Comparisons
				if len(rows) != 2 || rows[0].Key != "my-pkg" || rows[0].Status != "indeterminate" || rows[0].Reason != tc.code || rows[1].Key != "other" || rows[1].Status != "supported_match" {
					t.Fatalf("wrong package attribution: %+v", rows)
				}
			})
		}
	}
}
