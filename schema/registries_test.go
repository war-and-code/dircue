package schema_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v5"
	"github.com/war-and-code/dircue/v2/internal/cli"
)

func TestRegistriesSchema(t *testing.T) {
	s, err := jsonschema.Compile("profile.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".npmrc"), []byte("@example:registry=https://npm.example.test/private\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"analyze", "registries"}, {"analyze", "registries", "--discovery"}, {"analyze", "all", "--registries"}, {"analyze", "registries", "--max-file-bytes", "1"}, {"analyze", "registries", "--tree-size", "1"}} {
		var out, stderr bytes.Buffer
		args = append(args, "--source", "directory", "--json", root)
		if err := cli.Execute(context.Background(), args, &out, &stderr); err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := json.Unmarshal(out.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		if err := s.Validate(v); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out.String())
		}
		for _, version := range []string{"1.0.0", "1.1.0", "1.2.0"} {
			v["schema_version"] = version
			if err := s.Validate(v); err == nil {
				t.Fatalf("older schema %s accepted registry declarations", version)
			}
		}
		v["schema_version"] = "1.3.0"
		r := v["registries"].(map[string]any)
		r["raw_configuration"] = "sensitive"
		if err := s.Validate(v); err == nil {
			t.Fatal("unexpected raw configuration field accepted")
		}
		delete(r, "raw_configuration")
		scope := r["scope"].(map[string]any)
		scope["network_access"] = true
		if err := s.Validate(v); err == nil {
			t.Fatal("unsupported network capability accepted")
		}
		scope["network_access"] = false
		source := r["source"].(map[string]any)
		source["consistency"] = "selected_git_tree"
		if err := s.Validate(v); err == nil {
			t.Fatal("directory cannot claim selected Git identity")
		}
		source["consistency"] = "live_directory"
		for _, item := range r["configurations"].([]any) {
			cfg := item.(map[string]any)
			for _, row := range cfg["declarations"].([]any) {
				d := row.(map[string]any)
				ep := d["endpoint"].(map[string]any)
				original := ep["origin"]
				for _, bad := range []string{"https://host/private", "https://user:pass@host", "https://host?token=secret", "https://host#secret"} {
					ep["origin"] = bad
					if err := s.Validate(v); err == nil {
						t.Fatal("non-origin URL accepted:", bad)
					}
				}
				ep["origin"] = original
				ep["status"] = "unresolved"
				if err := s.Validate(v); err == nil {
					t.Fatal("unresolved endpoint retained origin")
				}
				ep["status"] = "origin"
				label := d["scope"].(map[string]any)
				label["status"] = "omitted"
				if err := s.Validate(v); err == nil {
					t.Fatal("omitted identifier retained its value")
				}
				label["status"] = "qualified_identifier"
			}
		}
		delete(v, "registries")
		delete(v, "discovery")
		if err := s.Validate(v); err == nil {
			t.Fatal("new schema accepted no enabled development module")
		}
	}
}

func TestRegistrySourceAdaptersValidateSchema(t *testing.T) {
	s, err := jsonschema.Compile("profile.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	inputs := map[string]string{"pom.xml": `<project><repositories><repository><id>main</id><url>https://pom.example/private</url></repository></repositories></project>`, "settings.gradle.kts": `dependencyResolutionManagement { repositories { maven { url = uri("https://gradle.example/private") } } }`, "requirements.txt": "--index-url https://python.example/private\n-r other.in\n", "other.in": "--extra-index-url https://extra.example/private\n", "pip.conf": "[global]\nindex-url = https://pip.example/private\n"}
	for name, content := range inputs {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var out, stderr bytes.Buffer
	if err := cli.Execute(context.Background(), []string{"analyze", "registries", "--source", "directory", "--json", root}, &out, &stderr); err != nil {
		t.Fatalf("%v %s", err, stderr.String())
	}
	var value any
	if err := json.Unmarshal(out.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(value); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
}
