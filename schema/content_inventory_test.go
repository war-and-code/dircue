package schema_test

import (
	"bytes"
	"encoding/json"
	"strconv"

	"github.com/war-and-code/dircue/v2/internal/reportdiff"
	"os"
	"path/filepath"
	"testing"
)

func TestContentAndBudgetExports(t *testing.T) {
	root := t.TempDir()
	for p, data := range map[string]string{"a/package.json": "{}", "b/package.json": "{}", "c/pom.xml": "<project/>", "archive.jsonl": "{\"example\":42}\n", "invalid.jar": "PK\x03\x04", "a/package-lock.json": "{}", "b/package-lock.json": "{}", "a/.npmrc": "registry=https://example.com", "b/.npmrc": "registry=https://example.com"} {
		name := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, schema := compileExportPair(t, "content")
	value := exportCLIValue(t, "analyze", "content", "--source", "directory", "--tree-size", "1", "--artifacts", "--shapes", "--json", root).(map[string]any)
	if err := schema.Validate(value); err != nil {
		t.Fatal(err)
	}
	if value["overflow"] != true || value["status"] != "partial" || len(value["shapes"].([]any)) != 2 || len(value["artifacts"].([]any)) != 1 {
		t.Fatal(value)
	}
	_, profile := compileExportPair(t, "profile")
	v := exportCLIValue(t, "analyze", "all", "--source", "directory", "--declarations", "--declarations-per-ecosystem", "1", "--registries", "--registry-configurations-per-ecosystem", "1", "--lockfiles", "--lockfiles-per-ecosystem", "1", "--json", root).(map[string]any)
	if err := profile.Validate(v); err != nil {
		t.Fatal(err)
	}
	for module, field := range map[string]string{"declarations": "budget_omissions", "registries": "omissions_by_ecosystem", "lockfiles": "budget_omissions"} {
		if v[module].(map[string]any)[field] == nil {
			t.Fatalf("missing %s in %s", field, module)
		}
	}
}

// Exercise real reports over the old aggregate caps, including comparison's
// independent reader. A higher setting alone does not exercise coverage fields.
func TestExpandedEcosystemProfilesRoundTrip(t *testing.T) {
	root := t.TempDir()
	for i := range 257 {
		dir := filepath.Join(root, strconv.Itoa(i))
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		for name, data := range map[string]string{"package.json": "{}", "package-lock.json": `{"lockfileVersion":3,"packages":{"":{}}}`, ".npmrc": "registry=https://example.org/"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	v := exportCLIValue(t, "analyze", "all", "--source", "directory", "--registries", "--registry-configurations-per-ecosystem", "257", "--lockfiles", "--lockfiles-per-ecosystem", "257", "--json", root).(map[string]any)
	_, profile := compileExportPair(t, "profile")
	if err := profile.Validate(v); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	r, _, err := reportdiff.ReadEvidence(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if r.Lockfiles.Coverage.LockfilesRead != 257 || len(r.Registries.Configurations) != 257 {
		t.Fatal("expanded settings silently capped")
	}
	lock := v["lockfiles"].(map[string]any)
	delete(lock["limits"].(map[string]any), "ecosystem_pools")
	if profile.Validate(v) == nil {
		t.Fatal("accepted pooled counts in shared mode")
	}
}

func TestExpandedDeclarationSchema(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	v := exportCLIValue(t, "analyze", "declarations", "--source", "directory", "--declarations-per-ecosystem", "4097", "--json", root).(map[string]any)["declarations"].(map[string]any)
	p := v["projects"].([]any)
	for len(p) < 4097 {
		p = append(p, p[0])
	}
	v["projects"] = p
	_, decl := compileExportPair(t, "declarations")
	if err := decl.Validate(v); err != nil {
		t.Fatal(err)
	}
	delete(v, "ecosystem_budgets")
	if decl.Validate(v) == nil {
		t.Fatal("shared limit was relaxed")
	}
}
