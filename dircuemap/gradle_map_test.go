package dircuemap_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// Exercise scanner, declarations, componentmap and final map construction using
// real directory and committed-tree inputs, not fabricated declaration reports.
func TestGradleMapDirectoryGitParity(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"settings.gradle":              "rootProject.name = 'outer'\ninclude(':nested:service', ':api', ':ambiguous', ':vendor', ':missing')\nproject(':api').projectDir = file('modules/api')\n",
		"build.gradle":                 "plugins { id 'java' }\n",
		"nested/settings.gradle.kts":   "rootProject.name = \"inner\"\ninclude(\":service\")\n",
		"nested/service/build.gradle":  "plugins { id 'java' }\n",
		"modules/api/build.gradle.kts": "plugins { java }\n",
		"ambiguous/build.gradle":       "plugins { id 'java' }\n",
		"ambiguous/build.gradle.kts":   "plugins { java }\n",
		"vendor/package.json":          "{\"name\":\"vendor\",\"version\":\"1.0.0\"}\n",
		"physical/build.gradle":        "plugins { id 'java' }\n",
	}
	for name, content := range files {
		filename := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(filename), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = root
		c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "fixture")
	build := func(source string) mapdoc.Document {
		t.Helper()
		d, err := dircuemap.Build(t.Context(), root, dircuemap.Options{Source: source, ResolutionUnits: true})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	dir, tree := build("directory"), build("git")
	project := func(d mapdoc.Document) ([]mapdoc.Node, []mapdoc.Edge) {
		var nodes []mapdoc.Node
		ids := map[string]bool{}
		for _, n := range d.Nodes {
			if n.Kind == mapdoc.NodeComponent {
				nodes = append(nodes, n)
				ids[n.ID] = true
			}
		}
		var edges []mapdoc.Edge
		for _, e := range d.Edges {
			if e.Type == mapdoc.EdgeMemberOf && ids[e.From] && ids[e.To] {
				edges = append(edges, e)
			}
		}
		sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
		sort.Slice(edges, func(i, j int) bool { return edges[i].ID < edges[j].ID })
		return nodes, edges
	}
	nodes, edges := project(dir)
	gitNodes, gitEdges := project(tree)
	if !reflect.DeepEqual(nodes, gitNodes) || !reflect.DeepEqual(edges, gitEdges) {
		t.Fatalf("directory and git component graphs differ:\ndir nodes=%+v\ngit nodes=%+v\ndir edges=%+v\ngit edges=%+v", nodes, gitNodes, edges, gitEdges)
	}
	byManifest := map[string]mapdoc.Node{}
	for _, n := range nodes {
		for _, e := range n.Evidence {
			if _, ok := files[e.Path]; ok {
				byManifest[e.Path] = n
			}
		}
	}
	for _, manifest := range []string{"build.gradle", "nested/settings.gradle.kts", "nested/service/build.gradle", "modules/api/build.gradle.kts", "ambiguous/build.gradle", "ambiguous/build.gradle.kts", "vendor/package.json", "physical/build.gradle"} {
		if byManifest[manifest].ID == "" {
			t.Errorf("missing component %s; nodes=%+v", manifest, nodes)
		}
	}
	if n := byManifest["nested/settings.gradle.kts"]; n.Name != "inner" || n.Coverage.Status != mapdoc.CoveragePartial {
		t.Errorf("settings-only workspace: %+v", n)
	}
	if n := byManifest["build.gradle"]; n.Name != "outer" {
		t.Errorf("existing root: %+v", n)
	}
	want := map[string]string{
		byManifest["nested/service/build.gradle"].ID + "|" + byManifest["build.gradle"].ID:               "settings.gradle",
		byManifest["nested/service/build.gradle"].ID + "|" + byManifest["nested/settings.gradle.kts"].ID: "nested/settings.gradle.kts",
		byManifest["modules/api/build.gradle.kts"].ID + "|" + byManifest["build.gradle"].ID:              "settings.gradle",
	}
	for _, e := range edges {
		if e.Properties["declaration_kind"] != "gradle-module" {
			continue
		}
		key := e.From + "|" + e.To
		evidence, ok := want[key]
		if !ok {
			t.Errorf("unexpected membership: %+v", e)
			continue
		}
		if e.Coverage.Status != mapdoc.CoveragePartial || e.Properties["state"] != "conditional" || e.Properties["condition"] != "Gradle script evaluation" {
			t.Errorf("unqualified membership: %+v", e)
		}
		found := false
		for _, ev := range e.Evidence {
			if ev.Path == evidence {
				found = true
			}
		}
		if !found {
			t.Errorf("membership missing settings evidence %s: %+v", evidence, e)
		}
		delete(want, key)
	}
	if len(want) != 0 {
		t.Errorf("missing memberships: %v; edges=%+v", want, edges)
	}
	for _, target := range []string{"ambiguous", "vendor", "missing"} {
		found := false
		for _, fact := range byManifest["build.gradle"].Facts {
			if fact.Kind != "qualified_local_reference" || fact.Properties["target"] != target {
				continue
			}
			for _, ev := range fact.Evidence {
				if ev.Path == "settings.gradle" {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("missing source-attributed qualification for %s", target)
		}
	}
	for _, reason := range []string{"ambiguous_gradle_target_root", "target_not_a_retained_gradle_component"} {
		found := false
		for _, f := range byManifest["build.gradle"].Facts {
			if f.Kind == "qualified_local_reference" && f.Properties["reason"] == reason {
				found = true
			}
		}
		if !found {
			t.Errorf("missing qualification %s: %+v", reason, byManifest["build.gradle"].Facts)
		}
	}
}

func TestGradleResolutionCatalogThroughRealMap(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"settings.gradle.kts":       "include(\":api\", \":web\")\n",
		"api/build.gradle.kts":      "dependencies {\n testImplementation(\"org.example:helper:3\")\n api(libs.example.core)\n constraints {\n customRuntime(platform(\"org.example:platform:2\"))\n }\n}\n",
		"web/build.gradle":          "dependencies {\n implementation 'org.example:web:1'\n}\n",
		"gradle/libs.versions.toml": "[libraries]\nexample-core = \"org.example:core:1\"\n",
		"other/settings.gradle":     "",
		"other/build.gradle":        "",
	}
	write := func(name, data string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range files {
		write(name, data)
	}
	build := func() map[string]mapdoc.ResolutionUnit {
		t.Helper()
		doc, err := dircuemap.Build(t.Context(), root, dircuemap.Options{Source: "directory", ResolutionUnits: true})
		if err != nil {
			t.Fatal(err)
		}
		units := map[string]mapdoc.ResolutionUnit{}
		for _, u := range doc.ResolutionUnits.Units {
			if u.Ecosystem == "gradle" {
				units[u.Root] = u
			}
		}
		return units
	}
	before := build()
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"commit", "-qm", "fixture"}} {
		c := exec.Command("git", args...)
		c.Dir = root
		c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	gitDoc, err := dircuemap.Build(t.Context(), root, dircuemap.Options{Source: "git", ResolutionUnits: true})
	if err != nil {
		t.Fatal(err)
	}
	gitUnits := map[string]mapdoc.ResolutionUnit{}
	for _, u := range gitDoc.ResolutionUnits.Units {
		if u.Ecosystem == "gradle" {
			gitUnits[u.Root] = u
		}
	}
	if !reflect.DeepEqual(before, gitUnits) {
		t.Fatalf("directory and git resolution units differ: directory=%+v git=%+v", before, gitUnits)
	}
	if len(before) != 2 {
		t.Fatalf("unexpected Gradle units: %+v", before)
	}
	u := before["."]
	if u.Fingerprint.Status != "complete" || len(u.Members) != 3 {
		t.Fatalf("workspace: %+v", u)
	}
	seen := map[string]bool{}
	for _, d := range u.GradleDependencies {
		seen[d.Configuration+":"+d.Kind+":"+d.Value+":"+d.Evidence] = true
	}
	for _, want := range []string{"testImplementation:dependency:org.example:helper:3:api/build.gradle.kts", "api:dependency:libs.example.core:api/build.gradle.kts", "customRuntime:constraint_platform:org.example:platform:2:api/build.gradle.kts", "implementation:dependency:org.example:web:1:web/build.gradle"} {
		if !seen[want] {
			t.Errorf("missing %s: %+v", want, u.GradleDependencies)
		}
	}
	write("gradle/libs.versions.toml", "[libraries]\nexample-core = \"org.example:core:2\"\n")
	after := build()
	if before["."].Fingerprint.Digest == after["."].Fingerprint.Digest || before["other"].Fingerprint.Digest != after["other"].Fingerprint.Digest {
		t.Fatalf("catalog edit affected wrong fingerprints: before=%+v after=%+v", before, after)
	}
}
