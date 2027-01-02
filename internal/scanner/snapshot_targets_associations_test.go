package scanner_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/targets"
)

func TestSnapshotTargetsActualMavenAndHintPathAssociations(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{"pom.xml": `<project><modelVersion>4.0.0</modelVersion><groupId>example</groupId><artifactId>app</artifactId><version>1</version><dependencies><dependency><groupId>local</groupId><artifactId>helper</artifactId><version>1</version><scope>system</scope><systemPath>${basedir}/lib/helper.jar</systemPath></dependency></dependencies></project>`, "dotnet/App.csproj": `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup><ItemGroup><Reference Include="Helper"><HintPath>../lib/Helper.dll</HintPath></Reference></ItemGroup></Project>`, "lib/helper.jar": "opaque jar", "lib/Helper.dll": "opaque dll"}
	for p, b := range files {
		f := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(b), 0600); err != nil {
			t.Fatal(err)
		}
	}
	opts := dircuemap.SnapshotOptions{Map: dircuemap.Options{Source: "directory"}, Targets: &dircuemap.TargetLimits{}}
	r, err := dircuemap.Snapshot(context.Background(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"lib/helper.jar", "lib/Helper.dll"} {
		found := false
		for _, e := range r.Targets.Entries {
			if e.Path != p {
				continue
			}
			for _, a := range e.Associations {
				if a.Relation == "declared_local_reference" && a.ComponentID != "" {
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("missing declared association for %s: %+v", p, r.Targets)
		}
	}
	if err := targets.Validate((*targets.Report)(r.Targets), &r.Map); err != nil {
		t.Fatal(err)
	}
}
