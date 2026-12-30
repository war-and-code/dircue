package resolution

import (
	"slices"
	"strings"
	"testing"
)

func TestGradleSharedBuildLogicAndComposite(t *testing.T) {
	files := []AdapterFile{gradleFile("settings.gradle.kts", `includeBuild("other")
dependencyResolutionManagement { versionCatalogs { create("libs") { from(files("catalogs/custom.toml")) } } }
`), gradleFile("build.gradle.kts", ""), gradleFile("buildSrc/build.gradle.kts", ""), gradleFile("buildSrc/gradle.properties", ""), gradleFile("buildSrc/gradle/libs.versions.toml", ""), gradleFile("other/settings.gradle.kts", ""), gradleFile("other/build.gradle.kts", ""), gradleFile("catalogs/custom.toml", "[versions]\na=\"1\"")}
	units, _ := Gradle(files)
	var root *Unit
	for i := range units {
		if units[i].ID == "gradle:settings.gradle.kts" {
			root = &units[i]
		}
	}
	if root == nil {
		t.Fatal(units)
	}
	for _, want := range []string{"buildSrc/build.gradle.kts", "buildSrc/gradle.properties", "buildSrc/gradle/libs.versions.toml", "other/settings.gradle.kts", "other/build.gradle.kts", "catalogs/custom.toml"} {
		if !slices.ContainsFunc(root.Inputs, func(i Input) bool { return i.Path == want }) {
			t.Errorf("missing %s: %+v", want, root.Inputs)
		}
	}
	if root.Fingerprint.Status != "partial" {
		t.Fatal("dynamic settings should remain partial")
	}
}

func TestGradleBuildSrcCustomCatalogInput(t *testing.T) {
	files := []AdapterFile{gradleFile("settings.gradle.kts", ""), gradleFile("build.gradle.kts", ""), gradleFile("buildSrc/settings.gradle.kts", `dependencyResolutionManagement { versionCatalogs { create("corp") { from(files("catalogs/custom.toml")) } } }`), gradleFile("buildSrc/catalogs/custom.toml", "[versions]\nx='1'\n")}
	units, _ := Gradle(files)
	for _, u := range units {
		if u.ID == "gradle:settings.gradle.kts" {
			if !slices.ContainsFunc(u.Inputs, func(i Input) bool {
				return i.Path == "buildSrc/catalogs/custom.toml" && slices.Contains(i.Roles, "version-catalog")
			}) {
				t.Fatalf("missing buildSrc custom catalog: %+v", u.Inputs)
			}
			return
		}
	}
	t.Fatal("missing root unit")
}

func TestGradlePluginCompositeAndBuildSrcOwnership(t *testing.T) {
	files := []AdapterFile{gradleFile("settings.gradle.kts", `pluginManagement { includeBuild("build-logic") }`), gradleFile("build.gradle.kts", ""), gradleFile("buildSrc/settings.gradle.kts", ""), gradleFile("buildSrc/build.gradle.kts", ""), gradleFile("build-logic/settings.gradle.kts", "")}
	units, _ := Gradle(files)
	for _, u := range units {
		if strings.HasPrefix(u.ID, "gradle:buildSrc/") {
			t.Fatalf("duplicate buildSrc unit: %+v", u)
		}
		if u.ID == "gradle:settings.gradle.kts" {
			if !slices.ContainsFunc(u.Relationships, func(r Relationship) bool {
				return r.Kind == "gradle-composite" && r.To == "build-logic/settings.gradle.kts"
			}) {
				t.Fatalf("plugin composite missing: %+v", u)
			}
			if !slices.ContainsFunc(u.Inputs, func(i Input) bool { return i.Path == "buildSrc/build.gradle.kts" }) {
				t.Fatalf("buildSrc input missing: %+v", u)
			}
		}
	}
}

func TestGradleGroovyCatalogSpaceSyntax(t *testing.T) {
	settings := `dependencyResolutionManagement { versionCatalogs { corp { from files("custom/deps.toml") } } }`
	units, _ := Gradle([]AdapterFile{gradleFile("settings.gradle", settings), gradleFile("custom/deps.toml", "[versions]\na='1'\n")})
	if len(units) != 1 || !slices.ContainsFunc(units[0].Inputs, func(in Input) bool {
		return in.Path == "custom/deps.toml" && slices.Contains(in.Roles, "version-catalog")
	}) {
		t.Fatalf("catalog absent: %+v", units)
	}
	if units[0].Fingerprint.Status != "partial" {
		t.Fatalf("settings logic should remain partial: %+v", units[0])
	}
}

func TestBuildSrcNestedProjectsAndCompositeInputs(t *testing.T) {
	files := []AdapterFile{
		gradleFile("settings.gradle.kts", ""),
		gradleFile("buildSrc/settings.gradle.kts", "include(\":mod\")\nincludeBuild(\"logic\")\n"),
		gradleFile("buildSrc/build.gradle.kts", ""),
		gradleFile("buildSrc/mod/build.gradle.kts", ""),
		gradleFile("buildSrc/logic/settings.gradle.kts", `dependencyResolutionManagement { versionCatalogs { create("corp") { from(files("catalog/custom.toml")) } } }`),
		gradleFile("buildSrc/logic/build.gradle.kts", ""),
		gradleFile("buildSrc/logic/catalog/custom.toml", "[versions]\na='1'\n"),
	}
	units, _ := Gradle(files)
	var root, composite *Unit
	for i := range units {
		switch units[i].ID {
		case "gradle:settings.gradle.kts":
			root = &units[i]
		case "gradle:buildSrc/logic/settings.gradle.kts":
			composite = &units[i]
		case "gradle:buildSrc/settings.gradle.kts", "gradle:buildSrc/mod/build.gradle.kts":
			t.Fatalf("duplicate implicit buildSrc unit: %+v", units[i])
		}
	}
	if root == nil || composite == nil {
		t.Fatalf("root or independent composite missing: %+v", units)
	}
	for _, want := range []string{"buildSrc/mod/build.gradle.kts", "buildSrc/logic/settings.gradle.kts", "buildSrc/logic/build.gradle.kts", "buildSrc/logic/catalog/custom.toml"} {
		if !slices.ContainsFunc(root.Inputs, func(in Input) bool { return in.Path == want }) {
			t.Errorf("root missing %s: %+v", want, root.Inputs)
		}
	}
	if !slices.ContainsFunc(composite.Inputs, func(in Input) bool { return in.Path == "buildSrc/logic/catalog/custom.toml" }) {
		t.Fatalf("composite catalog missing: %+v", composite.Inputs)
	}
}

