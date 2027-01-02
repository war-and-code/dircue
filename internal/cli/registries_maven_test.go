package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/profile"
)

func TestMavenOnlyRegistryCLIHandlesXMLDeclaration(t *testing.T) {
	root := t.TempDir()
	settings := `<?xml version="1.0" encoding="UTF-8"?><settings xmlns="http://maven.apache.org/SETTINGS/1.2.0"></settings>`
	if err := os.WriteFile(filepath.Join(root, "settings.xml"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if err := Execute(context.Background(), []string{"analyze", "registries", "--source", "directory", "--json", root}, &out, &stderr); err != nil {
		t.Fatalf("Maven-only registry analysis failed: %v; stderr=%s", err, stderr.String())
	}
	var report profile.Report
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Registries == nil || report.Registries.Status != "complete" || len(report.Registries.Configurations) != 1 || report.Registries.Configurations[0].SyntaxStatus != "complete" {
		t.Fatalf("unexpected Maven-only registry report: %+v", report.Registries)
	}
}

func TestSnapshotRegistryReactorBudget(t *testing.T) {
	root := t.TempDir()
	var modules strings.Builder
	write := func(dir, body string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "pom.xml"), []byte("<project><modelVersion>4.0.0</modelVersion>"+body+"</project>"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const parent = "<groupId>org.example</groupId><artifactId>parent</artifactId><version>1</version>"
	for i := range 256 {
		module := fmt.Sprintf("m%03d", i)
		modules.WriteString("<module>" + module + "</module>")
		write(filepath.Join(root, module), "<parent>"+parent+"</parent><artifactId>"+module+"</artifactId>")
	}
	write(root, parent+"<packaging>pom</packaging><modules>"+modules.String()+"</modules>")
	for _, tc := range []struct {
		extra    []string
		count    int
		complete bool
	}{
		{nil, 257, true}, {[]string{"--registry-configurations-per-ecosystem=64"}, 64, false},
	} {
		args := append([]string{"snapshot", "--source=directory", "--resolution-units"}, tc.extra...)
		output, stderr, err := invoke(append(args, root)...)
		if err != nil {
			t.Fatalf("snapshot: %v %s", err, stderr)
		}
		var result struct{ Profile profile.Report }
		if err := json.Unmarshal([]byte(output), &result); err != nil {
			t.Fatal(err)
		}
		reg := result.Profile.Registries
		if reg == nil || len(reg.Configurations) != tc.count || reg.Omissions["configuration_limit"] != int64(257-tc.count) || strings.Contains(output, "registry_evidence_incomplete") == tc.complete {
			t.Errorf("unexpected registry evidence for %v (want %d, complete=%t)", tc.extra, tc.count, tc.complete)
		}
	}
}
