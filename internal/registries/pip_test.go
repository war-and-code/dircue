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
