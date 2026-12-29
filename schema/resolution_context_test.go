package schema_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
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
	build := func(patterns []string) mapdoc.ResolutionUnit {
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
	u := build([]string{"maven:org.example.*", "maven:unrelated"})
	if other := build([]string{"maven:unrelated", "maven:org.example.*", "maven:unrelated"}); !reflect.DeepEqual(u, other) {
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

func TestNamespaceUncertaintyAndDuplicates(t *testing.T) {
	for _, tc := range []struct {
		name, group, artifact, properties, status string
		matches                                   int
	}{
		{"duplicate", "org.example", "lib", "", "complete", 1},
		{"unresolved", "${external}", "lib", "", "partial", 0},
		{"override", "${prefix}", "lib", "<properties><prefix>org.example</prefix></properties><profiles><profile><properties><prefix>other</prefix></properties></profile></profiles>", "partial", 0},
		{"malformed", "org.example:extra", "lib", "", "partial", 0},
		{"different case", "ORG.example", "lib", "", "complete", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dep := "<dependency><groupId>" + tc.group + "</groupId><artifactId>" + tc.artifact + "</artifactId><version>1</version></dependency>"
			pom := "<project><artifactId>app</artifactId>" + tc.properties + "<dependencies>" + dep + dep + "</dependencies></project>"
			if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte(pom), 0600); err != nil {
				t.Fatal(err)
			}
			d, err := dircuemap.Build(t.Context(), root, dircuemap.Options{NamespacePatterns: []string{"maven:org.example"}})
			if err != nil {
				t.Fatal(err)
			}
			got := d.ResolutionUnits.Units[0].NamespaceEvidence
			if got.Status != tc.status || len(got.Matches) != tc.matches {
				t.Fatalf("namespace evidence: %+v", got)
			}
		})
	}
}

func TestResolutionContextRejectsContradictions(t *testing.T) {
	root := t.TempDir()
	pom := `<project><artifactId>app</artifactId>
	<repositories><repository><id>repo</id><url>https://example.org/path</url></repository></repositories>
	<profiles><profile><id>build</id></profile></profiles>
	<dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version>1</version></dependency></dependencies></project>`
	if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte(pom), 0600); err != nil {
		t.Fatal(err)
	}
	doc, err := dircuemap.Build(t.Context(), root, dircuemap.Options{NamespacePatterns: []string{"maven:g"}})
	if err != nil {
		t.Fatal(err)
	}
	_, compiled := compileExportPair(t, "map")
	for name, mutate := range map[string]func(*mapdoc.ResolutionUnit){
		"credential in origin":       func(u *mapdoc.ResolutionUnit) { u.PackageSources[0].Origin = "https://user:canary@example.org" },
		"path in origin":             func(u *mapdoc.ResolutionUnit) { u.PackageSources[0].Origin = "https://example.org/private" },
		"invalid status with origin": func(u *mapdoc.ResolutionUnit) { u.PackageSources[0].Status = "invalid" },
		"no origin":                  func(u *mapdoc.ResolutionUnit) { u.PackageSources[0].Origin = "" },
		"unknown condition state":    func(u *mapdoc.ResolutionUnit) { u.Conditions[0].State = "evaluated" },
		"malformed rule ID":          func(u *mapdoc.ResolutionUnit) { u.NamespaceEvidence.Matches[0].RuleID = strings.Repeat("z", 32) },
	} {
		t.Run(name, func(t *testing.T) {
			changed, err := mapdoc.Normalize(doc)
			if err != nil {
				t.Fatal(err)
			}
			mutate(&changed.ResolutionUnits.Units[0])
			if err := mapdoc.Validate(changed); err == nil {
				t.Error("saved map reader accepted contradictory evidence")
			}
			if err := compiled.Validate(exportJSONValue(t, changed)); err == nil {
				t.Error("map schema accepted contradictory evidence")
			}
		})
	}
}

