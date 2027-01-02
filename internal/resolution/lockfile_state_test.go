package resolution

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/ecosystems"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

const (
	npmDeps    = `{"dependencies":{"left-pad":"^1.3.0"}}`
	gradleDeps = "dependencies { implementation 'org.slf4j:slf4j-api:2.0.9' }\n"
	cargoDeps  = "[package]\nname = 'a'\nversion = '0.1.0'\n[dependencies]\nserde = '1'\n"
)

func lockUnits(t *testing.T, contents map[string]string, limits AdapterLimits) *Fragment {
	t.Helper()
	r := &Fragment{Version: Version, RuleSet: RuleSet, Units: []Unit{}, Unassigned: []Unassigned{}, InventoryComplete: true}
	Extend(r, adapterFiles(contents), nil, limits)
	return r
}

// lockSummary renders "manager support state" and then any observed paths
// after =, expected paths after > and reasons after ?.
func lockSummary(l *mapdoc.ResolutionLockfile) string {
	if l == nil {
		return "none"
	}
	out := fmt.Sprintf("%s %s %s", l.Manager, l.Support, l.State)
	for _, v := range []struct {
		mark   string
		values []string
	}{{"=", l.Paths}, {">", l.ExpectedPaths}, {"?", l.Reasons}} {
		if len(v.values) > 0 {
			out += " " + v.mark + strings.Join(v.values, ",")
		}
	}
	return out
}

