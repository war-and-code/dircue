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