func TestBuildSrcCompositeWithoutSettingsRetainsUnit(t *testing.T) {
	files := []AdapterFile{
		gradleFile("settings.gradle.kts", ""),
		gradleFile("buildSrc/settings.gradle.kts", "includeBuild(\"logic\")\nincludeBuild(\"../external\")\n"),
		gradleFile("buildSrc/logic/build.gradle.kts", ""),
		gradleFile("external/settings.gradle.kts", `dependencyResolutionManagement { versionCatalogs { create("corp") { from(files("catalogs/ext.toml")) } } }`),
		gradleFile("external/catalogs/ext.toml", "[versions]\na='1'\n"),
	}
	units, _ := Gradle(files)
	var root *Unit
	found := false
	for i := range units {
		if units[i].ID == "gradle:settings.gradle.kts" {
			root = &units[i]
		}
		if units[i].ID == "gradle:buildSrc/logic/build.gradle.kts" {
			found = true
		}
	}
	if root == nil || !found {
		t.Fatalf("missing owner or composite: %+v", units)
	}
	for _, want := range []string{"buildSrc/logic/build.gradle.kts", "external/settings.gradle.kts", "external/catalogs/ext.toml"} {
		if !slices.ContainsFunc(root.Inputs, func(in Input) bool { return in.Path == want }) {
			t.Errorf("root missing %s: %+v", want, root.Inputs)
		}
	}
}

func TestGradleCompositeScope(t *testing.T) {
	for _, tc := range []struct {
		settings string
		want     bool
	}{
		{`pluginManagement { includeBuild 'logic' }`, true},
		{`plugins { includeBuild("logic") }`, false},
		{`pluginManagement { other { includeBuild("logic") } }`, false},
		{`pluginManagement { repo.includeBuild("logic") }`, false},
		{`other.pluginManagement { includeBuild("logic") }`, false},
	} {
		units, _ := Gradle([]AdapterFile{gradleFile("settings.gradle", tc.settings), gradleFile("logic/settings.gradle", "")})
		i := slices.IndexFunc(units, func(u Unit) bool { return u.ID == "gradle:settings.gradle" })
		if i < 0 || slices.ContainsFunc(units[i].Relationships, func(r Relationship) bool { return r.Kind == "gradle-composite" }) != tc.want {
			t.Errorf("%s: %+v", tc.settings, units)
		}
	}
}

func TestGradleSettingsVersionLogic(t *testing.T) {
	for _, tc := range []struct {
		settings string
		reason   string
	}{
		{`dependencyResolutionManagement { repositories { maven { name = "}" } }; repositories { google() } }`, ""},
		{`dependencyResolutionManagement { repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS); repositories { google() } }`, ""},
		{`dependencyResolutionManagement { repositoriesMode = RepositoriesMode.PREFER_SETTINGS; repositories { google() } }`, ""},
		{`dependencyResolutionManagement { repositoriesMode.set(pick()) }`, "gradle_build_logic_unresolved"},
		{`dependencyResolutionManagement { repositoriesMode.set(RepositoriesMode.PREFER_SETTINGS).also { change() } }`, "gradle_build_logic_unresolved"},
		{`gradle.rootProject { configurations.all { resolutionStrategy.force("org.a:a:2") } }`, "gradle_build_logic_unresolved"},
		{`gradle.addProjectEvaluationListener(Rules())`, "gradle_build_logic_unresolved"},
		{`install(gradle)`, "gradle_build_logic_unresolved"},
		{`dependencyResolutionManagement { repositories { mavenCentral() }; components { all { change() } } }`, "gradle_build_logic_unresolved"},
		{`dependencyResolutionManagement { repositories { if (ready) google() } }`, "gradle_build_logic_unresolved"},
		{`getDependencyResolutionManagement().getVersionCatalogs().named("libs")`, "gradle_build_logic_unresolved"},
		{`rootProject.buildFileName = "other.gradle.kts"`, "gradle_build_logic_unresolved"},
		{`dependencyResolutionManagement {`, "gradle_build_syntax_unsupported"},
	} {
		units, _ := Gradle([]AdapterFile{gradleFile("settings.gradle.kts", tc.settings), gradleFile("build.gradle.kts", "")})
		if len(units) != 1 {
			t.Fatal(units)
		}
		got := units[0].ReasonCodes
		if tc.reason == "" {
			if !slices.Equal(got, []string{"settings_build_logic_unresolved"}) {
				t.Errorf("repository-only settings qualified versions: %v", got)
			}
		} else if !slices.Contains(got, tc.reason) {
			t.Errorf("settings %q: want %s in %v", tc.settings, tc.reason, got)
		}
	}
}
