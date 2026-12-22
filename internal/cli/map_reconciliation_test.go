package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestMapUnitReconciliationAttachedReports(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"pom.xml": `<project><modelVersion>4.0.0</modelVersion><groupId>org.example</groupId><artifactId>root</artifactId><version>1</version><packaging>pom</packaging><modules><module>a</module><module>b</module></modules></project>`, "a/pom.xml": `<project><modelVersion>4.0.0</modelVersion><groupId>org.example</groupId><artifactId>a</artifactId><version>1</version><dependencies><dependency><groupId>org.example</groupId><artifactId>lib</artifactId><version>1.0</version></dependency></dependencies></project>`, "b/pom.xml": `<project><modelVersion>4.0.0</modelVersion><groupId>org.example</groupId><artifactId>b</artifactId><version>1</version><dependencies><dependency><groupId>org.example</groupId><artifactId>lib</artifactId><version>1.0</version></dependency></dependencies></project>`} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	git("init", "--quiet")
	git("add", ".")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath="+t.TempDir(), "commit", "--quiet", "-m", "fixture")
	tree := git("rev-parse", "HEAD^{tree}")
	for _, kind := range []string{"syft-json", "cyclonedx-json"} {
		t.Run(kind, func(t *testing.T) {
			body := `{"descriptor":{"name":"syft","version":"1"},"source":{"type":"directory"},"artifacts":[{"id":"a-lib","name":"lib","version":"1.0","type":"java-archive","purl":"pkg:maven/org.example/lib@1.0","locations":[{"path":"a/pom.xml"}]}]}`
			if kind == "cyclonedx-json" {
				body = `{"bomFormat":"CycloneDX","specVersion":"1.5","components":[{"type":"library","bom-ref":"a-lib","name":"lib","version":"1.0","purl":"pkg:maven/org.example/lib@1.0","evidence":{"occurrences":[{"location":"a/pom.xml"}]}}]}`
			}
			p := filepath.Join(t.TempDir(), "sbom.json")
			if err := os.WriteFile(p, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256([]byte(body))
			hash := hex.EncodeToString(sum[:])
			base := []string{"map", "--source", "git", "--json", "--resolution-units", "--attach", kind + "=" + p}
			args := append(append([]string{}, base...), "--attach-identity", hash+"="+tree, "--attach-coverage", hash+`={"scope":"all","status":"complete","members":["a/pom.xml","b/pom.xml"]}`, root)
			out, stderr, err := invoke(args...)
			if err != nil {
				t.Fatalf("%v: %s", err, stderr)
			}
			doc, err := mapdoc.UnmarshalStrict([]byte(out))
			if err != nil {
				t.Fatal(err)
			}
			if doc.DependencyReconciliation == nil {
				t.Fatal("missing reconciliation")
			}
			states := map[string]string{}
			for _, row := range doc.DependencyReconciliation.Comparisons {
				if row.Declaration.Kind == "maven-dependency" {
					states[row.Member] = row.State
				}
			}
			if states["a/pom.xml"] != "supported_match" || states["b/pom.xml"] != "missing_from_report" {
				b, _ := json.MarshalIndent(doc.DependencyReconciliation, "", "  ")
				t.Fatalf("%s", b)
			}
			// A saved comparison must be reproducible from its own evidence, even
			// if someone changes a field to another syntactically valid value.
			for name, mutate := range map[string]func(*mapdoc.DependencyComparison){
				"different version":         func(row *mapdoc.DependencyComparison) { row.Identity.Version = "9" },
				"different declaration":     func(row *mapdoc.DependencyComparison) { row.Declaration.Value = "unrelated:package:1" },
				"different report scope":    func(row *mapdoc.DependencyComparison) { row.ReportScope = "runtime" },
				"different member evidence": func(row *mapdoc.DependencyComparison) { row.Declaration.Evidence[0].Path = "b/pom.xml" },
			} {
				t.Run(name, func(t *testing.T) {
					changed, err := mapdoc.Normalize(doc)
					if err != nil {
						t.Fatal(err)
					}
					mutate(&changed.DependencyReconciliation.Comparisons[0])
					if err := mapdoc.Validate(changed); err == nil {
						t.Error("contradictory saved comparison accepted")
					}
				})
			}
			changed, err := mapdoc.Normalize(doc)
			if err != nil {
				t.Fatal(err)
			}
			changed.Edges = slices.DeleteFunc(changed.Edges, func(e mapdoc.Edge) bool { return e.Type == mapdoc.EdgePackagedIn })
			if err := mapdoc.Validate(changed); err == nil {
				t.Error("accepted a match without ownership evidence")
			}
			changed = doc
			changed.Source.Tree = strings.Repeat("f", 40)
			if err := mapdoc.Validate(changed); err == nil {
				t.Error("accepted a verified match against a different tree")
			}
			out, stderr, err = invoke(append(append([]string{}, base...), root)...)
			if err != nil {
				t.Fatalf("%v %s", err, stderr)
			}
			doc, err = mapdoc.UnmarshalStrict([]byte(out))
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range doc.DependencyReconciliation.Comparisons {
				if row.Declaration.Kind == "maven-dependency" && row.State != "indeterminate" {
					t.Fatal("unbound report became determinate", row)
				}
			}
		})
	}
}

func TestMavenReconciliationRetainsDeclarationRoles(t *testing.T) {
	root := t.TempDir()
	pom := `<project><parent><groupId>org.example</groupId><artifactId>parent</artifactId><version>1</version><relativePath/></parent>
	<artifactId>app</artifactId>
	<dependencies><dependency><groupId>org.example</groupId><artifactId>lib</artifactId><version>1</version><classifier>tests</classifier></dependency></dependencies>
	<dependencyManagement><dependencies>
	<dependency><groupId>org.example</groupId><artifactId>managed</artifactId><version>1</version></dependency>
	<dependency><groupId>org.example</groupId><artifactId>bom</artifactId><version>1</version><type>pom</type><scope>import</scope></dependency>
	</dependencies></dependencyManagement>
	<build><plugins><plugin><artifactId>compiler</artifactId></plugin></plugins>
	<pluginManagement><plugins><plugin><artifactId>managed</artifactId></plugin></plugins></pluginManagement></build></project>`
	if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte(pom), 0600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(file, []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6","components":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	out, stderr, err := invoke("map", "--source", "directory", "--json", "--resolution-units", "--attach", "cyclonedx-json="+file, root)
	if err != nil {
		t.Fatalf("%v: %s", err, stderr)
	}
	doc, err := mapdoc.UnmarshalStrict([]byte(out))
	if err != nil || doc.DependencyReconciliation == nil {
		t.Fatalf("expected valid comparisons: %v", err)
	}
	states := make(map[string]string)
	for _, row := range doc.DependencyReconciliation.Comparisons {
		states[row.Declaration.Kind] = row.State
		if row.Declaration.Kind == "maven-dependency" && (row.Identity.Classifier != "tests" || !slices.Contains(row.ReasonCodes, "classifier_coverage_unproven")) {
			t.Errorf("classifier lost: %+v", row)
		}
	}
	for _, kind := range []string{"maven-parent", "maven-managed-dependency", "maven-bom-import", "maven-plugin", "maven-managed-plugin"} {
		if states[kind] != "not_direct" {
			t.Errorf("%s reported as %q", kind, states[kind])
		}
	}
	if states["maven-dependency"] != "indeterminate" {
		t.Errorf("classified declaration reported as %q", states["maven-dependency"])
	}
}
