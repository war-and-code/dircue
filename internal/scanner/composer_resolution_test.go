package scanner

import (
	"reflect"
	"testing"
)

func TestComposerResolutionGitDirectoryParity(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{"app/composer.json": `{"name":"example/app","repositories":[{"type":"path","url":"../lib"}]}`, "app/composer.lock": `{"packages":[]}`, "lib/composer.json": `{"name":"example/lib"}`})
	var reports [2]interface{}
	for i, source := range []string{"git", "directory"} {
		r, err := Scan(t.Context(), root, Options{Source: source, ResolutionUnits: true})
		if err != nil {
			t.Fatal(err)
		}
		if r.ResolutionUnits == nil || len(r.ResolutionUnits.Units) != 2 {
			t.Fatalf("%s: %+v", source, r.ResolutionUnits)
		}
		reports[i] = r.ResolutionUnits.Units
	}
	if !reflect.DeepEqual(reports[0], reports[1]) {
		t.Fatalf("source mismatch: %+v / %+v", reports[0], reports[1])
	}
}
