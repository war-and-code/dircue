package schema_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestAdapterSelectedSources(t *testing.T) {
	root := t.TempDir()
	write := func(name, contents string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, eco := range []string{"npm", "pnpm", "yarn", "nuget", "go", "python", "ruby", "pub"} {
		data, err := os.ReadFile(filepath.Join("..", "internal", "resolution", "testdata", "adapters", eco+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var fixture struct{ Files map[string]string }
		if err := json.Unmarshal(data, &fixture); err != nil {
			t.Fatal(err)
		}
		for p, body := range fixture.Files {
			write(eco+"/"+p, body)
		}
	}
	write("gradle/settings.gradle.kts", "include(\":lib\")\n")
	write("gradle/lib/build.gradle.kts", "dependencies {\n testImplementation(\"org.example:helper:1\")\n}\n")
	write("gradle/gradle/libs.versions.toml", "[libraries]\nlib = \"org.example:helper:1\"\n")
	write("dynamic/build.gradle", "plugins { id 'java'; id 'org.example.custom' }\ndependencies {\n implementation rootProject.secretCanary\n}\n")
	write("scripts/package.json", `{"name":"demo","scripts":{"prepare":"echo secretCanary"}}`)
	write("scripts/setup.py", "print('secretCanary')\n")
	write("pom.xml", "<project><artifactId>demo</artifactId></project>")
	_, schema := compileExportPair(t, "map")
	build := func(source string, workers int, limit int64) *mapdoc.ResolutionReport {
		t.Helper()
		opts := dircuemap.DefaultOptions()
		opts.Source, opts.Workers, opts.MaxFileBytes, opts.ResolutionUnits = source, workers, limit, true
		d, err := dircuemap.Build(context.Background(), root, opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(exportJSONValue(t, d)); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = mapdoc.UnmarshalStrict(data); err != nil {
			t.Fatal(err)
		}
		units, _ := json.Marshal(d.ResolutionUnits)
		if strings.Contains(string(units), "secretCanary") {
			t.Fatal("script text in unit inventory")
		}
		return d.ResolutionUnits
	}
	first := build("directory", 1, 0)
	seen := map[string]bool{}
	codes := map[string]bool{}
	for _, u := range first.Units {
		seen[u.Ecosystem] = true
		if u.AdapterVersion == "" {
			t.Errorf("no rule version for %s", u.ID)
		}
		for _, c := range u.Conditions {
			codes[c.Code] = true
		}
		if u.Root == "gradle" && (u.Fingerprint.Status != "complete" || len(u.GradleDependencies) != 1) {
			t.Errorf("unexpected Gradle unit %+v", u)
		}
	}
	for _, eco := range []string{"maven", "gradle", "npm", "pnpm", "yarn", "nuget", "go", "python", "ruby", "pub"} {
		if !seen[eco] {
			t.Errorf("missing %s from %v", eco, seen)
		}
	}
	for _, code := range []string{"npm_lifecycle_script", "python_setup_script", "gradle_build_logic_unresolved"} {
		if !codes[code] {
			t.Errorf("missing %s from %v", code, codes)
		}
	}
	if !reflect.DeepEqual(first, build("directory", 8, 0)) {
		t.Fatal("worker-dependent results")
	}
	limited := build("directory", 4, 4)
	for _, u := range limited.Units {
		if u.Fingerprint.Status == "complete" {
			t.Errorf("oversize input treated as complete: %s", u.ID)
		}
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git fixture setup unavailable")
	}
	for _, args := range [][]string{{"init", "-q"}, {"-c", "core.autocrlf=false", "add", "-f", "."}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %s %v", b, err)
		}
	}
	write("gradle/gradle/libs.versions.toml", "[libraries]\nlib = \"org.example:helper:2\"\n")
	if !reflect.DeepEqual(first, build("git", 4, 0)) {
		t.Fatal("Git units differ from equivalent directory or used dirty worktree")
	}
	changed := build("directory", 4, 0)
	if len(changed.Units) != len(first.Units) {
		t.Fatal("catalog edit changed membership")
	}
	for i, u := range changed.Units {
		if (u.Root == "gradle") != (u.Fingerprint.Digest != first.Units[i].Fingerprint.Digest) {
			t.Errorf("wrong catalog impact on %s", u.ID)
		}
	}
}
