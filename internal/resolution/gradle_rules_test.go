package resolution

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/war-and-code/dircue/v2/internal/gradlelexer"
)

// Single quotes are characters in Kotlin, so those scripts are Groovy only.
func gradleTokens(script string) [][]gradlelexer.ScriptToken {
	groovy, _ := gradlelexer.Script([]byte(script), false)
	out := [][]gradlelexer.ScriptToken{groovy}
	if !strings.Contains(script, "'") {
		kotlin, _ := gradlelexer.Script([]byte(script), true)
		out = append(out, kotlin)
	}
	return out
}

// Both lists name whole statements, so each one is also checked in a script
// that has ordinary code around it.
func TestGradleChangesResolution(t *testing.T) {
	for script, want := range map[string]bool{
		"configurations.all { resolutionStrategy { force 'o:a:2' } }":                                                         true,
		"configurations.all { resolutionStrategy.force 'o:a:2' }":                                                             true,
		"configurations.all { resolutionStrategy.force('o:a:2') }":                                                            true,
		"configurations.all {\n resolutionStrategy {\n  cacheChangingModulesFor 0, 'seconds'\n  force 'o:a:2'\n }\n}":         true,
		"configurations.all { resolutionStrategy { failOnVersionConflict(); force('o:a:2') } }":                               true,
		"configurations.all { resolutionStrategy.eachDependency { d -> d.useVersion '2' } }":                                  true,
		"configurations.all { resolutionStrategy.dependencySubstitution { substitute module('o:a') using module('o:b:1') } }": true,
		"configurations.all { exclude group: 'o', module: 'a' }":                                                              true,
		"configurations.all { exclude(group = \"o\", module = \"a\") }":                                                       true,
		"configurations.all { exclude(\"o\", \"a\") }":                                                                        true,
		"configurations.configureEach { exclude(mapOf(\"group\" to \"o\")) }":                                                 true,
		"configurations*.exclude(group: 'o')":                                                                                 true,
		"configurations { runtimeClasspath { exclude group: 'o', module: 'a' } }":                                             true,
		"configurations { runtimeClasspath.exclude group: 'o', module: 'a' }":                                                 true,
		"configurations.implementation.exclude(group: 'o', module: 'a')":                                                      true,
		"configurations['implementation'].exclude(group: 'o', module: 'a')":                                                   true,
		"configurations.named('implementation') { exclude group: 'o' }":                                                       true,
		"configurations.getByName(\"implementation\").exclude(group = \"o\")":                                                 true,
		"getConfigurations().getByName('implementation').dependencies.clear()":                                                true,
		"project.getConfigurations().all { exclude group: 'o' }":                                                              true,
		"configurations.implementation.dependencies.clear()":                                                                  true,
		"configurations.implementation.withDependencies { it.clear() }":                                                       true,
		"configurations.runtimeClasspath.incoming.beforeResolve { }":                                                          true,
		"configurations.all { attributes { attribute(A, B) } }":                                                               true,
		"configurations.all { applyPolicy() }":                                                                                true,
		"configurations.removeIf { it.name == 'x' }":                                                                          true,
		"configurations.runtimeClasspath.extendsFrom = []":                                                                    true,
		"configurations { runtimeClasspath { extendsFrom = [] } }":                                                            true,
		"configurations.runtimeClasspath.extendsFrom -= configurations.implementation":                                        true,
		"configurations.runtimeClasspath.setExtendsFrom([])":                                                                  true,
		"with(configurations.runtimeClasspath) { setExtendsFrom(emptySet()) }":                                                true,
		"val c = configurations.runtimeClasspath.get()\nc.exclude(\"o\", \"a\")":                                              true,
		"dependencyLocking { lockAllConfigurations() }":                                                                       true,
		"def all = configurations\nall.each { it.resolutionStrategy { force 'o:a:2' } }":                                      true,

		"configurations { extra }":                                                                            false,
		"configurations { extra; implementation.extendsFrom extra }":                                          false,
		"configurations { compileOnly { extendsFrom annotationProcessor } }":                                  false,
		"configurations { extra { canBeResolved = true; canBeConsumed = false; description = 'x' } }":         false,
		"val extra by configurations.creating":                                                                false,
		"val extra: Configuration by configurations.creating { isCanBeConsumed = false }":                     false,
		"configurations.create('extra')":                                                                      false,
		"configurations.implementation.get().extendsFrom(extra)":                                              false,
		"configurations.all { resolutionStrategy.cacheChangingModulesFor 0, 'seconds' }":                      false,
		"configurations.all { resolutionStrategy { failOnVersionConflict() } }":                               false,
		"jar { from { configurations.runtimeClasspath.collect { it.isDirectory() ? it : zipTree(it) } } }":    false,
		"jar { from(configurations.runtimeClasspath.get().map { if (it.isDirectory) it else zipTree(it) }) }": false,
		"task copy(type: Copy) { from configurations.runtimeClasspath\ninto 'lib' }":                          false,
		"task run(type: JavaExec) { classpath = configurations.runtimeClasspath + files('x') }":               false,
		"test { exclude '**/Slow*' }":                                                                         false,
		"jar { exclude('META-INF/*.SF', 'META-INF/*.RSA') }":                                                  false,
		"configurations { runtimeClasspath { extendsFrom(extra) } }":                                          false,
		"processResources { exclude('secret.txt') }":                                                          false,
		"dependencies { implementation('o:a:1') { exclude group: 'x', module: 'y' } }":                        false,
		"dependencies { implementation(\"o:a:1\") { exclude(group = \"x\") } }":                               false,
		"println \"configurations.all { exclude group: 'o' }\"":                                               false,
		"// configurations.all { exclude group: 'o' }":                                                        false,
	} {
		for _, body := range []string{script, "plugins { java }\nrepositories { mavenCentral() }\n" + script + "\ndependencies { implementation(\"o:a:1\") }\n"} {
			for i, tokens := range gradleTokens(body) {
				if got := gradleChangesResolution(tokens); got != want {
					t.Errorf("got %v, want %v for (Kotlin %v):\n%s", got, want, i == 1, body)
				}
			}
		}
	}
}

