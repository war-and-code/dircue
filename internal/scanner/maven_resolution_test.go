package scanner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func scanMavenUnits(t *testing.T, root, source string, workers int) *mapdoc.ResolutionReport {
	t.Helper()
	r, err := Scan(t.Context(), root, Options{Source: source, Workers: workers, ResolutionUnits: true})
	if err != nil {
		t.Fatal(err)
	}
	if r.ResolutionUnits == nil || !r.ResolutionUnits.InventoryComplete {
		t.Fatalf("inventory: %+v", r.ResolutionUnits)
	}
	return r.ResolutionUnits
}

func TestMavenDefaultParentLookup(t *testing.T) {
	const coords = "<groupId>org</groupId><artifactId>parent</artifactId><version>1</version>"
	for _, tc := range []struct {
		manifest, lookup, reason string
		complete                 bool
	}{
		{"pom.xml", "", "parent_outside_inventory", true},
		{"app/pom.xml", "", "repository_parent", true},
		{"app/pom.xml", "<relativePath/>", "repository_parent", true},
		{"app/pom.xml", "<relativePath>../pom.xml</relativePath>", "local_target_uninspected", false},
		{"pom.xml", "<relativePath>../pom.xml</relativePath>", "conditional_or_unresolved_reference", false},
	} {
		root, _, _ := gitFixture(t, map[string]string{tc.manifest: "<project><parent>" + coords + tc.lookup + "</parent><artifactId>app</artifactId></project>"})
		r := scanMavenUnits(t, root, "git", 1)
		if !reflect.DeepEqual(r, scanMavenUnits(t, root, "directory", 3)) {
			t.Fatal("parent lookup differs by source")
		}
		u := r.Units[0]
		if (u.Fingerprint.Digest != "") != tc.complete || len(u.ExternalReferences) != 1 || u.ExternalReferences[0].Reason != tc.reason || u.Coverage.ExternalInputs != "unknown" {
			t.Fatalf("%+v: %+v", tc, u)
		}
		if tc.manifest == "app/pom.xml" && tc.lookup == "" {
			if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte("<project>"+coords+"</project>"), 0600); err != nil {
				t.Fatal(err)
			}
			changed := scanMavenUnits(t, root, "directory", 2).Units[0]
			if len(changed.Inputs) != 2 || changed.Fingerprint.Digest == "" || changed.Fingerprint.Digest == u.Fingerprint.Digest {
				t.Fatalf("new local parent not observed: %+v", changed)
			}
		}
	}
}

func TestMavenBOMCandidateUncertainty(t *testing.T) {
	const app = `<project><parent><groupId>org</groupId><artifactId>parent</artifactId><version>1</version><relativePath/></parent><artifactId>app</artifactId><dependencyManagement><dependencies><dependency><groupId>${project.groupId}</groupId><artifactId>platform</artifactId><version>${project.version}</version><scope>import</scope><type>pom</type></dependency></dependencies></dependencyManagement></project>`
	const bom = `<project><groupId>org</groupId><artifactId>platform</artifactId><version>1</version></project>`
	for _, tc := range []struct {
		name, candidate, reason string
		exact                   bool
	}{
		{"malformed parent", `<project><parent><groupId>org:invalid</groupId><artifactId>parent</artifactId><version>1</version><relativePath/></parent><artifactId>platform</artifactId><version>1</version></project>`, "local_bom_coordinates_unresolved", false},
		{"unresolved version", strings.Replace(bom, ">1<", ">${revision}<", 1), "local_bom_coordinates_unresolved", false},
		{"competing BOM", strings.Replace(bom, ">1<", ">${revision}<", 1), "ambiguous_bom_coordinates", true},
		{"uncertain group", strings.Replace(bom, ">org<", ">${group}<", 1), "ambiguous_bom_coordinates", true},
		{"uncertain artifact", strings.Replace(bom, ">platform<", ">${artifact}<", 1), "local_bom_coordinates_unresolved", false},
		{"profile override", strings.Replace(bom, "<version>1</version>", `<version>${v}</version><properties><v>2</v></properties><profiles><profile><properties><v>1</v></properties></profile></profiles>`, 1), "ambiguous_bom_coordinates", true},
		{"different artifact", strings.ReplaceAll(strings.Replace(bom, ">1<", ">${revision}<", 1), "platform", "other"), "", true},
		{"different version", strings.Replace(bom, ">1<", ">2<", 1), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"app/pom.xml": app, "candidate/pom.xml": tc.candidate}
			if tc.exact {
				files["platform/pom.xml"] = bom
			}
			root, _, _ := gitFixture(t, files)
			r := scanMavenUnits(t, root, "git", 1)
			if !reflect.DeepEqual(r, scanMavenUnits(t, root, "directory", 4)) {
				t.Fatal("source drift")
			}
			u := r.Units[0]
			if tc.reason == "" {
				if len(u.Inputs) != 2 || u.Fingerprint.Digest == "" || u.Inputs[1].Path != "platform/pom.xml" {
					t.Fatal(u)
				}
			} else if u.Fingerprint.Digest != "" || !slices.Contains(u.ReasonCodes, tc.reason) || len(u.Inputs) != 1 {
				t.Fatal(u)
			}
		})
	}
}

