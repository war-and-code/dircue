package resolution

import (
	"context"
	"reflect"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/declarations"
)

func TestPythonInputFactsMatchColdResolution(t *testing.T) {
	for _, files := range []map[string]string{
		{"pyproject.toml": "[project]\nname='root'\n[tool.uv.workspace]\nmembers=['packages/*']\n[tool.uv.sources]\nlib={path='lib'}\n", "packages/app/pyproject.toml": "[project]\nname='app'\ndependencies=['lib']\n", "lib/pyproject.toml": "[project]\nname='lib'\n"},
		{"pyproject.toml": "[project]\nname='app'\n"},
		{"pyproject.toml": "[project]\nname='app'\n[tool.uv.sources]\nlib={path='lib'}\n", "lib/pyproject.toml": "[project]\nname='lib'\n"},
	} {
		collector := declarations.New("directory", "", 0)
		collector.EnablePythonInputFacts()
		for name, content := range files {
			data := []byte(content)
			collector.Add(name, &declarations.Candidate{Path: name, Size: int64(len(data)), Read: func(context.Context, int64) ([]byte, int64, error) { return data, int64(len(data)), nil }})
		}
		if _, err := collector.Finish(context.Background()); err != nil {
			t.Fatal(err)
		}
		cold, coldUnassigned := Adapters(adapterFiles(files), nil)
		warm, warmUnassigned := Adapters(adapterFiles(files), collector.PythonInputFacts())
		if len(cold) != len(warm) || !reflect.DeepEqual(coldUnassigned, warmUnassigned) {
			t.Fatalf("warm/cold inventory differs: %+v %+v", cold, warm)
		}
		for i := range cold {
			if cold[i].ID != warm[i].ID || !reflect.DeepEqual(cold[i].Inputs, warm[i].Inputs) || cold[i].Fingerprint != warm[i].Fingerprint {
				t.Fatalf("warm/cold fingerprints differ: %+v %+v", cold[i], warm[i])
			}
		}
	}
}
