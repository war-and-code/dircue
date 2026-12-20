package registries

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPOMRepositoriesPreserveSectionsAndWithholdSecrets(t *testing.T) {
	c := mustParse(t, "nested/pom.xml", `<project xmlns="http://maven.apache.org/POM/4.0.0"><repositories><repository><id>central</id><url>https://user:secretpass@REPO.example/private-secret?key=query-secret#fragment-secret</url></repository></repositories><pluginRepositories><pluginRepository><id>plugin</id><url>${EXTERNAL_SECRET}</url></pluginRepository></pluginRepositories><profiles><profile><id>test</id><repositories><repository><id>test-repo</id><url>https://test.example/path-secret</url></repository></repositories></profile></profiles></project>`)
	if c.Ecosystem != "maven" || len(c.Declarations) != 4 {
		t.Fatalf("unexpected POM facts: %+v", c)
	}
	if d := c.Declarations[0]; d.Section != "repositories" || d.Endpoint.Origin != "https://repo.example" || d.Applicability != "unresolved" {
		t.Fatalf("repository: %+v", d)
	}
	if d := c.Declarations[1]; d.Section != "pluginRepositories" || d.Endpoint.Status != "unresolved" {
		t.Fatalf("plugin repository: %+v", d)
	}
	if d := c.Declarations[3]; d.Scope == nil || d.Scope.Value != "test" || d.Endpoint.Origin != "https://test.example" {
		t.Fatalf("profile: %+v", d)
	}
	encoded, _ := json.Marshal(c)
	for _, secret := range []string{"secretpass", "private-secret", "query-secret", "fragment-secret", "EXTERNAL_SECRET", "path-secret"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("leaked %s: %s", secret, encoded)
		}
	}
}

func TestPOMRejectsMalformedAndUnsupportedXML(t *testing.T) {
	for _, input := range []string{`<project><repositories>`, `<project xmlns="urn:unknown"/>`, `<!DOCTYPE project><project/>`} {
		c := mustParse(t, "pom.xml", input)
		if c.Status != "partial" || len(c.Declarations) != 0 || c.DeclarationCountComplete {
			t.Fatalf("accepted %s: %+v", input, c)
		}
	}
}

func TestMavenRejectsDuplicateExpandedAttributes(t *testing.T) {
	for _, tc := range []struct{ filename, root string }{{"pom.xml", "project"}, {"settings.xml", "settings"}} {
		for _, attrs := range []string{
			`xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:schemaLocation="secret-one" xsi:schemaLocation="secret-two"`,
			`xmlns:a="http://www.w3.org/2001/XMLSchema-instance" xmlns:b="http://www.w3.org/2001/XMLSchema-instance" a:schemaLocation="secret-one" b:schemaLocation="secret-two"`,
		} {
			c := mustParse(t, tc.filename, "<"+tc.root+" "+attrs+"/>")
			if c.Status != "partial" || c.SyntaxStatus != "invalid" || c.DeclarationCountComplete || len(c.Declarations) != 0 {
				t.Fatalf("duplicate attributes: %+v", c)
			}
			b, _ := json.Marshal(c)
			if strings.Contains(string(b), "secret") {
				t.Fatalf("leaked attribute: %s", b)
			}
		}
	}
}

func TestPOMRootRepositoryUnsupportedFieldsQualified(t *testing.T) {
	c := mustParse(t, "pom.xml", `<project><repositories><repository><id>central</id><url>https://repo.example</url><releases><enabled>false</enabled></releases></repository></repositories></project>`)
	if len(c.Declarations) != 1 || c.Omissions["unsupported_maven_registry_field"] == 0 || c.Status != "partial" {
		t.Fatalf("unqualified unsupported field: %+v", c)
	}
}
