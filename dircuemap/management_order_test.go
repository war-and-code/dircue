package dircuemap_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestSavedManagementIsIndependentOfDeclarationOrder(t *testing.T) {
	root := t.TempDir()
	const absent = `<dependency><groupId>g</groupId><artifactId>lib</artifactId></dependency>`
	const empty = `<dependency><groupId>g</groupId><artifactId>lib</artifactId><version/></dependency>`
	managed := func(version string) string {
		return "<dependency><groupId>g</groupId><artifactId>lib</artifactId><version>" + version + "</version></dependency>"
	}
	build := func(direct, candidates string) *mapdoc.MavenManagementObservation {
		t.Helper()
		writeInventoryFiles(t, root, map[string]string{"pom.xml": "<project><groupId>g</groupId><artifactId>root</artifactId><version>1</version><dependencies>" + direct + "</dependencies><dependencyManagement><dependencies>" + candidates + "</dependencies></dependencyManagement></project>"})
		doc := buildInventory(t, root, dircuemap.Options{Source: "directory"})
		return inventoryUnit(t, doc, "maven:pom.xml").MavenManagement
	}
	a := build(absent+empty, managed("2")+managed("3"))
	b := build(empty+absent, managed("3")+managed("2"))
	if a == nil || a.Status != "partial" || len(a.Declarations) != 2 || !reflect.DeepEqual(a, b) {
		t.Fatalf("inconsistent observations: %+v vs %+v", a, b)
	}
	var explicit, conflicting int
	for _, d := range a.Declarations {
		if len(d.Candidates) == 0 && slices.Contains(d.Reasons, "explicit_version") {
			explicit++
		}
		if len(d.Candidates) == 2 && slices.Contains(d.Reasons, "multiple_candidates_or_override") {
			conflicting++
		}
	}
	if explicit != 1 || conflicting != 1 {
		t.Fatalf("lost conflict or explicit version: %+v", a)
	}
}

func TestSavedManagementStopsAtImportCycle(t *testing.T) {
	root := t.TempDir()
	pom := func(id, other, content string) string {
		return "<project><groupId>g</groupId><artifactId>" + id + "</artifactId><version>1</version><packaging>pom</packaging><dependencyManagement><dependencies><dependency><groupId>g</groupId><artifactId>" + other + "</artifactId><version>1</version><type>pom</type><scope>import</scope></dependency>" + content + "</project>"
	}
	writeInventoryFiles(t, root, map[string]string{
		"a/pom.xml": pom("a", "b", "</dependencies></dependencyManagement><dependencies><dependency><groupId>g</groupId><artifactId>lib</artifactId></dependency></dependencies>"),
		"b/pom.xml": pom("b", "a", "<dependency><groupId>g</groupId><artifactId>lib</artifactId><version>2</version></dependency></dependencies></dependencyManagement>"),
	})
	doc := buildInventory(t, root, dircuemap.Options{Source: "directory"})
	m := inventoryUnit(t, doc, "maven:a/pom.xml").MavenManagement
	if m == nil || m.Status != "partial" || len(m.Declarations) != 1 {
		t.Fatalf("missing cycle qualification: %+v", m)
	}
	d := m.Declarations[0]
	if !slices.Contains(d.Reasons, "cycle_or_multiple_paths") || len(d.Candidates) != 1 || len(d.Candidates[0].Chain) != 1 || d.Candidates[0].Path != "b/pom.xml" {
		t.Fatalf("unexpected cycle evidence: %+v", d)
	}
}
