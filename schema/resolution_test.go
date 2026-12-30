package schema_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/mapdiff"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestResolutionInventoryAndComparison(t *testing.T) {
	root := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	parent := "<project><groupId>org.example</groupId><artifactId>parent</artifactId><version>1</version><modules><module>a</module></modules><dependencyManagement><dependencies><dependency><groupId>org.example</groupId><artifactId>platform</artifactId><version>1</version><type>pom</type><scope>import</scope></dependency></dependencies></dependencyManagement></project>"
	child := "<project><parent><groupId>org.example</groupId><artifactId>parent</artifactId><version>1</version></parent><artifactId>a</artifactId><dependencies><dependency><groupId>org.example</groupId><artifactId>helper</artifactId><version>3</version><scope>test</scope><optional>true</optional></dependency></dependencies></project>"
	write("pom.xml", parent)
	write("a/pom.xml", child)
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "reactor"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %s: %v", b, err)
		}
	}
	_, compiled := compileExportPair(t, "map")
	_, compareSchema := compileExportPair(t, "map-compare")
	build := func(mode string, workers int) mapdoc.Document {
		t.Helper()
		opts := dircuemap.DefaultOptions()
		opts.ResolutionUnits = true
		opts.Workers = workers
		opts.Source = mode
		doc, err := dircuemap.Build(context.Background(), root, opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := compiled.Validate(exportJSONValue(t, doc)); err != nil {
			t.Fatal(err)
		}
		if doc.ResolutionUnits == nil || len(doc.ResolutionUnits.Units) != 1 {
			t.Fatalf("unexpected grouping: %+v", doc.ResolutionUnits)
		}
		return doc
	}
	before := build("git", 1)
	t.Run("complete inventory with omissions", func(t *testing.T) {
		v := exportJSONValue(t, before).(map[string]any)
		v["resolution_units"].(map[string]any)["omitted_manifests"] = 1
		if compiled.Validate(v) == nil {
			t.Fatal("schema accepted incomplete inventory as complete")
		}
	})
	for name, mutate := range map[string]func(map[string]any){
		"absolute root":                       func(u map[string]any) { u["root"] = "/outside" },
		"absolute member":                     func(u map[string]any) { u["members"].([]any)[0] = "/outside" },
		"absolute input":                      func(u map[string]any) { u["inputs"].([]any)[0].(map[string]any)["path"] = "/outside" },
		"complete input missing digest":       func(u map[string]any) { delete(u["inputs"].([]any)[0].(map[string]any), "sha256") },
		"partial input with digest":           func(u map[string]any) { u["inputs"].([]any)[0].(map[string]any)["status"] = "partial" },
		"complete fingerprint missing digest": func(u map[string]any) { delete(u["fingerprint"].(map[string]any), "digest") },
		"partial fingerprint with digest":     func(u map[string]any) { u["fingerprint"].(map[string]any)["status"] = "partial" },
	} {
		t.Run(name, func(t *testing.T) {
			v := exportJSONValue(t, before).(map[string]any)
			u := v["resolution_units"].(map[string]any)["units"].([]any)[0].(map[string]any)
			mutate(u)
			if err := compiled.Validate(v); err == nil {
				t.Fatal("schema accepted invalid resolution")
			}
		})
	}
	u := before.ResolutionUnits.Units[0]
	if u.Fingerprint.Status != "complete" || len(u.Members) != 2 || len(u.Inputs) != 2 || u.Inputs[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(child))) {
		t.Fatalf("bad reactor: %+v", u)
	}
	var optional, bom bool
	for _, n := range before.Nodes {
		for _, f := range n.Facts {
			if f.Name == "maven-dependency" && f.Properties["maven_scope"] == "test" && f.Properties["maven_optional"] == "true" {
				optional = true
			}
			if f.Name == "maven-bom-import" && f.Value == "org.example:platform:1" {
				bom = true
			}
		}
	}
	if !optional || !bom {
		t.Fatalf("missing qualifiers: optional=%v bom=%v", optional, bom)
	}
	write("README.md", "independent")
	after := build("directory", 3)
	if !reflect.DeepEqual(before.ResolutionUnits, after.ResolutionUnits) {
		t.Fatalf("source or worker drift: %+v, %+v", before.ResolutionUnits, after.ResolutionUnits)
	}
	compare := func(next mapdoc.Document, want string) mapdiff.Report {
		t.Helper()
		r, err := mapdiff.Compare(before, next)
		if err != nil {
			t.Fatal(err)
		}
		if err := compareSchema.Validate(exportJSONValue(t, r)); err != nil {
			t.Fatal(err)
		}
		if r.ResolutionUnits == nil || len(r.ResolutionUnits.Units) != 1 || r.ResolutionUnits.Units[0].Status != want {
			t.Fatalf("want %s: %+v", want, r.ResolutionUnits)
		}
		return r
	}
	compare(after, "unchanged")
	write("a/pom.xml", child+"\n")
	after = build("directory", 2)
	r := compare(after, "changed")
	if paths := r.ResolutionUnits.Units[0].Inputs; len(paths) != 1 || paths[0].Path != "a/pom.xml" {
		t.Fatal(paths)
	}
	if !reflect.DeepEqual(before.ResolutionUnits, build("git", 2).ResolutionUnits) {
		t.Fatal("dirty files affected selected commit")
	}
	after.ResolutionUnits.RuleSet = "other"
	compare(after, "unmappable")
	after.ResolutionUnits.Units[0].Inputs[0].SHA256 = fmt.Sprintf("%064d", 1)
	if mapdoc.Validate(after) == nil {
		t.Fatal("accepted inconsistent fingerprint")
	}
	after.ResolutionUnits = nil
	if !compare(after, "unmappable").ResolutionUnits.Uncertain {
		t.Fatal("legacy map established equality")
	}
}

func TestUnassignedComparisonSchema(t *testing.T) {
	root := t.TempDir()
	build := func(content string) mapdoc.Document {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "poetry.lock"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		doc, err := dircuemap.Build(t.Context(), root, dircuemap.Options{Source: "directory", ResolutionUnits: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(doc.ResolutionUnits.Unassigned) != 1 || doc.ResolutionUnits.Unassigned[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(content))) {
			t.Fatalf("missing unassigned identity: %+v", doc.ResolutionUnits)
		}
		return doc
	}
	a, b := build("before"), build("after")
	_, compareSchema := compileExportPair(t, "map-compare")
	for _, head := range []mapdoc.Document{a, b} {
		report, err := mapdiff.Compare(a, head)
		if err != nil {
			t.Fatal(err)
		}
		if err := compareSchema.Validate(exportJSONValue(t, report)); err != nil {
			t.Fatal(err)
		}
		rows := report.ResolutionUnits.Unmappable
		if !report.ResolutionUnits.Uncertain || len(rows) != 1 || rows[0].Path != "poetry.lock" || rows[0].Reason != "unowned_lockfile" {
			t.Fatalf("unexpected map comparison: %+v", report.ResolutionUnits)
		}
	}
}
