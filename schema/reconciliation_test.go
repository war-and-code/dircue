package schema_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestAttachedMapSchemaAndReconciliationReplay(t *testing.T) {
	root := t.TempDir()
	pom := `<project><groupId>example</groupId><artifactId>app</artifactId><version>1</version>
    <dependencies><dependency><groupId>example</groupId><artifactId>lib</artifactId><version>1</version><classifier>tests</classifier></dependency></dependencies>
    <build><pluginManagement><plugins><plugin><artifactId>tool</artifactId><extensions>true</extensions></plugin></plugins></pluginManagement></build></project>`
	if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte(pom), 0600); err != nil {
		t.Fatal(err)
	}
	original, exported := compileExportPair(t, "map")
	for _, tc := range []struct{ kind, report string }{
		{"cyclonedx-json", `{"bomFormat":"CycloneDX","specVersion":"1.5","components":[{"name":"lib","purl":"pkg:maven/example/lib@1?classifier=tests","evidence":{"occurrences":[{"location":"pom.xml"}]}}]}`},
		{"cyclonedx-json", `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[{"name":"parent","components":[{"name":"lib","purl":"pkg:maven/example/lib@1?classifier=tests"}]}]}`},
		{"syft-json", `{"artifacts":[{"name":"lib","type":"java-archive","purl":"pkg:maven/example/lib@1?classifier=tests","locations":[{"path":"pom.xml"}]}]}`},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			report := filepath.Join(t.TempDir(), "report.json")
			if err := os.WriteFile(report, []byte(tc.report), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", "")
			value := exportCLIValue(t, "map", "--json", "--source", "directory", "--namespace", "maven:example", "--attach", tc.kind+"="+report, root)
			if err := original.Validate(value); err != nil {
				t.Fatal(err)
			}
			if err := exported.Validate(value); err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			d, err := mapdoc.UnmarshalStrict(raw)
			if err != nil {
				t.Fatal(err)
			}
			want := d.DependencyReconciliation
			if want == nil || len(want.Comparisons) != 2 {
				t.Fatalf("incomplete comparisons: %+v", want)
			}
			d.DependencyReconciliation = nil
			replay, err := mapdoc.WithDependencyReconciliation(d)
			if err != nil || !reflect.DeepEqual(want, replay.DependencyReconciliation) || d.DependencyReconciliation != nil {
				t.Fatalf("replay differs: %v", err)
			}
		})
	}
}
