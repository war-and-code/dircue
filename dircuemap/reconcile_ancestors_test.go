package dircuemap_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func TestReconcileGitSubtreeAncestors(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"package.json":         `{"name":"root","overrides":{"lib":"2.0.0"}}`,
		"pkg/app/package.json": `{"name":"app","dependencies":{"lib":"1.0.0"}}`,
		"pkg/java/pom.xml":     fixturePOM,
	})
	scopeGitFixture(t, root)
	opts := snapshotOptions()
	opts.Map.Source = "git"

	const reason = "git_subtree_ancestor_inputs_uninspected"
	for _, tc := range []struct{ subdir, member, purl, suffix, key string }{
		{"app", "package.json", "npm/lib@", ".0.0", "lib"},
		{"java", "pom.xml", "maven/org.example/lib@", "", "org.example:lib"},
	} {
		s, err := dircuemap.Snapshot(t.Context(), filepath.Join(root, "pkg", tc.subdir), opts)
		if err != nil {
			t.Fatal(err)
		}
		u := s.Map.ResolutionUnits.Units[0]
		if !slices.Contains(u.ReasonCodes, reason) || u.Fingerprint.Digest != "" {
			t.Fatalf("unqualified unit: %+v", u)
		}
		data := snapshotBytes(t, s)
		for _, v := range []string{"1", "2"} {
			a := purlReport(tc.purl + v + tc.suffix)
			b := []dircuemap.ReportBinding{bind(data, a, tc.member)}
			out := reconcile(t, data, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: b})
			expect(t, v, out, tc.key+" indeterminate "+reason)
		}
	}
}

func TestReconcileWorkspaceLifecycle(t *testing.T) {
	const script = `{"name":"tools","scripts":{"postinstall":"node setup.js"}}`
	const app = "web/app/package.json"
	for _, tc := range []struct{ name, workspace, want string }{
		{"workspace", `{"name":"root","workspaces":["app","tools"],"scripts":{"install":"node setup.js"}}`, "lib indeterminate unevaluated_resolution_conditions"},
		{"sibling", `{"name":"root","workspaces":["app","tools"]}`, "lib supported_match"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"web/package.json":       tc.workspace,
				app:                      `{"name":"app","dependencies":{"lib":"1.0.0"}}`,
				"web/tools/package.json": script,
			}
			expect(t, tc.name, certainty(t, files, app, "all", purlReport("npm/lib@1.0.0")), tc.want)
		})
	}
}

func TestReconcileMavenGoverningPOMs(t *testing.T) {
	const profile = "<profiles><profile><id>alternate</id><activation><activeByDefault>true</activeByDefault></activation><dependencies>" + inheritedLib + "</dependencies></profile></profiles>"
	const parent = "<project>" + parentGAV + "<packaging>pom</packaging>"
	const app = "app/pom.xml"
	const conditioned = "unevaluated_resolution_conditions"
	const bom = "<dependencyManagement><dependencies><dependency>" + parentGAV + "<type>pom</type><scope>import</scope></dependency></dependencies></dependencyManagement>"
	child := strings.Replace(fixturePOM, ">1</version></dependency>", ">2</version></dependency>", 1)
	for _, tc := range []struct {
		name, want string
		files      map[string]string
	}{
		{"reactor", conditioned, map[string]string{
			"pom.xml": parent + "<modules><module>app</module></modules>" + profile + "</project>",
			app:       child,
		}},
		{"sibling_parent", conditioned, map[string]string{
			"base/pom.xml": parent + profile + "</project>",
			app:            strings.Replace(child, "<project>", "<project><parent>"+parentGAV+"<relativePath>../base/pom.xml</relativePath></parent>", 1),
		}},
		{"import_parent", conditioned, map[string]string{
			"pom.xml":     "<project><groupId>g</groupId><artifactId>base</artifactId><version>1</version><packaging>pom</packaging>" + profile + "</project>",
			"bom/pom.xml": strings.Replace(parent, "<project>", "<project><parent><groupId>g</groupId><artifactId>base</artifactId><version>1</version></parent>", 1) + "</project>",
			app:           strings.Replace(child, "<dependencies>", bom+"<dependencies>", 1),
		}},
		{"reactor_plugin_range", "", map[string]string{
			"pom.xml": parent + "<modules><module>app</module></modules><build><plugins><plugin><artifactId>test-plugin</artifactId><version>[1,2)</version></plugin></plugins></build></project>",
			app:       child,
		}},
		{"unrelated_sibling", "", map[string]string{
			"pom.xml":       parent + "<modules><module>app</module><module>other</module></modules></project>",
			"other/pom.xml": "<project><artifactId>other</artifactId>" + profile + "</project>",
			app:             child,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := saveFixture(t, tc.files, snapshotOptions())
			for _, version := range []string{"1", "2"} {
				a := purlReport("maven/org.example/lib@" + version)
				out := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, app)}})
				status, reason := "indeterminate", tc.want
				if reason == "" {
					status = "supported_match"
					if version != "2" {
						status, reason = "version_conflict", "different_literal_version"
					}
				}
				count := 0
				for _, r := range out.Reports[0].Comparisons {
					if r.MemberID == app {
						count++
						if r.Status != status || r.Reason != reason {
							t.Errorf("%s: expected %s %s, got %s %s", version, status, reason, r.Status, r.Reason)
						}
					}
				}
				if count != 1 {
					t.Fatalf("expected one child declaration, got %d", count)
				}
			}
		})
	}
}
