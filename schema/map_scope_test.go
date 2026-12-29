package schema_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMapScopeExportCoverageAndCommitBinding(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte("<project/>"), 0600); err != nil {
		t.Fatal(err)
	}
	original, exported := compileExportPair(t, "map-scope")
	check := func(v any, valid bool) {
		t.Helper()
		a, b := original.Validate(v), exported.Validate(v)
		if (a == nil) != valid || (b == nil) != valid {
			t.Fatalf("expected valid=%t, original=%v exported=%v", valid, a, b)
		}
	}
	partial := exportCLIValue(t, "map", "scope", "--solution", "unknown.sln", root).(map[string]any)
	check(partial, true)
	partial["status"] = "complete"
	check(partial, false)
	r := exportCLIValue(t, "map", "scope", "--subtree", ".", root).(map[string]any)
	check(r, true)
	r["scope"] = map[string]any{"base": "one", "head": "two"}
	check(r, false)
	r["before"] = r["after"]
	check(r, false)
	source := map[string]any{"mode": "git", "tree": strings.Repeat("1", 40), "revision": "HEAD"}
	r["after"].(map[string]any)["source"] = source
	check(r, false)
	source["commit"] = strings.Repeat("a", 40)
	check(r, true)
	r["scope"].(map[string]any)["subtree"] = "."
	check(r, false)
}
