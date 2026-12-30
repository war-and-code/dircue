package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/dependencydelta"
	"github.com/war-and-code/dircue/v2/schema"
)

func TestSnapshotComparisonCLI(t *testing.T) {
	root, out := t.TempDir(), t.TempDir()
	put := func(p, s string) string {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	jsonFile := func(name, body string) string { return put(filepath.Join(out, name+".json"), body) }
	ctx := jsonFile("context", `[{"kind":"member","id":"package.json","scope":"production","sha256":"`+strings.Repeat("a", 64)+`"}]`)
	snap := func(name, source string) string {
		t.Helper()
		put(filepath.Join(root, "package.json"), source)
		raw, stderr, err := invoke("snapshot", "--source", "directory", "--targets", "--target-rows", "8", "--context-file", ctx, "--selection-sha256", strings.Repeat("f", 64), root)
		if err != nil {
			t.Fatalf("%s: %v", stderr, err)
		}
		return jsonFile(name, raw)
	}
	put(filepath.Join(root, "Dockerfile"), "FROM scratch")
	put(filepath.Join(root, "lib.jar"), "base")
	base := snap("base", `{"name":"app","dependencies":{"before":"1","lib":"1"}}`)
	put(filepath.Join(root, "lib.jar"), "head")
	head := snap("head", `{"name":"app","dependencies":{"after":"2","lib":"2"},"scripts":{"install":"SECRET_MARKER"}}`)
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	raw, stderr, err := invoke("compare", base, head, "--json")
	if err != nil || stderr != "" || strings.Contains(raw, "SECRET_MARKER") {
		t.Fatalf("%v %s", err, stderr)
	}
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateSnapshotComparison(value); err != nil {
		t.Fatal(err)
	}
	var r dircuemap.SnapshotComparison
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatal(err)
	}
	d := r.ResolutionUnits.Units[0].DependencyDelta
	if d.Coverage != "partial" || len(d.StructuralChanges) == 0 || len(d.Changed) != 1 || len(d.Added) != 1 || len(d.Removed) != 1 || r.Contexts.Entries[0].Status != "equal" {
		t.Fatal(r)
	}
	for _, args := range [][]string{{"compare", base, head}, {"compare", "--markdown", base, head}} {
		md, _, err := invoke(args...)
		if err != nil || strings.Contains(md, "SECRET_MARKER") {
			t.Fatal(err)
		}
		for _, want := range []string{"## Snapshot comparison", "3 targets retained, 0 omitted", "selection `" + strings.Repeat("f", 64) + "`", "Changed", "Added", "Removed", "Structural", "lib.jar", "Byte identity complete · inspection partial", "build context unknown", "Generation contexts"} {
			if !strings.Contains(md, want) {
				t.Errorf("missing %q in %s", want, md)
			}
		}
	}
	profile, other := compareReports(t)
	for _, args := range [][]string{{"compare", profile, head}, {"compare", base, profile}, {"compare", base, head, "--markdown", "--json"}, {"compare", profile, other, "--markdown"}, {"compare", base, jsonFile("bad", `{"kind":"snapshot","kind":"snapshot","secret":"SECRET_MARKER"}`)}} {
		body, stderr, err := invoke(args...)
		if err == nil || body != "" || strings.Contains(stderr+err.Error(), "SECRET_MARKER") {
			t.Errorf("invalid invocation %v: %v", args, err)
		}
	}
}

func TestSnapshotInventoryFlagValidation(t *testing.T) {
	p := t.TempDir()
	ctx := filepath.Join(p, "bad.json")
	if err := os.WriteFile(ctx, []byte("[{}]"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, flags := range [][]string{
		{"--target-rows", "1"}, {"--target-file-bytes", "0"}, {"--targets", "--target-output-bytes", "1"}, {"--targets", "--target-hash-bytes", "-1"},
		{"--selection-sha256", "bad"}, {"--context-file", p}, {"--context-file", ctx}, {"--context-file", filepath.Join(p, "missing")}, {"--context-file="},
	} {
		if out, _, err := invoke(append([]string{"snapshot", p}, flags...)...); err == nil || out != "" {
			t.Errorf("accepted %v", flags)
		}
	}
	if s := evidenceLabel("a`\n# Heading\u202e"); s != "`a‵ # Heading `" {
		t.Errorf("unsafe Markdown %q", s)
	}
}

func TestSnapshotMarkdownDeclarationCondition(t *testing.T) {
	d := dependencydelta.Declaration{Manifest: "pom.xml", Key: "org.example:demo"}
	if label := declarationLabel(d); strings.Contains(label, "condition=") {
		t.Fatalf("ordinary declaration marked conditional: %s", label)
	}
	d.Condition = "condition-present; expression-withheld"
	if label := declarationLabel(d); !strings.Contains(label, "condition="+d.Condition) {
		t.Fatalf("condition marker missing: %s", label)
	}
}
