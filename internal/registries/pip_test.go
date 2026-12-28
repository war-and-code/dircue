package registries

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestPipIndexDeclarationsWithholdSecrets(t *testing.T) {
	for _, tc := range []struct{ name, content string }{
		{"requirements.txt", "--index-url=https://user:password-secret@PIP.example/path-secret?query-secret#fragment-secret\n--extra-index-url ${ENV_SECRET}\n"},
		{"pip.conf", "[global]\nindex-url = https://user:password-secret@PIP.example/path-secret?query-secret#fragment-secret\nextra-index-url = ${ENV_SECRET}\n"},
	} {
		c := mustParse(t, tc.name, tc.content)
		if len(c.Declarations) != 2 || c.Declarations[0].Endpoint.Origin != "https://pip.example" || c.Declarations[1].Endpoint.Status != "unresolved" {
			t.Fatalf("%s: %+v", tc.name, c)
		}
		b, _ := json.Marshal(c)
		for _, s := range []string{"password-secret", "path-secret", "query-secret", "fragment-secret", "ENV_SECRET"} {
			if strings.Contains(string(b), s) {
				t.Fatalf("leaked %s: %s", s, b)
			}
		}
	}
}

func TestPipConfigMultilineAndCase(t *testing.T) {
	for _, input := range []string{
		"[global]\nEXTRA-INDEX-URL: https://u:password-secret@one.example/path-secret\n  https://two.example/query-secret\nINDEX-URL = https://three.example/fragment-secret\n",
		"[global]\nExtra-Index-Url =\n  https://u:password-secret@one.example/path-secret\n  https://two.example/query-secret\nINDEX-URL: https://three.example/fragment-secret\n",
	} {
		c := mustParse(t, "pip.conf", input)
		if c.Status != "complete" || len(c.Declarations) != 3 || c.Declarations[0].Endpoint.Origin != "https://one.example" || c.Declarations[1].Endpoint.Origin != "https://two.example" || c.Declarations[2].Endpoint.Origin != "https://three.example" {
			t.Fatalf("multiline config: %+v", c)
		}
		b, _ := json.Marshal(c)
		for _, secret := range []string{"password-secret", "path-secret", "query-secret", "fragment-secret"} {
			if strings.Contains(string(b), secret) {
				t.Fatalf("leaked %s: %s", secret, b)
			}
		}
	}
}

func TestPipConfigAmbiguousSyntaxQualified(t *testing.T) {
	for _, input := range []string{
		"[global]\nindex-url https://secret.example\n",
		"[global]\nindex-url = https://one.example\n  https://two.example\n",
		"[global]\nindex-url = https://one.example\nINDEX-URL: https://two.example\n",
	} {
		c := mustParse(t, "pip.conf", input)
		if c.Status != "partial" {
			t.Fatalf("unqualified config: %+v", c)
		}
	}
}

func TestPipRequirementsTabComment(t *testing.T) {
	c := mustParse(t, "requirements.txt", "--index-url https://one.example/path-secret\t# comment-secret\n")
	if c.Status != "complete" || len(c.Declarations) != 1 || c.Declarations[0].Endpoint.Origin != "https://one.example" {
		t.Fatalf("tab comment: %+v", c)
	}
	b, _ := json.Marshal(c)
	if strings.Contains(string(b), "secret") {
		t.Fatalf("leaked secret: %s", b)
	}
}
func TestPipSelectedIncludesAndCycle(t *testing.T) {
	inputs := map[string]string{"requirements.txt": "--index-url https://one.example/path\n-r sub/extra.in\n", "sub/extra.in": "--extra-index-url https://two.example/path\n-r ../requirements.txt\n", "not-selected.in": "--index-url https://ignored.example\n"}
	c, err := New(Source{Mode: "directory"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range inputs {
		name, content := name, content
		candidate := Candidate{Path: name, Size: int64(len(content)), Read: func(_ context.Context, max int64) ([]byte, int64, error) {
			return []byte(content), int64(len(content)), nil
		}}
		if err := c.AddSource(candidate); err != nil {
			t.Fatal(err)
		}
		if err := c.Add(candidate); err != nil {
			t.Fatal(err)
		}
	}
	report, err := c.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "partial" || len(report.Configurations) != 2 || report.Coverage.ReadFiles != 2 || report.Coverage.AdmittedFiles != 2 {
		t.Fatalf("coverage: %+v", report)
	}
	b, _ := json.Marshal(report)
	if !strings.Contains(string(b), "pip_include_cycle") || strings.Contains(string(b), "ignored.example") {
		t.Fatalf("cycle: %s", b)
	}
}

func TestPipIncludeOfSelectedConfigIsQualified(t *testing.T) {
	inputs := map[string]string{"requirements.txt": "-r pip.conf\n", "pip.conf": "--index-url https://missing.example\n"}
	c, err := New(Source{Mode: "directory"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range inputs {
		content := content
		f := Candidate{Path: name, Size: int64(len(content)), Read: func(context.Context, int64) ([]byte, int64, error) { return []byte(content), int64(len(content)), nil }}
		if err := c.AddSource(f); err != nil {
			t.Fatal(err)
		}
		if err := c.Add(f); err != nil {
			t.Fatal(err)
		}
	}
	r, err := c.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, cfg := range r.Configurations {
		if cfg.Path == "requirements.txt" {
			if cfg.Omissions["unsupported_pip_include_target"] != 1 || cfg.DeclarationCountComplete {
				t.Fatalf("unqualified include: %+v", cfg)
			}
			return
		}
	}
	t.Fatal("requirements missing")
}