func TestLockfileStates(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  map[string]string
	}{
		{"npm", map[string]string{
			"a/package.json": npmDeps, "a/package-lock.json": `{"lockfileVersion":3,"packages":{}}`,
			"b/package.json": npmDeps, "c/package.json": `{"name":"c"}`, "d/package.json": `{"dependencies":[]`,
			"e/package.json": npmDeps, "e/.npmrc": "; package-lock=true\npackage-lock = false\n",
			"f/package.json": npmDeps, "f/npm-shrinkwrap.json": `{"lockfileVersion":3,"packages":{}}`,
			"g/package.json": `{"packageManager":"npm@10.0.0","dependencies":{"a":"1"}}`,
			"h/package.json": `{"packageManager":"other@1.0.0","dependencies":{"a":"1"}}`,
			"i/package.json": `{"packageManager":"npm@10.0.0","dependencies":{"a":"1"}}`, "i/yarn.lock": "# yarn lockfile v1\n",
			"j/package.json": `{"peerDependencies":{"react":"*"}}`,
			"k/package.json": `{"dependencies":"left-pad"}`,
		}, map[string]string{
			"npm:a/package.json": "npm default observed =a/package-lock.json",
			"npm:b/package.json": "npm default missing >b/package-lock.json ?package_manager_assumed",
			"npm:c/package.json": "npm default not_applicable ?no_declared_dependencies",
			"npm:d/package.json": "npm default indeterminate >d/package-lock.json ?dependencies_unknown,package_manager_assumed",
			"npm:e/package.json": "npm default missing >e/package-lock.json ?disabled_by_setting,package_manager_assumed",
			"npm:f/package.json": "npm default observed =f/npm-shrinkwrap.json",
			"npm:g/package.json": "npm default missing >g/package-lock.json",
			"npm:h/package.json": "unknown unknown indeterminate ?package_manager_unknown",
			"npm:i/package.json": "npm default indeterminate >i/package-lock.json ?other_manager_lockfile",
			"npm:j/package.json": "npm default missing >j/package-lock.json ?package_manager_assumed",
			"npm:k/package.json": "npm default indeterminate >k/package-lock.json ?dependencies_unknown,package_manager_assumed",
		}},
		{"node workspaces", map[string]string{
			"y/package.json":            `{"packageManager":"yarn@4.0.0","workspaces":["packages/*"]}`,
			"y/packages/b/package.json": npmDeps, "y/tools/c/package.json": npmDeps,
			"p/package.json": `{"packageManager":"pnpm@9.0.0"}`, "p/pnpm-workspace.yaml": "packages: ['pkgs/*']\nsharedWorkspaceLockfile: false\n",
			"p/pkgs/a/package.json": npmDeps, "p/pkgs/a/pnpm-lock.yaml": "lockfileVersion: '9.0'\n", "p/pkgs/b/package.json": npmDeps, "p/pkgs/c/package.json": "{}",
			"q/package.json": npmDeps, "q/pnpm-workspace.yaml": "packages: ['pkgs/*']\nlockfile-dir: ../locks\n",
			"r/package.json": npmDeps, "r/pnpm-lock.yaml": "lockfileVersion: '9.0'\n",
			"s/package.json": `{"packageManager":"yarn@3.6.0","dependencies":{"a":"1"}}`, "s/.yarnrc.yml": "lockfileFilename: other.lock\n",
			"yc/package.json": `{"packageManager":"yarn@1.22.0","dependencies":{"a":"1"}}`, "yc/.yarnrc": "# the lockfile is yarn.lock\n--install.frozen-lockfile true\n",
			"yd/package.json": `{"packageManager":"yarn@1.22.0","dependencies":{"a":"1"}}`, "yd/.yarnrc": "--install.pure-lockfile true\r\n",
			"u/package.json": `{"packageManager":"bun@1.2.0","dependencies":{"a":"1"}}`,
			"w/package.json": `{"workspaces":["../bad["],"dependencies":{"a":"1"}}`, "w/x/package.json": npmDeps,
			"m/lerna.json": "{}", "m/packages/a/package.json": npmDeps,
		}, map[string]string{
			"yarn:y/package.json":           "yarn default missing >y/yarn.lock",
			"npm:y/tools/c/package.json":    "yarn default missing >y/tools/c/yarn.lock ?package_manager_assumed",
			"pnpm:p/package.json":           "pnpm default observed =p/pkgs/a/pnpm-lock.yaml >p/pkgs/b/pnpm-lock.yaml ?members_without_lockfile",
			"pnpm:q/package.json":           "pnpm default indeterminate >q/pnpm-lock.yaml ?lockfile_settings_unresolved",
			"pnpm:r/package.json":           "pnpm default observed =r/pnpm-lock.yaml",
			"yarn:yc/package.json":          "yarn default missing >yc/yarn.lock",
			"yarn:yd/package.json":          "yarn default missing >yd/yarn.lock ?disabled_by_setting",
			"yarn:s/package.json":           "yarn default indeterminate ?lockfile_location_configured",
			"bun:u/package.json":            "bun default missing >u/bun.lock",
			"npm:w/package.json":            "npm default missing >w/package-lock.json ?package_manager_assumed",
			"npm:w/x/package.json":          "npm default indeterminate >w/x/package-lock.json ?ancestor_workspace_uninspected,package_manager_assumed",
			"npm:m/packages/a/package.json": "npm default indeterminate >m/packages/a/package-lock.json ?monorepo_tool_unevaluated,package_manager_assumed",
		}},
		{"rush", map[string]string{
			"rush.json":                                      "// comment\n{\"pnpmVersion\":\"9.0.0\",\"projects\":[{\"projectFolder\":\"apps/a\"},{\"projectFolder\":\"apps/b\",\"subspaceName\":\"s\"},],}",
			"common/config/rush/subspaces.json":              `{"subspacesEnabled":true,"subspaceNames":["s"]}`,
			"common/config/subspaces/default/pnpm-lock.yaml": "lockfileVersion: '9.0'\n",
			"apps/a/package.json":                            npmDeps, "apps/b/package.json": npmDeps, "apps/c/package.json": npmDeps,
		}, map[string]string{
			"npm:apps/a/package.json": "rush default observed =common/config/subspaces/default/pnpm-lock.yaml",
			"npm:apps/b/package.json": "rush default missing >common/config/subspaces/s/pnpm-lock.yaml",
			"npm:apps/c/package.json": "npm default indeterminate >apps/c/package-lock.json ?monorepo_tool_unevaluated,package_manager_assumed",
		}},
		{"cargo", map[string]string{
			"a/Cargo.toml": cargoDeps, "b/Cargo.toml": "[package]\nname='b'\nversion='0.1.0'\n",
			"c/Cargo.toml": "[workspace]\nmembers=['x']\n", "c/x/Cargo.toml": cargoDeps,
			"d/Cargo.toml": cargoDeps, "d/.cargo/config.toml": "[resolver]\nlockfile-path='x/Cargo.lock'\n",
			"e/Cargo.toml": "[package]\nname='e'\nversion='0.1.0'\n[target.'cfg(unix)'.dependencies]\nlibc='0.2'\n",
			"f/Cargo.toml": cargoDeps, "f/Cargo.lock": "version = 4\n",
		}, map[string]string{
			"cargo:a/Cargo.toml": "cargo default missing >a/Cargo.lock",
			"cargo:b/Cargo.toml": "cargo default not_applicable ?no_declared_dependencies",
			"cargo:c/Cargo.toml": "cargo default missing >c/Cargo.lock",
			"cargo:d/Cargo.toml": "cargo default indeterminate >d/Cargo.lock ?lockfile_location_configured",
			"cargo:e/Cargo.toml": "cargo default missing >e/Cargo.lock",
			"cargo:f/Cargo.toml": "cargo default observed =f/Cargo.lock",
		}},
		{"python", map[string]string{
			"a/pyproject.toml": "[project]\ndependencies=['requests']\n[tool.uv]\n",
			"b/pyproject.toml": "[tool.poetry.dependencies]\npython='^3.12'\nrequests='*'\n",
			"c/pyproject.toml": "[tool.poetry.dependencies]\npython='^3.12'\n",
			"d/pyproject.toml": "[project]\ndependencies=['requests']\n",
			"e/pyproject.toml": "[project]\ndependencies=['requests']\n[tool.pdm.lock]\nformat='pylock'\n",
			"f/pyproject.toml": "[project]\ndependencies=['requests']\n[tool.pixi.workspace]\n", "f/pixi.lock": "version: 6\n",
			"g/pyproject.toml": "[project]\ndependencies=['requests']\n", "g/pylock.dev.toml": "lock-version='1.0'\n",
			"h/pyproject.toml": "[project]\ndynamic=['dependencies']\n[tool.uv]\n",
			"i/pyproject.toml": "[project]\ndependencies=['requests']\n[tool.uv]\n[tool.poetry]\n",
			"j/pyproject.toml": "[project]\ndependencies=['requests']\n[tool.uv]\n", "j/poetry.lock": "\n",
			"k/Pipfile": "[packages]\nrequests='*'\n", "l/Pipfile": "[packages]\n", "m/Pipfile": "[docs]\nsphinx='*'\n",
			"n/requirements.txt": "requests==2.0\n", "o/setup.py": "setup(install_requires=['requests'])\n",
			"p/pyproject.toml": "[tool.black]\n", "p/setup.py": "setup()\n", "q/pyproject.toml": "[tool.black]\n",
			"r/pyproject.toml": "[project]\ndependencies=['requests']\n[tool.rye]\n", "r/requirements.lock": "requests==2.0\n",
			"s/pyproject.toml": "[project]\ndependencies=['requests']\n", "s/uv.lock": "version = 1\n",
		}, map[string]string{
			"python:a/pyproject.toml":   "uv default missing >a/uv.lock",
			"python:b/pyproject.toml":   "poetry default missing >b/poetry.lock",
			"python:c/pyproject.toml":   "poetry default not_applicable ?no_declared_dependencies",
			"python:d/pyproject.toml":   "unknown unknown indeterminate >d/pdm.lock,d/poetry.lock,d/pylock.toml,d/uv.lock ?package_manager_unknown",
			"python:e/pyproject.toml":   "pdm default missing >e/pylock.toml",
			"python:f/pyproject.toml":   "pixi default observed =f/pixi.lock",
			"python:g/pyproject.toml":   "unknown unknown observed =g/pylock.dev.toml",
			"python:h/pyproject.toml":   "uv default indeterminate >h/uv.lock ?dependencies_unknown",
			"python:i/pyproject.toml":   "unknown unknown indeterminate >i/pdm.lock,i/poetry.lock,i/pylock.toml,i/uv.lock ?package_manager_unknown,several_package_managers",
			"python:j/pyproject.toml":   "uv default indeterminate >j/uv.lock ?other_manager_lockfile",
			"python:k/Pipfile":          "pipenv default missing >k/Pipfile.lock",
			"python:l/Pipfile":          "pipenv default not_applicable ?no_declared_dependencies",
			"python:m/Pipfile":          "pipenv default indeterminate >m/Pipfile.lock ?dependencies_unknown",
			"python:n/requirements.txt": "pip none not_applicable ?lockfile_not_supported",
			"python:o/setup.py":         "unknown unknown indeterminate >o/pdm.lock,o/poetry.lock,o/pylock.toml,o/uv.lock ?dependencies_unknown,package_manager_unknown",
			"python:p/pyproject.toml":   "unknown unknown indeterminate >p/pdm.lock,p/poetry.lock,p/pylock.toml,p/uv.lock ?dependencies_unknown,package_manager_unknown",
			"python:q/pyproject.toml":   "unknown unknown not_applicable ?no_declared_dependencies",
			"python:r/pyproject.toml":   "rye default observed =r/requirements.lock",
			"python:s/pyproject.toml":   "uv default observed =s/uv.lock",
		}},
		{"scripting", map[string]string{
			"a/composer.json": `{"require":{"php":">=8","ext-json":"*"}}`, "b/composer.json": `{"require":{"monolog/monolog":"^3"}}`,
			"c/composer.json": `{"require":{"monolog/monolog":"^3"},"config":{"lock":false}}`,
			"d/Gemfile":       "source 'https://rubygems.org'\ngem 'rack'\n", "e/gems.rb": "gem 'rack'\n", "e/gems.locked": "GEM\n",
			"f/Gemfile": "# gem 'rack'\n", "g/Gemfile": "=begin\ngem 'rack'\n=end\n", "h/Gemfile": "gem 'rack'\nlockfile 'other.lock'\n", "i/x.gemspec": "",
			"j/pubspec.yaml": "name: j\ndependencies:\n  http: ^1.0.0\n", "k/pubspec.yaml": "name: k\nresolution: workspace\ndependencies:\n  http: ^1.0.0\n",
			"l/vendor/x/composer.json": `{"require":{"monolog/monolog":"^3"}}`,
		}, map[string]string{
			"composer:a/composer.json":          "composer default not_applicable ?no_declared_dependencies",
			"composer:b/composer.json":          "composer default missing >b/composer.lock",
			"composer:c/composer.json":          "composer default missing >c/composer.lock ?disabled_by_setting",
			"ruby:d/Gemfile":                    "bundler default missing >d/Gemfile.lock",
			"ruby:e/gems.rb":                    "bundler default observed =e/gems.locked",
			"ruby:f/Gemfile":                    "bundler default indeterminate >f/Gemfile.lock ?dependencies_unknown",
			"ruby:g/Gemfile":                    "bundler default indeterminate >g/Gemfile.lock ?dependencies_unknown",
			"ruby:h/Gemfile":                    "bundler default indeterminate >h/Gemfile.lock ?lockfile_location_configured",
			"ruby:i/x.gemspec":                  "rubygems none not_applicable ?lockfile_not_supported",
			"pub:j/pubspec.yaml":                "pub default missing >j/pubspec.lock",
			"pub:k/pubspec.yaml":                "pub default indeterminate >k/pubspec.lock ?ancestor_workspace_uninspected",
			"composer:l/vendor/x/composer.json": "composer default indeterminate >l/vendor/x/composer.lock ?vendored_source",
		}},
		{"angular libraries", map[string]string{
			"package.json": `{"dependencies":{"@angular/core":"19"}}`, "package-lock.json": `{"lockfileVersion":3,"packages":{}}`,
			"angular.json":              `{"projects":{"app":{"root":""},"lib":{"root":"projects/lib"}}}`,
			"projects/lib/package.json": `{"peerDependencies":{"@angular/core":"19"},"dependencies":{"tslib":"2"}}`,
			"functions/package.json":    `{"dependencies":{"express":"4"}}`,
			"bad/angular.json":          "{", "bad/lib/package.json": `{"dependencies":{"tslib":"2"}}`,
		}, map[string]string{
			"npm:package.json":              "npm default observed =package-lock.json",
			"npm:projects/lib/package.json": "npm default indeterminate >projects/lib/package-lock.json ?package_manager_assumed,possible_owner_elsewhere",
			"npm:functions/package.json":    "npm default missing >functions/package-lock.json ?package_manager_assumed",
			"npm:bad/lib/package.json":      "npm default indeterminate >bad/lib/package-lock.json ?package_manager_assumed,possible_owner_elsewhere",
		}},
		{"lockfiles of plugins", map[string]string{
			"settings.gradle": "include 'app'\n", "app/build.gradle": "dependencies { implementation 'a:b' }\n", "versions.lock": "a:b:1.0\n",
			"g/build.gradle": "dependencies { implementation 'a:b' }\n", "g/dependencies.lock": "{}",
			"n/package.json": `{"packageManager":"npm@10.0.0","dependencies":{"a":"1"}}`, "n/sub/other.lock": "",
		}, map[string]string{
			"gradle:settings.gradle": "gradle opt_in indeterminate >app/gradle.lockfile ?locking_not_enabled,unrecognized_lockfile_name",
			"gradle:g/build.gradle":  "gradle opt_in indeterminate >g/gradle.lockfile ?locking_not_enabled,unrecognized_lockfile_name",
			"npm:n/package.json":     "npm default missing >n/package-lock.json",
		}},
		{"unity packages", map[string]string{
			"Packages/manifest.json": `{"dependencies":{"com.unity.ugui":"1.0.0"}}`, "Packages/com.example.tool/package.json": `{"name":"com.example.tool","unity":"2022.3","dependencies":{"com.example.base":"1.0.0"}}`,
			"tool/package.json": `{"dependencies":{"com.unity.mathematics":"1.2.6"}}`, "plain/package.json": `{"name":"com.example.tool","unity":"2022.3"}`,
		}, map[string]string{
			"unity:Packages/manifest.json":               "unity default missing >Packages/packages-lock.json",
			"npm:Packages/com.example.tool/package.json": "npm default indeterminate >Packages/com.example.tool/package-lock.json ?package_manager_assumed,possible_owner_elsewhere",
			"npm:tool/package.json":                      "npm default indeterminate >tool/package-lock.json ?package_manager_assumed,possible_owner_elsewhere",
			"npm:plain/package.json":                     "npm default not_applicable ?no_declared_dependencies",
		}},
		{"byte order mark", map[string]string{
			"a/package.json": "\ufeff{\"packageManager\":\"npm@10.0.0\",\"dependencies\":{\"x\":\"1\"}}", "b/composer.json": "\ufeff{\"require\":{\"a/b\":\"1\"}}",
			"c/Cargo.toml": "\ufeff[package]\nname='c'\nversion='1.0.0'\n[dependencies]\nserde='1'\n", "d/deno.json": "\ufeff{\"imports\":{\"a\":\"jsr:@a/b@1\"}}",
		}, map[string]string{
			"npm:a/package.json": "npm default missing >a/package-lock.json", "composer:b/composer.json": "composer default missing >b/composer.lock",
			"cargo:c/Cargo.toml": "cargo default missing >c/Cargo.lock", "deno:d/deno.json": "deno default missing >d/deno.lock",
		}},
		{"members scanned alone", map[string]string{
			"a/package.json": `{"dependencies":{"b":"workspace:*"}}`, "b/package.json": `{"packageManager":"pnpm@9.0.0","dependencies":{"b":"catalog:"}}`,
			"c/Cargo.toml":     "[package]\nname='c'\nversion.workspace=true\n[dependencies]\nserde='1'\n",
			"d/Cargo.toml":     "[package]\nname='d'\nversion='1.0.0'\n[dependencies]\nserde.workspace=true\n",
			"e/pyproject.toml": "[project]\ndependencies=['x']\n[tool.uv.sources]\nx={workspace=true}\n",
		}, map[string]string{
			"npm:a/package.json":      "npm default indeterminate >a/package-lock.json ?package_manager_assumed,workspace_root_unobserved",
			"pnpm:b/package.json":     "pnpm default indeterminate >b/pnpm-lock.yaml ?workspace_root_unobserved",
			"cargo:c/Cargo.toml":      "cargo default indeterminate >c/Cargo.lock ?workspace_root_unobserved",
			"cargo:d/Cargo.toml":      "cargo default indeterminate >d/Cargo.lock ?workspace_root_unobserved",
			"python:e/pyproject.toml": "uv default indeterminate >e/uv.lock ?workspace_root_unobserved",
		}},
		{"swift", map[string]string{"Package.swift": `let p = Package(name: "s", dependencies: [.package(url: "https://github.com/apple/swift-log", from: "1.0.0")])`}, map[string]string{
			"swift:Package.swift": "swift default missing >Package.resolved",
		}},
		{"swift owned elsewhere", map[string]string{"lib/Package.swift": `// .package(url: "x")`, "App.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved": "{}"}, map[string]string{
			"swift:lib/Package.swift": "swift default indeterminate >lib/Package.resolved ?dependencies_unknown,possible_owner_elsewhere",
		}},
		{"mix", map[string]string{
			"a/mix.exs": `[{:jason, "~> 1.4"}]`, "b/mix.exs": "[]", "b/apps/c/mix.exs": `[lockfile: "../../mix.lock", deps: [{:jason, "~> 1.4"}]]`,
			"d/mix.exs": `[{:local, path: "../a"}]`, "e/mix.exs": `[{:repo, git: "https://example.org/x"}]`, "e/mix.lock": "%{}",
			"f/mix.exs": "# set :lockfile to move it\n[{:jason, \"~> 1.4\"}]\n",
		}, map[string]string{
			"mix:a/mix.exs":        "mix default missing >a/mix.lock",
			"mix:b/mix.exs":        "mix default indeterminate >b/mix.lock ?dependencies_unknown",
			"mix:b/apps/c/mix.exs": "mix default indeterminate >b/apps/c/mix.lock ?ancestor_project,lockfile_location_configured",
			"mix:d/mix.exs":        "mix default indeterminate >d/mix.lock ?dependencies_unknown",
			"mix:e/mix.exs":        "mix default observed =e/mix.lock",
			"mix:f/mix.exs":        "mix default missing >f/mix.lock",
		}},
		{"infrastructure", map[string]string{
			"a/main.tf": "terraform {\n  backend \"s3\" {}\n}\nresource \"aws_s3_bucket\" \"x\" {}\n", "b/main.tf": "resource \"aws_s3_bucket\" \"x\" {}\n",
			"c/main.tofu": "cloud {\n}\nprovider \"aws\" {}\n", "c/.terraform.lock.hcl": "",
			"d/main.tf":    "terraform {\n  backend \"s3\" {}\n}\nresource \"terraform_data\" \"x\" {}\n",
			"e/Chart.yaml": "apiVersion: v2\nname: e\ndependencies:\n- name: redis\n", "f/Chart.yaml": "apiVersion: v2\nname: f\n",
			"g/Chart.yaml": "apiVersion: v1\nname: g\n", "g/requirements.yaml": "dependencies:\n- name: redis\n",
			"h/Chart.yaml": "apiVersion: v1\nname: h\n", "h/requirements.yaml": "dependencies:\n- name: redis\n", "h/requirements.lock": "dependencies: []\n",
			"i/dbt_project.yml": "name: i\n", "i/packages.yml": "packages:\n- package: dbt-labs/dbt_utils\n", "j/dbt_project.yml": "name: j\n",
		}, map[string]string{
			"terraform:a/main.tf":   "terraform default missing >a/.terraform.lock.hcl",
			"terraform:b/main.tf":   "terraform default indeterminate >b/.terraform.lock.hcl ?root_module_unconfirmed",
			"terraform:c/main.tofu": "terraform default observed =c/.terraform.lock.hcl",
			"terraform:d/main.tf":   "terraform default indeterminate >d/.terraform.lock.hcl ?dependencies_unknown",
			"helm:e/Chart.yaml":     "helm default missing >e/Chart.lock",
			"helm:f/Chart.yaml":     "helm default not_applicable ?no_declared_dependencies",
			"helm:g/Chart.yaml":     "helm default missing >g/requirements.lock",
			"helm:h/Chart.yaml":     "helm default observed =h/requirements.lock",
			"dbt:i/dbt_project.yml": "dbt default missing >i/package-lock.yml",
			"dbt:j/dbt_project.yml": "dbt default not_applicable ?no_declared_dependencies",
		}},
		{"gradle", map[string]string{
			"a/settings.gradle": "include 'x', 'y'\n", "a/x/build.gradle": gradleDeps, "a/x/gradle.lockfile": "empty=\n", "a/y/build.gradle": gradleDeps,
			"b/build.gradle": gradleDeps + "dependencyLocking { lockAllConfigurations() }\n",
			"c/build.gradle": gradleDeps, "d/build.gradle": gradleDeps + "apply from: 'x.gradle'\n",
			"e/build.gradle": gradleDeps + "dependencyLocking { lockFile = file('x.lockfile') }\n",
			"f/build.gradle": gradleDeps + "// dependencyLocking { }\n", "g/build.gradle": gradleDeps, "g/gradle/dependency-locks/compileClasspath.lockfile": "",
			"h/build.gradle": gradleDeps, "h/buildscript-gradle.lockfile": "", "i/build.gradle": "",
		}, map[string]string{
			"gradle:a/settings.gradle": "gradle opt_in observed =a/x/gradle.lockfile >a/y/gradle.lockfile ?members_without_lockfile",
			"gradle:b/build.gradle":    "gradle opt_in missing >b/gradle.lockfile ?locking_enabled",
			"gradle:c/build.gradle":    "gradle opt_in missing >c/gradle.lockfile ?locking_not_enabled",
			"gradle:d/build.gradle":    "gradle opt_in indeterminate >d/gradle.lockfile ?build_logic_uninspected,locking_not_enabled",
			"gradle:e/build.gradle":    "gradle opt_in indeterminate >e/gradle.lockfile ?lockfile_location_configured,locking_not_enabled",
			"gradle:f/build.gradle":    "gradle opt_in missing >f/gradle.lockfile ?locking_not_enabled",
			"gradle:g/build.gradle":    "gradle opt_in observed =g/gradle/dependency-locks/compileClasspath.lockfile",
			"gradle:h/build.gradle":    "gradle opt_in missing >h/gradle.lockfile ?locking_not_enabled",
			"gradle:i/build.gradle":    "gradle opt_in indeterminate >i/gradle.lockfile ?dependencies_unknown,locking_not_enabled",
		}},
		{"nuget", map[string]string{
			"a/A.csproj": `<Project><ItemGroup><PackageReference Include="X" Version="1.0.0" /></ItemGroup></Project>`,
			"b/B.csproj": `<Project><PropertyGroup><RestorePackagesWithLockFile>true</RestorePackagesWithLockFile></PropertyGroup><ItemGroup><PackageReference Include="X" Version="1.0.0" /></ItemGroup></Project>`,
			"c/C.csproj": `<Project><PropertyGroup><NuGetLockFilePath>x.json</NuGetLockFilePath></PropertyGroup><ItemGroup><PackageReference Include="X" Version="1.0.0" /></ItemGroup></Project>`,
			"d/D.csproj": `<Project><!-- <PackageReference Include="X" /> --></Project>`,
			"e/E.csproj": `<Project/>`, "e/packages.config": `<packages><package id="X" version="1.0.0" /></packages>`,
			"g/G.csproj": "\ufeff<Project><!-- NuGetLockFilePath is not set --><ItemGroup><!-- a --><PackageReference Include=\"X\" Version=\"1.0.0\" /></ItemGroup></Project>",
			"h/H.csproj": `<Project><!-- <PackageReference Include="X" /> <!-- --><A/><!-- <PackageReference Include="X" /></Project>`,
			"i/I.csproj": `<Project><PropertyGroup><A><![CDATA[<!-- ]]></A></PropertyGroup><ItemGroup><PackageReference Include="X" Version="1.0.0" /></ItemGroup><!-- --></Project>`,
			"f/F.csproj": `<Project/>`, "f/packages.lock.json": `{"version":1,"dependencies":{}}`,
		}, map[string]string{
			"nuget:a/A.csproj": "nuget opt_in missing >a/packages.lock.json ?locking_not_enabled",
			"nuget:b/B.csproj": "nuget opt_in missing >b/packages.lock.json ?locking_enabled",
			"nuget:c/C.csproj": "nuget opt_in indeterminate >c/x.json ?lockfile_location_configured,locking_not_enabled",
			"nuget:d/D.csproj": "nuget opt_in not_applicable ?no_declared_dependencies",
			"nuget:e/E.csproj": "nuget none not_applicable ?lockfile_not_supported,packages_config_lists_versions",
			"nuget:g/G.csproj": "nuget opt_in missing >g/packages.lock.json ?locking_not_enabled",
			"nuget:h/H.csproj": "nuget opt_in indeterminate >h/packages.lock.json ?dependencies_unknown,lockfile_settings_unresolved,locking_unresolved",
			"nuget:i/I.csproj": "nuget opt_in missing >i/packages.lock.json ?locking_not_enabled",
			// H could not be parsed, so it could name any lockfile.
			"nuget:f/F.csproj": "nuget opt_in observed =f/packages.lock.json ?lockfile_association_unresolved",
		}},
		{"without lockfiles", map[string]string{"a/go.mod": "module example.org/a\n", "a/go.sum": "", "b/build.sbt": "", "c/flyway.conf": ""}, map[string]string{
			"go:a/go.mod": "go none not_applicable ?lockfile_not_supported", "sbt:b/build.sbt": "sbt none not_applicable ?lockfile_not_supported", "flyway:c/flyway.conf": "none",
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := lockUnits(t, test.files, AdapterLimits{})
			if !r.InventoryComplete {
				t.Fatal("incomplete inventory")
			}
			for _, u := range r.Units {
				if got := lockSummary(u.Lockfile); got != test.want[u.ID] {
					t.Errorf("%s\n got %s\nwant %s", u.ID, got, test.want[u.ID])
				}
				delete(test.want, u.ID)
			}
			for id := range test.want {
				t.Errorf("no unit %s", id)
			}
			validateLockDocument(t, r)
		})
	}
}

