package resolution

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestOverrideTargets(t *testing.T) {
	for _, tc := range []struct {
		selector string
		want     []string
	}{
		{"lib", []string{"lib"}},
		{"lib@^1.0.0", []string{"lib"}},
		{"@scope/lib", []string{"@scope/lib"}},
		{"@scope/lib@1.x", []string{"@scope/lib"}},
		{"parent>lib", []string{"parent", "lib"}},
		{"foo@1.0.0 > bar", []string{"foo", "bar"}},
		{"@scope/a@1.0.0 > baz", []string{"@scope/a", "baz"}},
		{"foo@>1.0.0 >@scope/bar@^2", []string{"foo", "@scope/bar"}},
		{"@scope/foo@>=1 <2\t>\t@scope/bar@3", []string{"@scope/foo", "@scope/bar"}},
		{"foo@>1 || >3 > bar > baz", []string{"foo", "bar", "baz"}},
		{"foo@1.0.0-beta.1+build > bar@latest", []string{"foo", "bar"}},
		{"parent>x", []string{"parent", "x"}}, // A package, not an x-range.
		{"parent>1", []string{"parent", "1"}},
		{"lib@>=1.0.0", []string{"lib"}},
		{"lib@>1 || >3", []string{"lib"}},
		{"lib@<3 >=1", []string{"lib"}},
		{"lib@1 - 2", []string{"lib"}},
		{"lib@npm:>1", []string{"lib"}},
		{"parent@>=1.0.0 <2>@scope/lib@3", []string{"parent", "@scope/lib"}},
		{"parent/lib", []string{"parent", "lib"}},
		{"**/lib", []string{"lib"}},
		{"parent/**/@scope/lib", []string{"parent", "@scope/lib"}},
		{"@scope/parent/lib", []string{"@scope/parent", "lib"}},
		{"parent/lib@npm:1.0.0", []string{"parent", "lib"}},
		{"lib@npm:other@1", []string{"lib"}},
	} {
		if got, ok := overrideTargets(tc.selector); !ok || !slices.Equal(got, tc.want) {
			t.Errorf("%q: got %q %v, want %q", tc.selector, got, ok, tc.want)
		}
	}
	// Anything else must qualify every package instead of being ignored.
	for _, selector := range []string{
		"", ">", "a>", ">a", "*", "**", "**/*", "@scope", "@/lib", "a//b",
		"lib@github:o/r", "parent@npm:1/lib", "a b", "../lib", "foo@1/", "foo/",
		"foo@", "foo@1 > ", "@scope/foo@1 > > bar", "foo@1 >x@y@", "foo@>bar",
		"foo@1 || >bar", "foo@1 ||", "foo@1 ~ bar", "foo@1 -> bar", "foo@1:bar",
		"foo@1 | bar", "foo@1 & bar", "foo@npm:", "foo@npm:bad@1@2",
		"${name}", "https://user:SECRET@example.test/x", "ghp_" + strings.Repeat("a1B2", 9),
		strings.Repeat("a", 215), strings.Repeat("a/", 600),
	} {
		if got, ok := overrideTargets(selector); ok {
			t.Errorf("%q: accepted as %q", selector, got)
		}
	}
}

func TestNodeOverrides(t *testing.T) {
	many := map[string]any{}
	for i := range maxNodeOverridePackages + 1 {
		many[fmt.Sprintf("p%d", i)] = "1"
	}
	deep := any("1")
	for range 32 {
		deep = map[string]any{"a": deep}
	}
	for _, tc := range []struct {
		name     string
		settings map[string]any
		names    []string
		present  bool
		unscoped bool
	}{
		{"none", map[string]any{"name": "app"}, nil, false, false},
		{"flat", map[string]any{"overrides": map[string]any{"b": "1", "a@^1": "2"}}, []string{"a", "b"}, true, false},
		{"nested", map[string]any{"overrides": map[string]any{"a": map[string]any{".": "1", "b": map[string]any{"c": "2"}}}}, []string{"a", "b", "c"}, true, false},
		{"fields", map[string]any{"resolutions": map[string]any{"**/b": "1"}, "patchedDependencies": map[string]any{"a@1.0.0": "a.patch"}}, []string{"a", "b"}, true, false},
		{"root_dot", map[string]any{"overrides": map[string]any{".": "1"}}, nil, true, true},
		{"not_an_object", map[string]any{"overrides": []any{"a"}}, nil, true, true},
		{"value", map[string]any{"overrides": map[string]any{"a": 5}}, []string{"a"}, true, true},
		{"deep", map[string]any{"overrides": deep}, []string{"a"}, true, true},
	} {
		names, present, unscoped := nodeOverrides(tc.settings)
		if present != tc.present || unscoped != tc.unscoped || !slices.Equal(names, tc.names) {
			t.Errorf("%s: got %q %v %v", tc.name, names, present, unscoped)
		}
	}
	if _, _, unscoped := nodeOverrides(map[string]any{"overrides": many}); !unscoped {
		t.Error("too many packages must qualify the whole unit")
	}
}
