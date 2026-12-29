package dircuemap_test

import (
	"slices"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestNativeBuildEvidenceEndToEnd(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{"Kbuild": "obj-y += drivers/\n", "Kconfig": "config FOO\n", "drivers/Makefile": "obj-$(CONFIG_FOO) += foo.o\n", "app/CMakeLists.txt": "project(app)\nadd_library(core STATIC core.c)\nadd_executable(app main.c)\ntarget_link_libraries(app PRIVATE core)\n"})
	doc, err := dircuemap.Build(t.Context(), root, dircuemap.Options{Source: "directory"})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, n := range doc.Nodes {
		if n.Kind == mapdoc.NodeComponent && n.Properties["ecosystem"] == "native-build" {
			names[n.Name] = true
			if n.Coverage.Status != mapdoc.CoveragePartial {
				t.Fatalf("unqualified native node %+v", n)
			}
		}
	}
	for _, name := range []string{"foo.o", "core", "app"} {
		if !names[name] {
			t.Fatalf("missing %s: %v", name, names)
		}
	}
	if !slices.ContainsFunc(doc.Edges, func(e mapdoc.Edge) bool {
		return e.Type == mapdoc.EdgeDependsOnLocal && e.Properties["declaration_kind"] == "literal-target-link"
	}) {
		t.Fatal("missing target link")
	}
	if !slices.ContainsFunc(doc.Edges, func(e mapdoc.Edge) bool {
		return e.Type == mapdoc.EdgeContains && e.Properties["declaration_kind"] == "buildsys-kbuild-subdir"
	}) {
		t.Fatal("missing kbuild descent")
	}
}

func TestBazelLocalLabels(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{"app/BUILD": `cc_binary(name="app", deps=["//lib:helper", "//external:unknown"])`, "lib/BUILD.bazel": `cc_library(name="helper")`})
	d := buildInventory(t, root, dircuemap.Options{Source: "directory"})
	var app, helper string
	for _, n := range d.Nodes {
		if n.Name == "app" && n.Properties["project_kind"] == "bazel-cc_binary" {
			app = n.ID
		}
		if n.Name == "helper" {
			helper = n.ID
		}
	}
	for _, e := range d.Edges {
		if e.From == app && e.To == helper && e.Type == mapdoc.EdgeDependsOnLocal {
			return
		}
	}
	t.Fatalf("missing selected label edge: %+v", d.Edges)
}

func TestNativeBuildIgnoresCommentedProjectAndSelfDescent(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"CMakeLists.txt": "#[=[\nproject(fake)\nadd_library(fake STATIC x.c)\n]=]\nadd_subdirectory(.)\nadd_library(real STATIC x.c)\n",
	})
	d := buildInventory(t, root, dircuemap.Options{Source: "directory"})
	for _, n := range d.Nodes {
		if n.Name == "fake" {
			t.Fatalf("comment became component: %+v", n)
		}
	}
	for _, e := range d.Edges {
		if e.Type == mapdoc.EdgeContains && e.From == e.To {
			t.Fatalf("self containment: %+v", e)
		}
	}
}

func TestNativeRepeatedEdgesAndCoexistingSystems(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"CMakeLists.txt":     "project(demo)\nadd_subdirectory(lib)\nadd_subdirectory(lib)\nadd_library(core STATIC core.c)\nadd_executable(app main.c)\ntarget_link_libraries(app core core)\ntarget_link_libraries(app core)\n",
		"meson.build":        "project('meson-demo', 'c')\ndependency('zlib')\nexecutable('app', 'main.c')\n",
		"lib/CMakeLists.txt": "add_library(lib STATIC lib.c)\n",
	})
	d := buildInventory(t, root, dircuemap.Options{Source: "directory"})
	ids := map[string]bool{}
	for _, e := range d.Edges {
		if ids[e.ID] {
			t.Fatalf("duplicate edge ID: %+v", e)
		}
		ids[e.ID] = true
	}
	var project, external bool
	for _, n := range d.Nodes {
		for _, f := range n.Facts {
			project = project || f.Kind == "declared_build_project" && f.Name == "meson-demo"
			external = external || f.Kind == "declared_build_external_dependency" && f.Name == "zlib"
		}
	}
	if !project || !external {
		t.Fatalf("missing project or dependency facts: %+v", d.Nodes)
	}
}

