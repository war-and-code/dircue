package dircuemap_test

import (
	"bytes"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func TestSnapshotWithholdsNuGetIDLists(t *testing.T) {
	opts := snapshotOptions()
	opts.Projects = true
	data := saveFixture(t, map[string]string{
		"App.csproj": `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="A;B" Version="1.0.0"/><PackageReference Include="Single" Version="1.0.0"/></ItemGroup></Project>`,
	}, opts)
	s, err := dircuemap.ReadSnapshot(data)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("A;B")) || !bytes.Contains(data, []byte("nuget-id-list-withheld")) {
		t.Fatal("the ID list survived as one package or its diagnostic was omitted")
	}
	links := s.Map.ResolutionUnits.Units[0].NuGetLinks
	if links == nil || links.Status != "partial" || len(links.Links) != 1 || links.Links[0].PackageID != "Single" {
		t.Fatalf("expected partial links with the unrelated package retained: %+v", links)
	}
}

func TestSnapshotWithholdsCredentialBearingVersions(t *testing.T) {
	opts := snapshotOptions()
	opts.Projects = true
	opts.Map.NamespacePatterns = []string{"maven:org.example", "gradle:org.example"}
	data := saveFixture(t, map[string]string{
		"pom.xml": `<project><groupId>g</groupId><artifactId>app</artifactId><version>password=SECRET_ROOT</version>
        <properties><lib.version>ghp_SECRET_RESOLVED</lib.version></properties><dependencies>
        <dependency><groupId>org.example</groupId><artifactId>lib</artifactId><version>password=SECRET_DEP</version></dependency>
        <dependency><groupId>org.example</groupId><artifactId>other</artifactId><version>${lib.version}</version></dependency>
        <dependency><groupId>org.example</groupId><artifactId>sk-normal</artifactId><version>1.2.3</version></dependency>
        </dependencies></project>`,
		"App.csproj":                `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="Bad" Version="token=SECRET_REF"/><PackageReference Include="Good" Version="1.0.0"/></ItemGroup></Project>`,
		"global.json":               `{"sdk":{"version":"password=SECRET_SDK"}}`,
		"packages.lock.json":        `{"version":1,"dependencies":{"net8.0":{"Good":{"type":"Direct","requested":"[1.0.0, )","resolved":"token=SECRET_LOCK"}}}}`,
		"package.json":              `{"name":"app","dependencies":{"dep":"password=SECRET_NPM","plain":"^1.0.0"}}`,
		"requirements.txt":          "hidden==ghp_SECRET_PY\nFlask==3.0.0\n",
		"Cargo.toml":                "[package]\nname='example'\nversion='1.0.0'\n[dependencies]\nfoo='password=SECRET_RUST1'\n",
		"build.gradle":              "dependencies {\n  implementation 'org.example:foo:ghp_SECRET_GRADLE'\n}\n",
		"gradle/libs.versions.toml": "[libraries]\nlib='org.example:foo:token=SECRET_CATALOG'\n",
	}, opts)
	if bytes.Contains(data, []byte("SECRET_")) || !bytes.Contains(data, []byte("version-withheld")) {
		t.Fatal("sensitive declaration retained or qualification missing")
	}
	for _, value := range []string{"org.example:sk-normal:1.2.3", "plain@^1.0.0", "Flask==3.0.0", "Good@1.0.0"} {
		if !bytes.Contains(data, []byte(value)) {
			t.Errorf("unrelated declaration removed: %s", value)
		}
	}
}