func TestGradleChangesResolutionIsBounded(t *testing.T) {
	const n = 4000 // Close to the lexer's own token limit.
	for name, script := range map[string]string{
		"nested":     strings.Repeat("configurations { a ", n) + strings.Repeat("}", n),
		"chained":    "configurations" + strings.Repeat(".findAll { configurations }", n),
		"siblings":   strings.Repeat("configurations.a\n", n),
		"strategies": "configurations.all { " + strings.Repeat("resolutionStrategy { failOnVersionConflict() }\n", n) + "}",
		"unclosed":   strings.Repeat("configurations { ", n),
		"brackets":   strings.Repeat("configurations[", n),
		"stray":      strings.Repeat("}", n),
	} {
		for _, tokens := range gradleTokens(script) {
			if len(tokens) < n && name != "stray" {
				t.Fatalf("%s: script was rejected before the scan", name)
			}
			start := time.Now()
			gradleChangesResolution(tokens)
			// Quadratic work on this input takes minutes.
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("%s: %d tokens took %v", name, len(tokens), d)
			}
		}
	}
}

func FuzzGradleChangesResolution(f *testing.F) {
	for _, seed := range []string{"configurations.all { exclude group: 'o' }", "configurations*.a?.b!!['c'](", "resolutionStrategy { failOnVersionConflict()", "exclude((([group:", "configurations.", "getConfigurations(", "}{)("} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, script string) {
		if len(script) > 1<<16 {
			return
		}
		for _, tokens := range gradleTokens(script) {
			gradleChangesResolution(tokens)
		}
	})
}

// Only a block without an observation of its own can hide a declaration.
func TestGradleUnreadDeclarations(t *testing.T) {
	for script, want := range map[string]bool{
		"implementation \"o:a:1\"":                                              false,
		"implementation(project(\":lib\"))":                                     false,
		"implementation(\"o:a:1\") { isTransitive = false }":                    false,
		"implementation(\"o:a\") { version { strictly(\"1\") } }":               false,
		"implementation(project(\":lib\")) {\n  exclude(\"x\", \"y\")\n}":       false,
		"implementation(\n  files(\"a.jar\"),\n) { because(\"x\") }":            false,
		"constraints { implementation(\"o:a:1\") { because(\"x\") } }":          false,
		"modules { module(\"o:a\") { replacedBy(\"o:b\") } }":                   false,
		"implementation(group = \"o\", name = \"a\", version = \"1\")":          false,
		"implementation(files(\"a.jar\", \"b.jar\"))":                           false,
		"implementation(projects.core)":                                         false,
		"implementation(libs.a)":                                                false,
		"implementation(\"o:a:$v\")":                                            false,
		"add(\"implementation\", \"o:a:1\")":                                    false,
		"implementation(platform(deps.bom))":                                    false,
		"implementation(\"o:a:1\", \"o:b:1\")":                                  true,
		"implementation(libs.a, libs.b)":                                        true,
		"implementation(libs.bundles.ab)":                                       true,
		"implementation(deps.all)":                                              true,
		"listOf(\"a\").forEach { implementation(\"o:$it:1\") }":                 true,
		"[\"a\"].each { implementation \"o:$it:1\" }":                           true,
		"if (x) { implementation(\"o:a:1\") }":                                  true,
		"constraints { listOf(\"a\").forEach { implementation(\"o:$it:1\") } }": true,
		"implementation(\"o:a:1\")\nlistOf(\"a\").forEach { runtimeOnly(it) }":  true,
		"\"implementation-${variant}\"(\"o:a:1\")":                              true,
	} {
		for _, kotlin := range []bool{false, true} {
			if !kotlin && strings.HasPrefix(script, "\"") || kotlin && strings.HasPrefix(script, "[") {
				continue // Not valid in the other dialect.
			}
			budget := 1 << 20
			name := "build.gradle"
			if kotlin {
				name += ".kts"
			}
			_, reasons := gradleDependencies(name, []byte("dependencies {\n"+script+"\n}\n"), nil, &budget)
			if got := slices.Contains(reasons, "gradle_declaration_unread"); got != want {
				t.Errorf("got %v, want %v (Kotlin %v) for %s: %v", got, want, kotlin, script, reasons)
			}
		}
	}
}

func TestGradleDependencyScanIsBounded(t *testing.T) {
	const n = 2000
	for name, script := range map[string]string{
		"nested":   strings.Repeat("a(\n", n) + strings.Repeat(")", n),
		"unclosed": strings.Repeat("a(\n", n),
		"closures": strings.Repeat("a(b) {\n", n) + strings.Repeat("}\n", n),
	} {
		if _, ok := gradlelexer.Script([]byte("dependencies {\n"+script+"\n}\n"), false); ok == (name == "unclosed") {
			t.Fatalf("%s: unexpected syntax result", name)
		}
		budget, start := 1<<20, time.Now()
		gradleDependencies("build.gradle", []byte("dependencies {\n"+script+"\n}\n"), nil, &budget)
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("%s took %v", name, d)
		}
	}
}
