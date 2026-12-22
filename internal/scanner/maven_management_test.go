package scanner

import (
	"reflect"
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