func TestNativeAmbiguousBazelLabelsDoNotLink(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"app/BUILD": `cc_binary(name="app", deps=["//lib:helper"])`,
		"lib/BUILD": `cc_library(name="helper")`,
		"lib/BUCK":  `cc_library(name="helper")`,
	})
	d := buildInventory(t, root, dircuemap.Options{Source: "directory"})
	for _, e := range d.Edges {
		if e.Type == mapdoc.EdgeDependsOnLocal && e.Properties["declaration_kind"] == "literal-target-link" {
			t.Fatalf("ambiguous label linked: %+v", e)
		}
	}
}

func TestNativeSourcesWithoutBuildTargets(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{"main.c": "int main(void) { return 0; }\n"})
	d := buildInventory(t, root, dircuemap.Options{Source: "directory"})
	for _, q := range d.Coverage {
		if q.Question == "components" && slices.Contains(q.Reasons, "unrecognized_build_declarations") {
			return
		}
	}
	t.Fatal("missing native build coverage qualification")
}

func TestPlainMakeTaskNoiseAndLiteralTargets(t *testing.T) {
	for _, tc := range []struct {
		name         string
		files        map[string]string
		want, absent []string
		partial      bool
	}{
		{"phony task runner", map[string]string{"go.mod": "module example.org/demo\n\ngo 1.22\n", "Makefile": ".PHONY : build test lint\nbuild:\ntest:\nlint:\n"}, nil, []string{"build", "test", "lint"}, false},
		{"unmarked task runner", map[string]string{"go.mod": "module example.org/demo\n\ngo 1.22\n", "Makefile": "build:\ntest:\nlint:\n"}, nil, []string{"build", "test", "lint"}, false},
		{"literal output with other project", map[string]string{"go.mod": "module example.org/demo\n\ngo 1.22\n", "Makefile": "build:\nserver: main.o\n"}, []string{"server", "build"}, nil, false},
		{"standalone make target", map[string]string{"GNUmakefile": "build:\n"}, []string{"build"}, nil, false},
		{"native make target", map[string]string{"main.c": "int main(void) { return 0; }\n", "makefile": "build: main.c\n"}, []string{"build"}, nil, false},
		{"native no target", map[string]string{"main.c": "int main(void) { return 0; }\n", "Makefile": ".PHONY : clean\nclean:\n"}, nil, []string{"clean"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeInventoryFiles(t, root, tc.files)
			d := buildInventory(t, root, dircuemap.Options{Source: "directory"})
			names := map[string]bool{}
			for _, n := range d.Nodes {
				if n.Properties["ecosystem"] == "native-build" {
					names[n.Name] = true
				}
			}
			for _, n := range tc.want {
				if !names[n] {
					t.Errorf("missing %s: %v", n, names)
				}
			}
			for _, n := range tc.absent {
				if names[n] {
					t.Errorf("unexpected %s: %v", n, names)
				}
			}
			partial := false
			for _, q := range d.Coverage {
				if q.Question == "components" && slices.Contains(q.Reasons, "unrecognized_build_declarations") {
					partial = true
				}
			}
			if partial != tc.partial {
				t.Errorf("unrecognized coverage = %v, want %v", partial, tc.partial)
			}
		})
	}
}

func TestNativeFilenameSelection(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{"GNUmakefile": "server: main.o\n", "other/makefile": "utility: main.o\n", "third/BUCK.v2": `cc_library(name="library")`})
	d := buildInventory(t, root, dircuemap.Options{Source: "directory"})
	names := map[string]bool{}
	for _, n := range d.Nodes {
		if n.Properties["ecosystem"] == "native-build" {
			names[n.Name] = true
		}
	}
	for _, n := range []string{"server", "utility", "library"} {
		if !names[n] {
			t.Errorf("missing %s: %v", n, names)
		}
	}
}