// validateLockDocument applies the strict reader to a generated inventory.
func validateLockDocument(t *testing.T, r *Fragment) {
	t.Helper()
	d := mapdoc.Document{SchemaVersion: mapdoc.SchemaVersion, Kind: "map", Status: "partial", ResolutionUnits: r}
	d.Source.Mode = "directory"
	if err := mapdoc.Validate(d); err != nil && strings.Contains(err.Error(), "resolution units") {
		t.Error(err)
	}
}

func TestLockfileLimitsNeverProveAbsence(t *testing.T) {
	files := map[string]string{
		"a/package.json": npmDeps, "b/Cargo.toml": cargoDeps, "c/shard.yml": "name: c\n", "d/composer.json": "{}", "e/build.gradle": gradleDeps,
		"f/Chart.yaml": "apiVersion: v1\n", "f/requirements.yaml": "dependencies:\n- name: x\n", "g/go.mod": "module example.org/g\n",
	}
	for name, limits := range map[string]AdapterLimits{
		"incomplete source": {SourceIncomplete: true},
		"omitted groups":    {Omitted: map[string]string{"node": "z", "cargo": "z", "catalog": "z", "composer": "z", "gradle": "z", "python": "z"}},
		"work":              {Work: 1},
	} {
		t.Run(name, func(t *testing.T) {
			r := lockUnits(t, files, limits)
			for _, u := range r.Units {
				limited := slices.Contains(u.ReasonCodes, "inventory_incomplete")
				if name == "omitted groups" && u.Ecosystem == "helm" {
					// The chart itself is complete. Only the group that holds
					// requirements.lock is not.
					limited = true
				}
				if name != "work" && !limited && u.Ecosystem != "go" {
					t.Errorf("%s was not qualified", u.ID)
				}
				if l := u.Lockfile; limited && l != nil && l.Support != "none" && l.State != "indeterminate" {
					t.Errorf("%s: %s", u.ID, lockSummary(l))
				}
			}
			validateLockDocument(t, r)
		})
	}
}

