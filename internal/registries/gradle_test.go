package registries

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGradleLiteralRepositories(t *testing.T) {
	c := mustParse(t, "settings.gradle.kts", `// maven { url = "https://comment-secret.example" }
 dependencyResolutionManagement { repositories {
 maven { url = uri("https://user:password-secret@packages.example/path-secret?query-secret#fragment-secret") }
 maven { url = uri("https://${ENV_SECRET}/path") }
 } }`)
	if len(c.Declarations) != 2 {
		t.Fatalf("declarations: %+v", c)
	}
	if d := c.Declarations[0]; d.Endpoint.Origin != "https://packages.example" || d.Scope.Value != "dependencyResolutionManagement repositories" || d.Applicability != "unresolved" {
		t.Fatalf("literal: %+v", d)
	}
	if c.Declarations[1].Endpoint.Status != "unresolved" {
		t.Fatalf("dynamic: %+v", c.Declarations[1])
	}
	b, _ := json.Marshal(c)
	for _, secret := range []string{"comment-secret", "password-secret", "path-secret", "query-secret", "fragment-secret", "ENV_SECRET"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("leaked %s: %s", secret, b)
		}
	}
}

func TestGradleMalformedAndComputedRepository(t *testing.T) {
	for _, src := range []string{`repositories { maven { url = uri("https://x.example") + suffix } }`, `repositories { maven { url = compute() } }`} {
		c := mustParse(t, "build.gradle", src)
		if len(c.Declarations) != 0 || c.Status != "partial" {
			t.Fatalf("computed URL accepted: %+v", c)
		}
	}
	c := mustParse(t, "build.gradle", `repositories { maven { url = "unclosed }`)
	if c.SyntaxStatus != "unsupported" || len(c.Declarations) != 0 {
		t.Fatalf("unterminated: %+v", c)
	}
}
