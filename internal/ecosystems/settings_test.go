package ecosystems

import (
	"strings"
	"testing"
)

func TestBazelLockOff(t *testing.T) {
	for text, want := range map[string]bool{
		"":                                                                                    false,
		"common --lockfile_mode=off\n":                                                        true,
		"build --lockfile_mode off\n":                                                         true,
		"always --lockfile_mode=off\n":                                                        true,
		"common '--lockfile_mode=off'\r\n":                                                    true,
		"common \\\n  --lockfile_mode=off\n":                                                  true,
		"common --a --lockfile_mode=off # why\n":                                              true,
		"# common --lockfile_mode=off\n":                                                      false,
		"common --a # --lockfile_mode=off\n":                                                  false,
		"common --lockfile_mode=update\n":                                                     false,
		"test --lockfile_mode=off\n":                                                          false,
		"common --other=--lockfile_mode=off\n":                                                false,
		"common --lockfile_mode\n":                                                            false,
		"common '--lockfile_mode=off\n":                                                       false,
		"common:ci --lockfile_mode=off\n":                                                     false,
		"common:ci --lockfile_mode=off\ncommon --config=ci\n":                                 true,
		"common:ci --lockfile_mode=off\nbuild --config ci\n":                                  true,
		"common:a --config=b\ncommon:b --lockfile_mode=off\ncommon --config=a\n":              true,
		"common:a --config=a\ncommon --config=a\ncommon --lockfile_mode=off\n":                true,
		"common --lockfile_mode=off\ncommon --lockfile_mode=error\n":                          false,
		"build --lockfile_mode=off\ncommon --lockfile_mode=error\n":                           true,
		"common --lockfile_mode=off\nbuild --lockfile_mode=error\n":                           false,
		"common:a --config=b --config=b\ncommon:b --config=a --config=a\ncommon --config=a\n": false,
		"common --lockfile_mode=off\n" + strings.Repeat("common --a --b --c --d\n", maxBazelOptions): false,
	} {
		if got := bazelLockOff(text); got != want {
			t.Errorf("%.80q: %v", text, got)
		}
	}
}

func TestHelmfileCharts(t *testing.T) {
	release := func(chart any) map[string]any { return map[string]any{"chart": chart} }
	doc := func(releases []any, more ...string) map[string]any {
		d := map[string]any{"repositories": []any{map[string]any{"name": "a"}, map[string]any{"name": "."}, "text", nil}, "releases": releases}
		for _, key := range more {
			d[key] = []any{"x.yaml"}
		}
		return d
	}
	for _, test := range []struct {
		name         string
		doc          map[string]any
		found, whole bool
	}{
		{"nothing", nil, false, false},
		{"no release", doc(nil), false, false},
		{"chart of the repository", doc([]any{release("a/b")}), true, true},
		{"chart in a folder of the repository", doc([]any{release("a/b/c")}), true, true},
		{"too many folders", doc([]any{release("a/b/c/d")}), false, true},
		{"another repository", doc([]any{release("b/b")}), false, true},
		{"local charts", doc([]any{release("./b"), release("/b"), release("b")}), false, true},
		{"address", doc([]any{release("oci://a/b")}), false, false},
		{"one of several", doc([]any{release("./b"), release("a/b")}), true, true},
		{"unusable entries", doc([]any{"text", nil, release(1)}), false, false},
		{"base", doc([]any{release("./b")}, "bases"), false, false},
		{"included file", doc([]any{release("./b")}, "helmfiles"), false, false},
		{"release template", doc([]any{map[string]any{"chart": "./b", "inherit": []any{}}}), false, false},
	} {
		if found, whole := helmfileCharts(test.doc); found != test.found || whole != test.whole {
			t.Errorf("%s: found %v whole %v", test.name, found, whole)
		}
	}
}