func TestLockfileOrderIndependence(t *testing.T) {
	contents := map[string]string{"a/package.json": npmDeps, "b/pixi.toml": "[dependencies]\npython='*'\n", "b/pyproject.toml": "[tool.uv]\n", "b/pixi.lock": "", "c/terragrunt.hcl": "", "c/.terraform.lock.hcl": ""}
	files := adapterFiles(contents)
	encode := func() string {
		r := &Fragment{Version: Version, RuleSet: RuleSet, Units: []Unit{}, Unassigned: []Unassigned{}, InventoryComplete: true}
		Extend(r, slices.Clone(files), nil, AdapterLimits{})
		out, _ := json.Marshal(r)
		return string(out)
	}
	want := encode()
	for range 20 {
		slices.Reverse(files)
		if got := encode(); got != want {
			t.Fatalf("order changed the result\n%s\n%s", want, got)
		}
	}
}

// Each catalog entry must recognize its own manifest and lockfile names.
func TestCatalogEntriesReachUnits(t *testing.T) {
	for _, m := range ecosystems.Managers {
		if m.Dedicated {
			continue
		}
		t.Run(m.ID, func(t *testing.T) {
			sample := strings.NewReplacer("*", "sample").Replace(m.Manifests[0])
			manifest := "project/" + sample
			contents := map[string]string{manifest: catalogSample(m.ID)}
			if group := AdapterGroup(manifest); group != "catalog" && group != ambiguousGroup || m.Ambiguous() != (group == ambiguousGroup) || !AdapterManifest(manifest) || IsAdapterLock(manifest) {
				t.Fatalf("%s is not a catalog manifest", manifest)
			}
			r := lockUnits(t, contents, AdapterLimits{})
			if len(r.Units) != 1 || r.Units[0].ID != m.ID+":"+manifest || len(r.Unassigned) != 0 {
				t.Fatalf("units %+v unassigned %+v", r.Units, r.Unassigned)
			}
			l := r.Units[0].Lockfile
			want := "missing"
			if m.Support == ecosystems.None {
				want = "not_applicable"
			} else if m.ID == "terragrunt" {
				want = "indeterminate"
			}
			if l.State != want || l.Manager != m.ID {
				t.Errorf("without lockfile: %s", lockSummary(l))
			}
			validateLockDocument(t, r)
			for _, lock := range m.Locks {
				target := strings.NewReplacer("*", "1.11", "#", "12").Replace(ecosystems.LockPath(lock, manifest))
				if !IsAdapterLock(target) {
					t.Errorf("%s is not selected as a lockfile", target)
				}
				contents[target] = "{}"
				r := lockUnits(t, contents, AdapterLimits{})
				if len(r.Units) != 1 || len(r.Unassigned) != 0 {
					t.Fatalf("%s: units %+v unassigned %+v", target, r.Units, r.Unassigned)
				}
				if l := r.Units[0].Lockfile; !lock.Partial && !slices.Contains(l.Paths, target) {
					t.Errorf("%s: %s", target, lockSummary(l))
				}
				validateLockDocument(t, r)
				// The same file as a link.
				files := adapterFiles(contents)
				for i := range files {
					if files[i].Path == target {
						files[i].Data, files[i].SHA256, files[i].Status = nil, "", "nonregular"
					}
				}
				linked := &Fragment{Version: Version, RuleSet: RuleSet, Units: []Unit{}, Unassigned: []Unassigned{}, InventoryComplete: true}
				Extend(linked, files, nil, AdapterLimits{})
				validateLockDocument(t, linked)
				if l := linked.Units[0].Lockfile; len(l.Paths) != 0 || l.State == "missing" && !lock.Partial {
					t.Errorf("link %s: %s", target, lockSummary(l))
				}
				delete(contents, target)
			}
		})
	}
}

