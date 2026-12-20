package schema_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/dircuemap"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

func TestResolutionContext(t *testing.T) {
	root := t.TempDir()
	paths := map[string]string{"pom.xml": `<project><groupId>org.sample</groupId><artifactId>a</artifactId><version>${revision}</version>
 <repositories><repository><id>repo</id><url>https://user:canary@example.org/secret?token=canary</url></repository></repositories>
 <dependencies>
 <dependency><groupId>org.example.lib</groupId><artifactId>a</artifactId><version>[1,2)</version></dependency>
 <dependency><groupId>org.example</groupId><artifactId>b</artifactId><version>2</version></dependency>
 <dependency><groupId>org.examples.lib</groupId><artifactId>c</artifactId><version>3</version></dependency>
 </dependencies>
 <profiles><profile><id>optional</id><activation><property><name>canary</name></property><os><name>canary</name></os><jdk>canary</jdk><file><exists>canary</exists></file><activeByDefault>true</activeByDefault></activation></profile></profiles>
 <build><plugins><plugin><artifactId>plug</artifactId><extensions>true</extensions></plugin></plugins></build>
 <properties><release>${env.X}</release></properties></project>`,
		"mvnw": "canary", ".mvn/extensions.xml": "canary", ".mvn/maven.config": "canary", ".mvn/wrapper/maven-wrapper.properties": "canary"}
	for name, text := range paths {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, schema := compileExportPair(t, "map")
	build := func(patterns string) mapdoc.ResolutionUnit {
		t.Helper()
		opts := dircuemap.DefaultOptions()
		opts.NamespacePatterns = patterns
		d, err := dircuemap.Build(context.Background(), root, opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(exportJSONValue(t, d)); err != nil {
			t.Fatal(err)
		}
		u := d.ResolutionUnits.Units[0]
		raw, _ := json.Marshal(u)
		if strings.Contains(string(raw), "canary") {
			t.Fatal("leaked configuration")
		}
		return u
	}
	u := build("maven:org.example.*,maven:unrelated")
	if other := build("maven:unrelated,maven:org.example.*,maven:unrelated"); !reflect.DeepEqual(u, other) {
		t.Fatal("rule order affected evidence")
	}
	if len(u.NamespaceEvidence.Matches) != 1 || u.NamespaceEvidence.Matches[0].Coordinate != "org.example.lib:a:[1,2)" {
		t.Fatalf("unexpected namespace matches: %+v", u.NamespaceEvidence)
	}
	codes := map[string]bool{}
	for _, c := range u.Conditions {
		codes[c.Code] = true
	}
	for _, code := range []string{"maven_wrapper", "maven_wrapper_properties", "maven_extensions", "maven_config", "maven_plugin_extensions", "maven_activation_default", "maven_activation_file", "maven_activation_jdk", "maven_activation_os", "maven_activation_property", "maven_environment_reference", "maven_ci_property", "maven_version_range"} {
		if !codes[code] {
			t.Errorf("missing %s in %v", code, codes)
		}
	}
	if len(u.PackageSources) != 1 || u.PackageSources[0].Origin != "https://example.org" {
		t.Errorf("bad origin: %+v", u.PackageSources)
	}
}
