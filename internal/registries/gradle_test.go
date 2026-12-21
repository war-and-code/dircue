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

func TestGradleRejectsComputedLiteralPrefix(t *testing.T) {
	for _, expression := range []string{`"https://one.example" ?: compute()`, `"https://one.example" as URI`, `uri("https://one.example") ?: compute()`, "\"https://one.example\"\n ?: compute()"} {
		c := mustParse(t, "build.gradle.kts", `repositories { maven { url = `+expression+` } }`)
		if len(c.Declarations) != 0 || c.Status != "partial" {
			t.Fatalf("accepted computed expression %q: %+v", expression, c)
		}
	}
	c := mustParse(t, "build.gradle", "repositories { maven {\n url = 'https://one.example'\n name = 'repo'\n} }")
	if len(c.Declarations) != 1 || c.Declarations[0].Endpoint.Origin != "https://one.example" {
		t.Fatalf("literal: %+v", c)
	}
}

func TestGradleRepositoryLiteralContext(t *testing.T) {
	for _, declaration := range []string{`def url = "https://wrong.example"`, `val url = "https://wrong.example"`, `var /* comment */ url = "https://wrong.example"`, `other.url = "https://wrong.example"`, "url\n uri(\"https://wrong.example\")"} {
		c := mustParse(t, "build.gradle.kts", `repositories { maven { `+declaration+` } }`)
		if len(c.Declarations) != 0 || c.Status != "partial" {
			t.Fatalf("accepted non-property assignment %q: %+v", declaration, c)
		}
	}
	for _, source := range []string{
		"repositories { maven { url =\n uri(\n \"https://repo.example/path-secret\"\n )\n } }",
		"repositories { maven\n { url /* comment\n */ = /* comment\n */ uri ( \"https://repo.example/path-secret\" ) } }",
		"repositories { maven { url = \"https://repo.example/path-secret\"\n otherCall() } }",
	} {
		c := mustParse(t, "build.gradle.kts", source)
		if len(c.Declarations) != 1 || c.Declarations[0].Endpoint.Origin != "https://repo.example" {
			t.Fatalf("lost supported declaration: %+v", c)
		}
	}
	for _, suffix := range []string{" /* comment\n */ ?: other", "\n /*comment*/ + other"} {
		c := mustParse(t, "build.gradle.kts", `repositories { maven { url = "https://repo.example"`+suffix+` } }`)
		if len(c.Declarations) != 0 || c.Status != "partial" {
			t.Fatalf("accepted computed value: %+v", c)
		}
	}
}

func TestGradleDivisionCommentsAndSlashy(t *testing.T) {
	for _, src := range []string{
		`val cpus = Runtime.getRuntime().availableProcessors() / 2
repositories { maven { url = uri("https://repo.example/path-secret") } }`,
		`/* outer /* repositories { maven { url = "https://fake.example" } } */ outer */
repositories { maven { url = uri("https://repo.example") } }`,
	} {
		c := mustParse(t, "build.gradle.kts", src)
		if len(c.Declarations) != 1 || c.Declarations[0].Endpoint.Origin != "https://repo.example" {
			t.Fatalf("script: %+v", c)
		}
	}
	for _, expression := range []string{`def load = cpus / 2`, `def load = Runtime.getRuntime().availableProcessors() / 2`, `def text = /repositories { maven { url = "https:\/\/fake.example" } }/`} {
		c := mustParse(t, "build.gradle", expression+"\n"+`repositories { maven { url = "https://repo.example" } }`)
		if c.Status != "complete" || len(c.Declarations) != 1 || c.Declarations[0].Endpoint.Origin != "https://repo.example" {
			t.Fatalf("%s: %+v", expression, c)
		}
	}
	for _, src := range []string{`println /repositories { maven { url = "https://fake.example" } }/`, `def text = $/repositories { maven { url = "https://fake.example" } }/$`} {
		c := mustParse(t, "build.gradle", src)
		if len(c.Declarations) != 0 || c.Status != "partial" {
			t.Fatalf("unsafe script: %+v", c)
		}
	}
}

func TestGradleGroovyReturnDivision(t *testing.T) {
	for _, expr := range []string{
		`def calc(cpus) { return cpus / 2 }`,
		"def calc(cpus, divisor) { return cpus / divisor;\n}",
		`def calc(cpus) { throw cpus / 2 }`,
	} {
		c := mustParse(t, "build.gradle", expr+"\n"+`repositories { maven { url = "https://repo.example" } }`)
		if c.Status != "complete" || len(c.Declarations) != 1 || c.Declarations[0].Endpoint.Origin != "https://repo.example" {
			t.Fatalf("%s: %+v", expr, c)
		}
	}
	for _, expr := range []string{
		`def calc() { return println /2; repositories { maven { url = "https:\/\/fake.example" } }/; def v = 2 / 2 }`,
		`def calc() { return println /repositories { maven { url = "https:\/\/fake.example" } }/ }`,
		`def calc() { return $/repositories { maven { url = "https://fake.example" } }/$ }`,
	} {
		c := mustParse(t, "build.gradle", expr+"\n"+`repositories { maven { url = "https://repo.example" } }`)
		if c.Status != "partial" || len(c.Declarations) != 0 {
			t.Fatalf("accepted %s: %+v", expr, c)
		}
	}
}
