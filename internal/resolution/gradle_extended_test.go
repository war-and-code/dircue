package resolution

import (
	"slices"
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