func TestProgramFactReadsPastComments(t *testing.T) {
	rebar, bazel, lake := ecosystems.ByID("rebar"), ecosystems.ByID("bazel"), ecosystems.ByID("lake")
	for _, test := range []struct {
		manager *ecosystems.Manager
		name    string
		text    string
		want    dependencyFact
	}{
		{rebar, "rebar.config", "{deps, [\n  %% first\n  {cowlib, \"2\"}\n]}.", dependenciesDeclared},
		{rebar, "rebar.config", "{deps, [\n  %% {cowlib, \"2\"}\n]}.", dependenciesUnknown},
		{rebar, "rebar.config", "%% {deps, [\n{erl_opts, [debug_info]}.", dependenciesUnknown},
		{bazel, "MODULE.bazel", "\"\"\"Build file.\n\"\"\"\nbazel_dep(name = \"a\")", dependenciesDeclared},
		{bazel, "MODULE.bazel", "\"\"\"\nbazel_dep(name = \"a\")\n\"\"\"\n", dependenciesUnknown},
		{bazel, "MODULE.bazel", "\"\"\"a \\\"\"\"\nbazel_dep(name = \"a\")\n\"\"\"\n", dependenciesUnknown},
		{bazel, "MODULE.bazel", "x = \"\"\"\nbazel_dep(name = \"a\")\n\"\"\"\n", dependenciesUnknown},
		{bazel, "MODULE.bazel", "\"\"\"never closed\nbazel_dep(name = \"a\")", dependenciesUnknown},
		{lake, "lakefile.lean", "/-\nCopyright\n-/\nimport Lake\n/-! docs -/\nrequire std from git \"x\"", dependenciesDeclared},
		{lake, "lakefile.lean", "/- /- -/\nrequire std from git \"x\"\n-/", dependenciesUnknown},
	} {
		if got := readCatalog(test.manager, test.name, []byte(test.text)).needs; got != test.want {
			t.Errorf("%s: %d, want %d", test.text, got, test.want)
		}
	}
}

