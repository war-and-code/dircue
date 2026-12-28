package scanner

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestStreamingContentSelection(t *testing.T) {
	root := t.TempDir()
	var jar bytes.Buffer
	zw := zip.NewWriter(&jar)
	f, err := zw.Create("META-INF/MANIFEST.MF")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte("Implementation-Version: 4\n\n")); err != nil {
		t.Fatal(err)
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"docs/examples/pom.xml": "<project/>", "docs/examples/Main.java": "class Main {}", "orphan.py": "print(1)", "archive/a.jsonl": "{\"secretName\":\"topsecret\"}\n", "archive/b.xml": "<root><row id=\"value\"/></root>", "release/app.jar": jar.String(), "README.md": "hello", ".github/workflows/work.yml": "name: build"}
	var size int64
	for k, v := range files {
		p := filepath.Join(root, k)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
		size += int64(len(v))
	}
	opts := ContentOptions{Source: "directory", TreeSize: 2, Top: 2, Shapes: true, Artifacts: true, SuppressNames: true}
	r, err := Content(t.Context(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Overflow || r.Status != "complete" || r.Total != (Population{int64(len(files)), size}) || r.ManifestRoles["example"].Files != 1 || r.ProjectSourceRoles["example"].Files != 1 || r.Categories["unattached_source"].Files != 1 || r.Categories["infrastructure"].Files != 1 || len(r.Prefixes) != 2 || r.Prefixes[0].Path != "release" {
		t.Fatalf("%+v", r)
	}
	if len(*r.Shapes) != 3 || len(*r.Artifacts) != 1 || (*r.Artifacts)[0].Format != "jar" {
		t.Fatalf("shapes %+v, artifacts %+v", *r.Shapes, *r.Artifacts)
	}
	raw, err := json.Marshal(r)
	if err != nil || bytes.Contains(raw, []byte("topsecret")) || bytes.Contains(raw, []byte("secretName")) {
		t.Fatalf("unexpected payload %s, %v", raw, err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "inventory"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if buf, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %s %v", buf, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "archive/a.jsonl"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	opts.Source = "git"
	g, err := Content(t.Context(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	if g.Tree == "" || g.Source != "git" {
		t.Fatal(g)
	}
	g.Tree = ""
	g.Source = "directory"
	if !reflect.DeepEqual(g, r) {
		t.Fatalf("different selected facts: %+v vs %+v", g, r)
	}
}

func TestStreamingPopulationLimits(t *testing.T) {
	root := t.TempDir()
	for i := 40; i >= 0; i-- {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("%02d.jsonl", i)), []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(root, "large.log")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Truncate(3 << 30); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := Content(t.Context(), root, ContentOptions{Source: "directory", Shapes: true})
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "partial" || r.Total.Files != 42 || r.Largest != 3<<30 || r.Above["104857600"].Files != 1 || r.Omissions["shapes_selection_limit"] != 9 || len(*r.Shapes) != 32 || (*r.Shapes)[31].Path != "31.jsonl" {
		t.Fatalf("%+v", r)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Content(ctx, root, ContentOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestStreamingExtensionOrder(t *testing.T) {
	run := func(reversed bool) map[string]Population {
		s := contentSummary{categories: map[string]Population{}, extensions: map[string]Population{}}
		for i := 0; i < 1200; i++ {
			j := i
			if reversed {
				j = 1199 - i
			}
			ext := fmt.Sprintf(".%04d", j)
			if j == 400 {
				ext = strings.Repeat("e", 65)
			}
			s.add("other", ext, int64(j))
		}
		return s.extensions
	}
	a, b := run(false), run(true)
	if !reflect.DeepEqual(a, b) || len(a) != maxContentExtensions+1 || a["(other)"].Files != 176 {
		t.Fatalf("extension selection differs, %d vs %d", len(a), len(b))
	}
}
func BenchmarkStreamContentOverflow(b *testing.B) {
	for b.Loop() {
		c := contentCollector{opts: ContentOptions{Top: 10}, report: &ContentReport{Above: map[string]Population{}}, all: contentSummary{categories: map[string]Population{}, extensions: map[string]Population{}}}
		for i := 0; i < 100001; i++ {
			if err := c.observe(job{path: "records/export.jsonl", size: 1 << 20}, "", false); err != nil {
				b.Fatal(err)
			}
		}
		if c.all.Files != 100001 {
			b.Fatal(c.all)
		}
	}
}

func TestContentProjectBoundaries(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"global.json", "Directory.Packages.props", "NuGet.Config", "orphan.cs", "App/Service.Tests.csproj", "App/a.cs", "App/sub/Service.csproj", "App/sub/b.cs", "Multi/A.csproj", "Multi/B.Tests.csproj", "Multi/C.cs", "docs/examples/pom.xml", "docs/examples/README.java", "compose.yml", "docker-compose.yaml", ".github/workflows/README.md"} {
		name = filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "roles"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(string(b), err)
		}
	}
	for _, source := range []string{"directory", "git"} {
		r, err := Content(t.Context(), root, ContentOptions{Source: source})
		if err != nil {
			t.Fatal(err)
		}
		for _, role := range []string{"test", "primary", "mixed", "example"} {
			if r.ProjectSourceRoles[role] != (Population{1, 1}) {
				t.Fatalf("%s %s: %+v", source, role, r)
			}
		}
		if r.Categories["unattached_source"].Files != 1 || r.Categories["infrastructure"].Files != 2 || r.Categories["documentation"].Files != 1 || r.Categories["manifest_candidate"].Files != 5 {
			t.Fatal(r)
		}
	}
}

func TestArtifactCandidatePriorityAndGitParity(t *testing.T) {
	root := t.TempDir()
	write := func(name string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("text"), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"AUTHORS", "BUILD", "CHANGELOG", "CODEOWNERS", "CONTRIBUTING", "COPYING", "Containerfile", "Containerfile.dev", "x.containerfile", "Dockerfile", "Gemfile", "Jenkinsfile", "LICENSE", "Makefile", "NOTICE", "Procfile", "README", "WORKSPACE", "gradlew", "mvnw"} {
		write(name, 0644)
	}
	for i := 0; i < 40; i++ {
		write(fmt.Sprintf("ambiguous/%02d", i), 0644)
		write(fmt.Sprintf("scripts/%02d.sh", i), 0755)
	}
	write("target/service.jar", 0644)
	write("app/classes/Main.class", 0644)
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %s %v", b, err)
		}
	}
	opts := ContentOptions{Source: "directory", Artifacts: true}
	a, err := Content(t.Context(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	opts.Source = "git"
	b, err := Content(t.Context(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	b.Source, b.Tree = "directory", ""
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("directory and Git differ: %+v vs %+v", a, b)
	}
	if len(*a.Artifacts) != 32 || (*a.Artifacts)[0].Path != "target/service.jar" ||
		(*a.Artifacts)[1].Path != "app/classes/Main.class" || (*a.Artifacts)[31].Path != "ambiguous/29" || a.Omissions["artifacts_selection_limit"] != 10 {
		t.Fatalf("unexpected selection: %+v omissions %+v", *a.Artifacts, a.Omissions)
	}
	if a.Categories["infrastructure"].Files != 5 {
		t.Fatalf("infrastructure: %+v", a.Categories)
	}
}

func TestDominantExtensionOverflow(t *testing.T) {
	for _, tc := range []struct {
		name          string
		leader, other Population
		want          string
	}{
		{"smaller", Population{1, 2000000}, Population{1, 4}, ".java"},
		{"more bytes", Population{2, 4}, Population{1, 5}, "(unknown)"},
		{"equal bytes fewer files", Population{2, 4}, Population{1, 4}, ".java"},
		{"equal bytes more files", Population{1, 4}, Population{2, 4}, "(unknown)"},
		{"tie", Population{1, 4}, Population{1, 4}, "(unknown)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			total := Population{tc.leader.Files + tc.other.Files, tc.leader.Bytes + tc.other.Bytes}
			c := contentCollector{
				opts: ContentOptions{Top: 1}, report: &ContentReport{}, prefixName: "heavy",
				prefix: contentSummary{
					Population: total,
					categories: map[string]Population{"other": total},
					extensions: map[string]Population{".java": tc.leader, "(other)": tc.other},
				},
			}
			c.finishPrefix()
			if got := c.report.Prefixes[0].Extension; got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
