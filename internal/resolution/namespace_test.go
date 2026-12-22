package resolution

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/war-and-code/dircue/internal/declarations"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

func TestNamespaceFamilies(t *testing.T) {
	tests := []struct{ pattern, yes, no string }{
		{"maven:org.example.*", "org.example.lib", "org.example"}, {"gradle:org.example.*", "org.example.lib", "org.example"},
		{"nuget:Example.*", "example.Core", "example"}, {"npm:@example/*", "@example/core", "@examplex/core"},
		{"npm:lodash", "lodash", "lodash-extra"}, {"pypi:Example_Pkg.*", "example-pkg-core", "example-pkg"},
		{"go:github.com/org/*", "github.com/org/pkg", "github.com/org"}, {"cargo:example.*", "example-core", "example"},
	}
	for _, tc := range tests {
		rules, err := ParseNamespaces([]string{tc.pattern})
		if err != nil {
			t.Fatal(err)
		}
		if !rules.rules[0].matches(tc.yes) || rules.rules[0].matches(tc.no) {
			t.Errorf("%s: matching failed", tc.pattern)
		}
	}
}

func TestNamespaceSharedInputs(t *testing.T) {
	data := map[string]string{"Directory.Packages.props": `<Project><ItemGroup><PackageVersion Include="Example.Core" Version="1"/></ItemGroup></Project>`, "gradle/libs.versions.toml": "[libraries]\ncore = { module = 'org.example:core', version = '1' }\n"}
	var files []AdapterFile
	for name, content := range data {
		sum := sha256.Sum256([]byte(content))
		files = append(files, AdapterFile{Path: name, Data: []byte(content), Status: "complete", SHA256: hex.EncodeToString(sum[:])})
	}
	rules, err := ParseNamespaces([]string{"nuget:example.*", "gradle:org.example"})
	if err != nil {
		t.Fatal(err)
	}
	report := &mapdoc.ResolutionReport{Units: []mapdoc.ResolutionUnit{{Ecosystem: "nuget", Inputs: []mapdoc.ResolutionInput{{Path: "Directory.Packages.props", Status: "complete"}}}, {Ecosystem: "gradle", Inputs: []mapdoc.ResolutionInput{{Path: "gradle/libs.versions.toml", Status: "complete"}}}}}
	rules.ApplyFiles(report, &declarations.Report{}, files)
	for _, u := range report.Units {
		if len(u.NamespaceEvidence.Matches) != 1 || u.NamespaceEvidence.Matches[0].Manifest != u.Inputs[0].Path {
			t.Fatalf("%s: %+v", u.Ecosystem, u.NamespaceEvidence)
		}
	}
}

func TestCargoStandaloneIsBoundedAndPartial(t *testing.T) {
	content := []byte("[package]\nname='x'\nversion='1.0.0'\n")
	sum := sha256.Sum256(content)
	r := &Fragment{InventoryComplete: true}
	AddCargo(r, []AdapterFile{{Path: "Cargo.toml", Data: content, Status: "complete", SHA256: hex.EncodeToString(sum[:])}}, AdapterLimits{})
	if len(r.Units) != 1 || r.Units[0].Coverage.LocalMembership != "partial" || r.Units[0].Fingerprint.Status != "partial" {
		t.Fatalf("unexpected Cargo unit: %+v", r.Units)
	}
}
