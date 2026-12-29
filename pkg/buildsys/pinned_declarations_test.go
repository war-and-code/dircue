package buildsys

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestPinnedLiteralDeclarations(t *testing.T) {
	data, err := os.ReadFile("../../tests/build_adapters/fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		File         string                                   `json:"file"`
		Declarations []string                                 `json:"declarations"`
		Labels       []struct{ Kind, Name, Condition string } `json:"labels"`
	}
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range fixtures {
		t.Run(fixture.File, func(t *testing.T) {
			r := Parse(fixture.File, []byte(strings.Join(fixture.Declarations, "\n")+"\n"))
			for _, want := range fixture.Labels {
				if !slices.ContainsFunc(r.Facts, func(f Fact) bool { return f.Kind == want.Kind && f.Name == want.Name && f.Condition == want.Condition }) {
					t.Errorf("missing independently labeled %s %s (%s): %+v", want.Kind, want.Name, want.Condition, r)
				}
			}
		})
	}
}