func TestMavenConfigurationScope(t *testing.T) {
	const parent = "<groupId>org</groupId><artifactId>parent</artifactId><version>1</version>"
	for _, name := range []string{".mvn/maven.config", ".mvn/jvm.config", ".mvn/extensions.xml", ".mvn/settings.xml", "settings.xml"} {
		t.Run(name, func(t *testing.T) {
			root, _, _ := gitFixture(t, map[string]string{
				"base/pom.xml":  "<project>" + parent + "</project>",
				"app/pom.xml":   "<project><parent>" + parent + "<relativePath>../base/pom.xml</relativePath></parent><artifactId>app</artifactId></project>",
				"base/" + name:  "private-fixture-marker",
				"other/pom.xml": "<project/>",
			})
			r := scanMavenUnits(t, root, "git", 1)
			if !reflect.DeepEqual(r, scanMavenUnits(t, root, "directory", 3)) {
				t.Fatal("source drift")
			}
			if len(r.Units) != 3 {
				t.Fatal(r)
			}
			for _, u := range r.Units {
				affected := u.Root != "other"
				if (u.Fingerprint.Digest == "") != affected || slices.Contains(u.ReasonCodes, "maven_config_uninspected") != affected {
					t.Fatal(u)
				}
			}
			b, err := json.Marshal(r)
			if err != nil || strings.Contains(string(b), "private-fixture-marker") {
				t.Fatal("configuration value disclosed")
			}
		})
	}
}

func TestMavenIndirectLocalArtifacts(t *testing.T) {
	const system = `<dependencies><dependency><groupId>org</groupId><artifactId>artifact</artifactId><scope>system</scope><systemPath>${basedir}/lib.jar</systemPath></dependency></dependencies>`
	for _, tc := range []struct{ name, body, reason, external string }{
		{"managed", "<dependencyManagement>" + system + "</dependencyManagement>", "local_artifact_uninspected", ""},
		{"managed plugin", "<build><pluginManagement><plugins><plugin><artifactId>plugin</artifactId>" + system + "</plugin></plugins></pluginManagement></build>", "local_artifact_uninspected", "external_artifact"},
		{"unresolved scope", strings.Replace(system, "<scope>system</scope><systemPath>${basedir}/lib.jar</systemPath>", "<scope>${dep.scope}</scope>", 1), "local_artifact_uninspected", "external_or_system_artifact"},
		{"explicit path", strings.Replace(system, "<scope>system</scope>", "", 1), "local_artifact_uninspected", "external_or_system_artifact"},
		{"extension", "<build><extensions><extension><artifactId>ext</artifactId></extension></extensions></build>", "maven_extension_uninspected", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixtures(t, map[string]string{"pom.xml": "<project>" + tc.body + "</project>"})
			u := scanMavenUnits(t, root, "directory", 1).Units[0]
			if u.Fingerprint.Digest != "" || !slices.Contains(u.ReasonCodes, tc.reason) {
				t.Fatal(u)
			}
			if tc.external == "" && len(u.ExternalReferences) != 0 || tc.external != "" && (len(u.ExternalReferences) != 1 || u.ExternalReferences[0].Reason != tc.external) {
				t.Fatal(u.ExternalReferences)
			}
		})
	}
}

