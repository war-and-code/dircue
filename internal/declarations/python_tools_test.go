package declarations

import "testing"

func TestToolDeclaresDependencies(t *testing.T) {
	list, lib := []any{"lib==1"}, map[string]any{"lib": "1"}
	for _, tc := range []struct {
		name, tool string
		value      any
		want       bool
	}{
		{"poetry", "poetry", map[string]any{"dependencies": lib}, true},
		{"poetry_group", "poetry", map[string]any{"group": map[string]any{"dev": lib}}, true},
		{"poetry_python", "poetry", map[string]any{"dependencies": map[string]any{"python": "^3.10"}}, false},
		{"poetry_metadata", "poetry", map[string]any{"name": "app"}, false},
		{"pdm", "pdm", map[string]any{"dev-dependencies": map[string]any{"test": list}}, true},
		{"pixi", "pixi", map[string]any{"pypi-dependencies": lib}, true},
		{"flit", "flit", map[string]any{"metadata": map[string]any{"requires": list}}, true},
		{"hatch", "hatch", map[string]any{"envs": map[string]any{"test": map[string]any{"extra-dependencies": list}}}, true},
		{"hatch_scripts", "hatch", map[string]any{"envs": map[string]any{"test": map[string]any{"scripts": lib}}}, false},
		{"empty", "poetry", map[string]any{"dependencies": map[string]any{}}, false},
		{"unknown_tool", "black", map[string]any{"dependencies": lib}, false},
		{"not_a_table", "poetry", list, false},
	} {
		if got := toolDeclaresDependencies(tc.tool, tc.value); got != tc.want {
			t.Errorf("%s: got %v", tc.name, got)
		}
	}
}
