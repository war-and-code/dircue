package scanner

import (
	"reflect"
	"slices"
	"testing"
)

func TestMavenManagementSourceParity(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{
		"pom.xml":     `<project><groupId>org</groupId><artifactId>parent</artifactId><version>1</version><modules><module>app</module></modules><properties><revision>2</revision></properties><dependencyManagement><dependencies><dependency><groupId>org</groupId><artifactId>lib</artifactId><version>${revision}</version></dependency></dependencies></dependencyManagement></project>`,
		"app/pom.xml": `<project><parent><groupId>org</groupId><artifactId>parent</artifactId><version>1</version></parent><artifactId>app</artifactId><dependencies><dependency><groupId>org</groupId><artifactId>lib</artifactId></dependency></dependencies></project>`,
	})
	git := scanMavenUnits(t, root, "git", 1)
	dir := scanMavenUnits(t, root, "directory", 4)
	if !reflect.DeepEqual(git, dir) {
		t.Fatal("Git and directory observations differ")
	}
	for _, u := range git.Units {
		for _, d := range u.MavenManagement.Declarations {
			if d.Path == "app/pom.xml" {
				if len(d.Candidates) != 1 || d.Candidates[0].Version != "${revision}" || len(d.Candidates[0].Chain) != 1 {
					t.Fatalf("missing literal inherited candidate: %+v", d)
				}
				return
			}
		}
	}
	t.Fatal("missing direct dependency")
}

func TestMavenManagementEmptyVersionIsNotVersionless(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{"pom.xml": `<project><groupId>g</groupId><artifactId>root</artifactId><version>1</version><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version/></dependency></dependencies><dependencyManagement><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version>2</version></dependency></dependencies></dependencyManagement></project>`})
	result := scanMavenUnits(t, root, "directory", 1)
	d := result.Units[0].MavenManagement.Declarations[0]
	if len(d.Candidates) != 0 || !slices.Contains(d.Reasons, "explicit_version") || !slices.Contains(d.Reasons, "unresolved_or_conditional_declaration") {
		t.Fatalf("empty version was treated as absent: %+v", d)
	}
}

func TestMavenManagementRangeAndMalformedCoordinate(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{"pom.xml": `<project><groupId>g</groupId><artifactId>root</artifactId><version>1</version><dependencies><dependency><groupId>g</groupId><artifactId>lib</artifactId></dependency><dependency><groupId>g:lib</groupId><artifactId>fake</artifactId></dependency></dependencies><dependencyManagement><dependencies><dependency><groupId>g</groupId><artifactId>lib</artifactId><version>[1,2)</version></dependency></dependencies></dependencyManagement></project>`})
	m := scanMavenUnits(t, root, "directory", 1).Units[0].MavenManagement
	if m.Status != "partial" || len(m.Declarations) != 2 {
		t.Fatal(m)
	}
	for _, d := range m.Declarations {
		if d.Artifact == "lib" {
			if len(d.Candidates) != 1 || d.Candidates[0].Version != "[1,2)" || !slices.Contains(d.Reasons, "unresolved_or_conditional_candidate") {
				t.Fatalf("range: %+v", d)
			}
		} else if d.Version != "" || len(d.Candidates) != 0 || !slices.Contains(d.Reasons, "unresolved_or_conditional_declaration") {
			t.Fatalf("malformed identity: %+v", d)
		}
	}
}

func TestMavenManagementWithheldDirectVersion(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{"pom.xml": `<project><groupId>g</groupId><artifactId>root</artifactId><version>1</version><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version>1.0 2.0</version></dependency></dependencies></project>`})
	m := scanMavenUnits(t, root, "directory", 1).Units[0].MavenManagement
	d := m.Declarations[0]
	if m.Status != "partial" || d.Version != "[value-withheld]" || !slices.Contains(d.Reasons, "explicit_version") || !slices.Contains(d.Reasons, "unresolved_or_conditional_declaration") || len(d.Candidates) != 0 {
		t.Fatalf("withheld version not qualified: %+v", m)
	}
}
