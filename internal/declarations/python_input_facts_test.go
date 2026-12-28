package declarations

import (
	"context"
	"reflect"
	"testing"
)

func TestCollectorPythonInputFactsRetainResolvedReferences(t *testing.T) {
	source := "[project]\nname='root'\n[tool.uv.workspace]\nmembers=['packages/*']\n[tool.uv.sources]\nlib={path='packages/lib'}\n"
	c := New("directory", "", 0)
	c.EnablePythonInputFacts()
	c.Add("pyproject.toml", candidateFor("pyproject.toml", source))
	if _, err := c.Finish(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, ok := c.PythonInputFacts()["pyproject.toml"]
	want := pythonInputFacts(ParsePython("pyproject.toml", []byte(source)))
	if !ok || !reflect.DeepEqual(got.PythonInputSelection, want.PythonInputSelection) || len(got.References) == 0 {
		t.Fatalf("facts differ: got %+v want %+v", got, want)
	}
	for _, ref := range got.References {
		if ref != (Reference{Kind: ref.Kind, Target: ref.Target}) {
			t.Fatalf("unneeded retained reference fields: %+v", ref)
		}
	}
}
