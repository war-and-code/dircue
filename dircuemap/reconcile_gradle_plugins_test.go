package dircuemap_test

import (
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func TestReconcileGradleCoreJVMPlugins(t *testing.T) {
	for _, tc := range []struct {
		name, suffix, plugins string
		match                 bool
	}{
		{"no_plugins", "", "", true},
		{"groovy", "", "plugins { id 'java' }", true},
		{"groovy_mixed_literals", "", "plugins { id('java-library'); id 'war'\n id 'application' }", true},
		{"kotlin", ".kts", "plugins { java; `java-library`\n application; war; groovy; scala }", true},
		{"kotlin_explicit", ".kts", `plugins { id("java-library"); id("scala") }`, true},
		{"apply_groovy", "", "apply plugin: 'java'\napply(plugin: 'groovy')", true},
		{"apply_kotlin", ".kts", `apply(plugin = "java")`, true},
		{"mixed", "", "plugins { id 'java'; id 'org.springframework.boot' }", false},
		{"kotlin_external", ".kts", `plugins { java; kotlin("jvm") }`, false},
		{"kotlin_convention", ".kts", "plugins { `java-library`; `java-conventions` }", false},
		{"dynamic", "", "plugins { id pluginName }", false},
		{"computed", "", "plugins { id 'java' + '-other' }", false},
		{"versioned", ".kts", `plugins { id("java") version "1" }`, false},
		{"interpolated", ".kts", `plugins { id("$name") }`, false},
		{"conditional", "", "if (ready)\napply plugin: 'java'", false},
		{"conditional_block", "", "if (ready) { apply plugin: 'java' }", false},
		{"mixed_apply", "", "plugins { id 'java' }\napply plugin: 'idea'", false},
		{"script", "", "apply from: 'java'", false},
		{"apply_continuation", ".kts", "apply(plugin = \"java\")\n .also { configure() }", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			member := "build.gradle" + tc.suffix
			s := saveFixture(t, map[string]string{
				"settings.gradle" + tc.suffix: `rootProject.name = "app"`,
				member:                        tc.plugins + "\ndependencies { implementation(\"org.example:lib:1\") }",
			}, snapshotOptions())
			report := cyclone(lib, "")
			b := bind(s, report, member)
			b.Scope = "runtime"
			out := reconcile(t, s, []dircuemap.ReportAttachment{report}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{b}})
			rows := out.Reports[0].Comparisons
			if len(rows) != 1 || (tc.match && rows[0].Status != "supported_match") || (!tc.match && (rows[0].Status != "indeterminate" || rows[0].Reason != "unevaluated_resolution_conditions")) {
				t.Fatalf("want match=%v, got %+v", tc.match, rows)
			}
		})
	}
}

func TestReconcileGradleSettingsPlugins(t *testing.T) {
	for _, tc := range []struct{ name, settings, reason string }{
		{"plain", "", ""},
		{"repositories", "dependencyResolutionManagement { repositories { mavenCentral() } }", ""},
		{"settings_plugin", `plugins { id("org.example.conventions") version "2" }`, "unevaluated_resolution_conditions"},
		{"settings_script", `apply(from = "conventions.gradle.kts")`, "unevaluated_resolution_conditions"},
		{"composite", `includeBuild("other")`, "unevaluated_resolution_conditions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const member = "app/build.gradle.kts"
			s := saveFixture(t, map[string]string{
				"settings.gradle.kts": tc.settings + "\ninclude(\"app\")",
				member:                "plugins { java }\ndependencies { implementation(\"org.example:lib:1\") }",
			}, snapshotOptions())
			a := cyclone(lib, "")
			out := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, member)}})
			rows := out.Reports[0].Comparisons
			if len(rows) != 1 || rows[0].Reason != tc.reason || (rows[0].Status == "supported_match") != (tc.reason == "") {
				t.Fatalf("unexpected settings effect: %+v", rows)
			}
		})
	}
}
