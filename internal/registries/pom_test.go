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
	c := mustParse(t, "pom.xml", `<project><repositories><repository><id>central</id><url>https://repo.example</url><mystery>unknown</mystery></repository></repositories></project>`)
	if len(c.Declarations) != 1 || c.Omissions["unsupported_maven_registry_field"] == 0 || c.Status != "partial" {
		t.Fatalf("unqualified unsupported field: %+v", c)
	}
}

func TestPOMEncodingsAndUnrelatedConfiguration(t *testing.T) {
	for _, src := range []string{
		"\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"UTF-8\"?><project><repositories><repository><id>central</id><url>https://repo.example</url></repository></repositories></project>",
		"<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><project><name>caf\xe9</name><repositories><repository><id>central</id><url>https://repo.example</url></repository></repositories></project>",
		"<?xml version=\"1.0\" encoding=\"US-ASCII\"?><project><repositories><repository><id>central</id><url>https://repo.example</url></repository></repositories></project>",
		`<project><build><configuration combine.children="append"><x:task xmlns:x="urn:foreign"/></configuration></build><profiles><profile><id>dev</id><dependencies/><build/><modules/><repositories><repository><id>central</id><url>https://repo.example</url></repository></repositories></profile></profiles></project>`,
	} {
		c := mustParse(t, "pom.xml", src)
		if c.Status != "complete" || len(c.Declarations) == 0 {
			t.Fatalf("POM: %+v", c)
		}
	}
	for _, src := range []string{`<project><repositories><x:repository xmlns:x="urn:evil"><url>https://evil.example</url></x:repository></repositories></project>`, `<project><repositories><repository><id>central</id><url>https://repo.example</url></repository></repositories><build><broken></build></project>`} {
		c := mustParse(t, "pom.xml", src)
		if c.Status != "partial" || len(c.Declarations) != 0 {
			t.Fatalf("unsafe POM: %+v", c)
		}
	}
}

func TestMavenRejectsMalformedEncodings(t *testing.T) {
	for _, src := range []string{
		"<?xml version=\"1.0\" encoding=\"US-ASCII\"?><project>\xff</project>",
		"\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><project/>",
		"\xff\xfe<",
		"<?xml version=\"1.0\" encoding=\"UTF-8\"?><project>\xff</project>",
	} {
		for _, filename := range []string{"pom.xml", "settings.xml"} {
			c := mustParse(t, filename, src)
			if c.Status != "partial" || c.DeclarationCountComplete || len(c.Declarations) != 0 {
				t.Fatalf("accepted malformed encoding in %s: %+v", filename, c)
			}
		}
	}
}

func TestPOMStandardRepositoryMetadata(t *testing.T) {
	for _, repo := range []string{
		`<repositories><repository><id>r</id><name>Corporate</name><layout>default</layout><url>https://example.org</url>
		<releases><enabled>true</enabled><updatePolicy>daily</updatePolicy><checksumPolicy>warn</checksumPolicy></releases>
		<snapshots><enabled>false</enabled></snapshots></repository></repositories>`,
		`<profiles><profile><id>p</id><pluginRepositories><pluginRepository><id>r</id><name>Plugin</name>
		<url>https://example.org</url><snapshots><enabled>${flag}</enabled></snapshots>
		</pluginRepository></pluginRepositories></profile></profiles>`,
	} {
		c := mustParse(t, "pom.xml", "<project>"+repo+"</project>")
		if c.Status != "complete" || !c.DeclarationCountComplete || len(c.Declarations) == 0 {
			t.Fatalf("standard metadata: %+v", c)
		}
		d := c.Declarations[len(c.Declarations)-1]
		if d.Endpoint == nil || d.Endpoint.Origin != "https://example.org" || d.Applicability != "unresolved" {
			t.Fatalf("unexpected repository: %+v", d)
		}
	}
}

func TestMavenCredentialLikeLabels(t *testing.T) {
	c := mustParse(t, "settings.xml", `<settings><profiles><profile><id>ghp_CANARY_PROFILE</id><repositories><repository><id>ghp_CANARY_ID</id><url>https://example.test/</url></repository></repositories></profile><profile><id>corporate</id></profile></profiles></settings>`)
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "CANARY") || !strings.Contains(string(data), "corporate") || !strings.Contains(string(data), "https://example.test") {
		t.Fatal("sensitive registry label retained or ordinary declaration lost")
	}
}