func catalogSample(id string) string {
	switch id {
	case "deno":
		return `{"imports":{"@std/assert":"jsr:@std/assert@1"}}`
	case "bower", "haxelib", "vcpkg", "unity", "elm":
		return `{"dependencies":{"a":"1.0.0"}}`
	case "meteor":
		return "meteor-base@1.5.1\n"
	case "spack":
		return "spack:\n  specs:\n  - zlib\n"
	case "swipl":
		return "name(a).\nversion('1.0.0').\nrequires(b).\n"
	case "ivy":
		return `<ivy-module><dependencies><dependency org="a" name="b" rev="1"/></dependencies></ivy-module>`
	case "leiningen":
		return `(defproject a "1" :dependencies [[org.clojure/clojure "1.11.1"]])`
	case "clojure-deps":
		return `{:deps {org.clojure/clojure {:mvn/version "1.11.1"}}}`
	case "bazel":
		return `bazel_dep(name = "rules_go", version = "0.50.1")`
	case "bazel-workspace":
		return "http_archive(\n"
	case "paket":
		return "source https://api.nuget.org/v3/index.json\nnuget FSharp.Core\n"
	case "conan":
		return "[requires]\nzlib/1.3.1\n"
	case "conda":
		return "dependencies:\n- numpy\n"
	case "pixi", "gleam":
		return "[dependencies]\na = '*'\n"
	case "nix":
		return "{\n  inputs.nixpkgs.url = \"github:NixOS/nixpkgs\";\n}\n"
	case "cocoapods":
		return "pod 'Alamofire'\n"
	case "carthage":
		return "github \"Alamofire/Alamofire\"\n"
	case "r":
		return "Package: a\nImports: dplyr\n"
	case "julia":
		return "[deps]\nExample = '7876af07-990d-54b4-ab0e-23690620f79a'\n"
	case "cabal":
		return "library\n  build-depends: base\n"
	case "stack":
		return "resolver: lts-22.0\n"
	case "rebar":
		return "{deps, [{cowboy, \"2.10.0\"}]}.\n"
	case "opam":
		return "opam-version: \"2.0\"\ndepends: [\"dune\"]\n"
	case "lake":
		return "[[require]]\nname = 'mathlib'\n"
	case "zig":
		return ".{ .dependencies = .{} }"
	case "nimble":
		return "requires \"nim >= 2.0.0\", \"chronos\"\n"
	case "shards":
		return "dependencies:\n  kemal:\n    github: kemalcr/kemal\n"
	case "dub":
		return `{"dependencies":{"vibe-d":"~>0.9"}}`
	case "luarocks":
		return "dependencies = { \"lua >= 5.1\", \"lpeg\" }\n"
	case "cpan":
		return "requires 'Mojolicious';\n"
	case "dep":
		return "[[constraint]]\nname = 'github.com/a/b'\n"
	case "glide":
		return "import:\n- package: github.com/a/b\n"
	case "godep":
		return `{"Deps":[{"ImportPath":"github.com/a/b"}]}`
	case "buf":
		return "version: v2\ndeps:\n- buf.build/a/b\n"
	case "jsonnet-bundler":
		return `{"dependencies":[{"source":{"git":{"remote":"https://example.org/a.git"}},"version":"main"}]}`
	case "devbox":
		return `{"packages":["go@latest"]}`
	case "mise":
		return "[tools]\ngo = '1.26'\n"
	case "apm":
		return "dependencies:\n  apm:\n  - a/b\n"
	case "terragrunt":
		return "terraform {\n  source = \"tfr:///a/b/c?version=1.0.0\"\n}\n"
	case "helmfile":
		return "repositories:\n- name: a\n  url: https://example.org/charts\nreleases:\n- name: b\n  chart: a/b\n"
	case "vendir":
		return "directories:\n- path: vendor\n  contents:\n  - path: a\n    git:\n      url: https://example.org/a.git\n"
	case "ansible":
		return "collections:\n- name: a.b\n"
	case "puppet":
		return "mod 'puppetlabs/stdlib', '9.0.0'\n"
	}
	return ""
}

