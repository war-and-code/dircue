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