func TestNamespacePatternsInputIsNotMutated(t *testing.T) {
	patterns := []string{"maven:z", "maven:a", "maven:z"}
	before := slices.Clone(patterns)
	_, err := dircuemap.Build(context.Background(), t.TempDir(), dircuemap.Options{NamespacePatterns: patterns})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(patterns, before) {
		t.Fatalf("input changed: %v", patterns)
	}
	if _, err := dircuemap.Build(context.Background(), t.TempDir(), dircuemap.Options{NamespacePatterns: []string{"maven:a,maven:b"}}); err == nil {
		t.Fatal("accepted comma-separated pattern")
	}
}

func TestMavenSettingsSourceRoundTrip(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"mod/pom.xml": `<project><groupId>g</groupId><artifactId>app</artifactId><version>1</version>
		<repositories><repository><id>r</id><name>Display only</name><releases><enabled>true</enabled></releases>
		<snapshots><enabled>false</enabled></snapshots><url>https://repo.example/path</url></repository></repositories></project>`,
		"settings.xml":          `<settings><mirrors><mirror><id>m</id><mirrorOf>*</mirrorOf><url>https://user:canary@mirror.example/private?x=canary</url></mirror></mirrors></settings>`,
		"mod/.mvn/settings.xml": `<settings><profiles><profile><id>x</id><pluginRepositories><pluginRepository><id>p</id><url>https://plugin.example/secret</url></pluginRepository></pluginRepositories></profile></profiles></settings>`,
		"module/settings.xml":   `<settings><mirrors><mirror><id>s</id><mirrorOf>*</mirrorOf><url>https://sibling.example</url></mirror></mirrors></settings>`,
	} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	doc, err := dircuemap.Build(t.Context(), root, dircuemap.Options{ResolutionUnits: true})
	if err != nil {
		t.Fatal(err)
	}
	_, compiled := compileExportPair(t, "map")
	if err := compiled.Validate(exportJSONValue(t, doc)); err != nil {
		t.Fatal(err)
	}
	raw, err := mapdoc.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := mapdoc.UnmarshalStrict(raw)
	if err != nil {
		t.Fatal(err)
	}
	u := saved.ResolutionUnits.Units[0]
	want := []mapdoc.PackageSource{
		{Path: "mod/.mvn/settings.xml", Section: "pluginRepositories", Origin: "https://plugin.example", Status: "origin"},
		{Path: "mod/pom.xml", Section: "repositories", Origin: "https://repo.example", Status: "origin"},
		{Path: "settings.xml", Section: "mirrors", Origin: "https://mirror.example", Status: "origin"},
	}
	if !slices.Equal(u.PackageSources, want) || strings.Contains(string(raw), "canary") {
		t.Fatalf("unexpected sources: %+v", u.PackageSources)
	}
	for _, c := range u.Conditions {
		if c.Code == "registry_evidence_incomplete" {
			t.Fatal(c)
		}
	}
	u.PackageSources[0].Section = "servers"
	if err := mapdoc.Validate(saved); err == nil {
		t.Fatal("accepted unsupported settings source section")
	}
	for _, tc := range []struct{ path, code, state string }{
		{"module/settings.xml", "maven_settings", "observed"},
		{"mod/config.xml", "maven_settings", "observed"},
		{"mod/settings.xml", "maven_wrapper", "observed"},
		{"mod/settings.xml", "maven_settings", "unresolved"},
	} {
		t.Run(tc.path+tc.code+tc.state, func(t *testing.T) {
			altered, err := mapdoc.UnmarshalStrict(raw)
			if err != nil {
				t.Fatal(err)
			}
			unit := &altered.ResolutionUnits.Units[0]
			unit.PackageSources[0].Path = tc.path
			unit.Conditions = append(unit.Conditions, mapdoc.ResolutionCondition{Path: tc.path, Code: tc.code, State: tc.state})
			if err := mapdoc.Validate(altered); err == nil {
				t.Fatal("accepted unrelated settings origin")
			}
		})
	}
}
