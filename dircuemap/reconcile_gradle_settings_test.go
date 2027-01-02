package dircuemap_test

import (
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func TestReconcileGradleSettingsCatalog(t *testing.T) {
	const catalog = `[versions]
foo = "1.0.0"
[libraries]
foo = { module = "com.example:foo", version.ref = "foo" }
`
	report := cyclone(`{"type":"library","name":"foo","purl":"pkg:maven/com.example/foo@1.0.0"}`, "")
	for _, tc := range []struct {
		name, suffix, settings string
		comparable             bool
	}{
		{"plain", "", "", true},
		{"repositories", ".kts", `dependencyResolutionManagement {
    repositories { mavenCentral(); maven { url = uri("https://example.org") } }
    // versionCatalogs { ... }
}`, true},
		{"repositories_mode", ".kts", `dependencyResolutionManagement {
    repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS)
    repositories { mavenCentral() }
}`, true},
		{"start_parameter", ".kts", `buildCache { local { isEnabled = !gradle.startParameter.isOffline } }`, true},
		{"root_project_rule", "", `gradle.rootProject { configurations.all { resolutionStrategy.force 'com.example:foo:2.0.0' } }`, false},
		{"catalog", "", `dependencyResolutionManagement { versionCatalogs { libs { version('foo', '2.0.0') } } }`, false},
		{"conditional", ".kts", `if (useCustomVersions) { configureCatalog() }`, false},
		{"interpolated", "", `configureCatalog("$branch")`, false},
		{"additional_directive", ".kts", `dependencyResolutionManagement {
    repositories { mavenCentral() }
    defaultLibrariesExtensionName.set("other")
}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			member := "app/build.gradle" + tc.suffix
			build := "plugins { id 'java' }\ndependencies { implementation libs.foo }"
			if tc.suffix != "" {
				build = "plugins { java }\ndependencies { implementation(libs.foo) }"
			}
			s := saveFixture(t, map[string]string{
				"settings.gradle" + tc.suffix: tc.settings + "\ninclude(\"app\")",
				"gradle/libs.versions.toml":   catalog,
				member:                        build,
			}, snapshotOptions())
			out := reconcile(t, s, []dircuemap.ReportAttachment{report}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, report, member)}})
			rows := out.Reports[0].Comparisons
			wantStatus, wantReason := "indeterminate", "unevaluated_resolution_conditions"
			if tc.comparable {
				wantStatus, wantReason = "supported_match", ""
			}
			if len(rows) != 1 || rows[0].Status != wantStatus || rows[0].Reason != wantReason {
				t.Fatalf("want %s (%s), got %+v", wantStatus, wantReason, rows)
			}
		})
	}
}