func TestMavenPluginExtensionQualifiesConsumers(t *testing.T) {
	const coords = "<groupId>org</groupId><artifactId>parent</artifactId><version>1</version>"
	const build = `<build><plugins><plugin><groupId>org.apache.felix</groupId><artifactId>maven-bundle-plugin</artifactId><version>5.1.9</version><extensions>${enabled}</extensions></plugin></plugins></build>`
	for _, enabled := range []string{"true", "FALSE"} {
		t.Run(enabled, func(t *testing.T) {
			root, _, _ := gitFixture(t, map[string]string{
				"pom.xml":       "<project>" + coords + "<properties><enabled>" + enabled + "</enabled></properties>" + build + "</project>",
				"app/pom.xml":   "<project><parent>" + coords + "</parent><artifactId>app</artifactId></project>",
				"other/pom.xml": "<project><artifactId>other</artifactId></project>",
			})
			r := scanMavenUnits(t, root, "git", 1)
			if !reflect.DeepEqual(r, scanMavenUnits(t, root, "directory", 4)) || len(r.Units) != 3 {
				t.Fatalf("unexpected units or source drift: %+v", r)
			}
			for _, u := range r.Units {
				affected := enabled == "true" && u.Root != "other"
				if slices.Contains(u.ReasonCodes, "maven_extension_uninspected") != affected || (u.Fingerprint.Digest == "") != affected || (u.Fingerprint.Status == "partial") != affected {
					t.Fatalf("unexpected plugin extension result: %+v", u)
				}
			}
		})
	}
}

func TestMavenConditionAttributionAcrossSharedInputs(t *testing.T) {
	const parent = "<groupId>org</groupId><artifactId>base</artifactId><version>1</version>"
	root, _, _ := gitFixture(t, map[string]string{
		"base/pom.xml":                               "<project>" + parent + `<properties><load>true</load></properties><build><pluginManagement><plugins><plugin><artifactId>plug</artifactId><extensions>${load}</extensions></plugin></plugins></pluginManagement></build></project>`,
		"base/.mvn/maven.config":                     "sentinel",
		"base/.mvn/wrapper/maven-wrapper.properties": "sentinel",
		"app/pom.xml":                                "<project><parent>" + parent + `<relativePath>../base/pom.xml</relativePath></parent><artifactId>app</artifactId><build><plugins><plugin><artifactId>plug</artifactId><extensions>${unknown}</extensions></plugin></plugins></build></project>`,
		"mvnw":                                       "sentinel", "other/pom.xml": "<project><artifactId>other</artifactId></project>",
	})
	want := map[string][]string{
		"app":   {"app/pom.xml maven_plugin_extensions_unresolved", "base/.mvn/maven.config maven_config", "base/.mvn/wrapper/maven-wrapper.properties maven_wrapper_properties", "base/pom.xml maven_plugin_extensions", "mvnw maven_wrapper"},
		"base":  {"base/.mvn/maven.config maven_config", "base/.mvn/wrapper/maven-wrapper.properties maven_wrapper_properties", "base/pom.xml maven_plugin_extensions", "mvnw maven_wrapper"},
		"other": {"mvnw maven_wrapper"},
	}
	for _, mode := range []string{"directory", "git"} {
		for _, projects := range []bool{true, false} {
			doc, err := Scan(t.Context(), root, Options{Source: mode, Projects: projects, Workers: 3, ResolutionUnits: true})
			if err != nil {
				t.Fatal(err)
			}
			if len(doc.ResolutionUnits.Units) != len(want) {
				t.Fatalf("unexpected units: %+v", doc.ResolutionUnits)
			}
			for _, u := range doc.ResolutionUnits.Units {
				var got []string
				for _, c := range u.Conditions {
					got = append(got, c.Path+" "+c.Code)
				}
				if !slices.Equal(got, want[u.Root]) {
					t.Errorf("%s projects=%t root=%s: got %v, want %v", mode, projects, u.Root, got, want[u.Root])
				}
			}
		}
	}
}
