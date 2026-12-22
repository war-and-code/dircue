package schema_test

import (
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
