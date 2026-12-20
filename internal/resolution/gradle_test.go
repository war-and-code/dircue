package resolution

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"testing"
)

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