// A file that decides the lockfile of a unit is one of its inputs.
func TestLockfileDecisionsAreInputs(t *testing.T) {
	sdk := `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework>%s</PropertyGroup><ItemGroup>%s</ItemGroup></Project>`
	lock := `{"version":1,"dependencies":{"net8.0":{}}}`
	r := lockUnits(t, map[string]string{
		"rush.json":                         `{"pnpmVersion":"9.0.0","projects":[{"projectFolder":"apps/a"}]}`,
		"common/config/rush/subspaces.json": `{"subspacesEnabled":true}`,
		"apps/a/package.json":               `{"dependencies":{"x":"1.0.0"}}`,
		"app/App.csproj":                    fmt.Sprintf(sdk, "", `<ProjectReference Include="../lib/Lib.csproj" /><ProjectReference Include="../usual/Usual.csproj" />`),
		"lib/Lib.csproj":                    fmt.Sprintf(sdk, "<NuGetLockFilePath>custom.lock.json</NuGetLockFilePath>", `<PackageReference Include="X" Version="1.0.0" />`),
		"lib/custom.lock.json":              lock,
		"usual/Usual.csproj":                fmt.Sprintf(sdk, "", `<PackageReference Include="X" Version="1.0.0" />`),
		"usual/packages.lock.json":          lock,
	}, AdapterLimits{})
	validateLockDocument(t, r)
	want := map[string][]string{
		"npm:apps/a/package.json": {"rush.json", "common/config/rush/subspaces.json"},
		"nuget:app/App.csproj":    {"lib/custom.lock.json", "usual/packages.lock.json"},
		"nuget:lib/Lib.csproj":    {"lib/custom.lock.json"},
	}
	for _, u := range r.Units {
		for _, name := range want[u.ID] {
			if !slices.ContainsFunc(u.Inputs, func(in Input) bool { return in.Path == name }) {
				t.Errorf("%s does not list %s", u.ID, name)
			}
		}
		if u.ID == "nuget:app/App.csproj" && len(u.Lockfile.Paths) != 0 {
			t.Errorf("the lockfile of a referenced project counts for its consumer: %v", u.Lockfile.Paths)
		}
		delete(want, u.ID)
	}
	if len(want) != 0 {
		t.Errorf("no unit for %v", want)
	}
}
