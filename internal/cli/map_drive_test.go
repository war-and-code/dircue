package cli

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// A directory can have a name that looks like a Windows drive. A map leaves it
// out and says so.
func TestMapSkipsDriveLikeDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the name is a drive on Windows")
	}
	manifest := `{"name":"a","dependencies":{"x":"1"}}`
	root := stagedFixture(t, map[string]string{
		"C:/package.json": manifest, "C:/sub/pom.xml": "<project/>", "C:/a.go": "package a\n", "C:/Dockerfile": "FROM alpine\n",
		"app/package.json": manifest, "app/D:/package.json": manifest, "lib:x/package.json": manifest,
	})
	git := historyGit(t, root)
	git("add", ".")
	git("commit", "-qm", "fixture")
	for _, source := range []string{"directory", "git"} {
		out, stderr, err := invoke("map", "--json", "--resolution-units", "--source", source, root)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		if strings.Count(stderr, "nonportable_path") != 1 {
			t.Errorf("%s: warnings %q", source, stderr)
		}
		doc, err := mapdoc.UnmarshalStrict([]byte(out))
		if err != nil {
			t.Fatal(err)
		}
		content := ""
		for _, c := range doc.Coverage {
			if c.Question == "content" {
				content = string(c.Status) + " " + strings.Join(c.Reasons, ",")
			}
		}
		if !strings.HasPrefix(content, "partial") || !strings.Contains(content, "nonportable_path") || doc.ResolutionUnits.InventoryComplete {
			t.Errorf("%s: content %q, inventory complete %v", source, content, doc.ResolutionUnits.InventoryComplete)
		}
		units := ""
		for _, u := range doc.ResolutionUnits.Units {
			units += u.ID + " "
		}
		if units != "npm:app/D:/package.json npm:app/package.json npm:lib:x/package.json " {
			t.Errorf("%s: units %q", source, units)
		}
	}
	for _, args := range [][]string{{"map", "--forest", "--json"}, {"map", "scope", "--subtree", "app", "--json"}} {
		if out, _, err := invoke(append(args, root)...); err != nil || !strings.Contains(out, "nonportable_path") {
			t.Errorf("%v: %v", args, err)
		}
	}
	// The skipped entries are committed, so a forest must not count them as
	// working tree files only.
	out, _, err := invoke("map", "--forest", "--json", filepath.Dir(root))
	if err != nil || !strings.Contains(out, "nonportable_path") || !strings.Contains(out, "worktree_counts_incomplete") || strings.Contains(out, "working_tree_only_files\":") {
		t.Errorf("forest: %v, counts %q", err, regexp.MustCompile(`"working_tree[a-z_]*": *\d+`).FindAllString(out, -1))
	}
	// A snapshot must not call its targets or totals complete without them.
	for _, source := range []string{"directory", "git"} {
		out, _, err := invoke("snapshot", "--json", "--content", "--targets", "--source", source, root)
		if err != nil {
			t.Fatalf("snapshot %s: %v", source, err)
		}
		var s struct {
			Content, Targets struct {
				Status    string
				Omissions map[string]int64
			}
		}
		if err := json.Unmarshal([]byte(out), &s); err != nil {
			t.Fatal(err)
		}
		if s.Content.Status != "partial" || s.Content.Omissions["nonportable_path"] != 1 || s.Targets.Status != "partial" || s.Targets.Omissions["nonportable_path"] != 1 {
			t.Errorf("snapshot %s: content %+v, targets %+v", source, s.Content, s.Targets)
		}
	}
	// Other commands still read the directory.
	var stderr string
	out, stderr, err = invoke("analyze", "declarations", "--json", "--source", "directory", root)
	if err != nil || !strings.Contains(out, "C:/package.json") || strings.Contains(stderr, "nonportable_path") {
		t.Errorf("declarations: %v %q", err, stderr)
	}
}
