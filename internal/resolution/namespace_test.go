package resolution

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestNamespaceFamilies(t *testing.T) {
	tests := []struct{ pattern, yes, no string }{
		{"maven:org.example.*", "org.example.lib", "org.example"}, {"gradle:org.example.*", "org.example.lib", "org.example"},
		{"nuget:Example.*", "example.Core", "example"}, {"npm:@example/*", "@example/core", "@examplex/core"},
		{"npm:lodash", "lodash", "lodash-extra"}, {"npm:LegacyName", "LegacyName", "legacyname"}, {"npm:@Legacy/*", "@Legacy/core", "@legacy/core"}, {"pypi:Example_Pkg.*", "example-pkg-core", "example-pkg"},
		{"go:github.com/org/*", "github.com/org/pkg", "github.com/org"}, {"cargo:example.*", "example-core", "example"},
		{"cargo:example.*", "example_core", "examples_core"},
		{"cargo:example-*", "example_core", "example"},
		{"cargo:example-*", "example-core", "examples-core"},
		{"cargo:example_core", "example-core", "example-core-extra"},
	}
	for _, tc := range tests {
		rules, err := ParseNamespaces([]string{tc.pattern})
		if err != nil {
			t.Fatal(err)
		}
		r := rules.rules[0]
		if !r.matchesNormalized(normalizeNamespace(r.Ecosystem, tc.yes)) || r.matchesNormalized(normalizeNamespace(r.Ecosystem, tc.no)) {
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
	for i := range report.Units {
		for _, f := range files {
			if f.Path == report.Units[i].Inputs[0].Path {
				report.Units[i].Inputs[0].SHA256 = f.SHA256
			}
		}
	}
	rules.ApplyFiles(report, &declarations.Report{}, files)
	for _, u := range report.Units {
		if len(u.NamespaceEvidence.Matches) != 1 || u.NamespaceEvidence.Matches[0].Manifest != u.Inputs[0].Path {
			t.Fatalf("%s: %+v", u.Ecosystem, u.NamespaceEvidence)
		}
	}
}

func TestCargoStandaloneResolution(t *testing.T) {
	content := []byte("[package]\nname='x'\nversion='1.0.0'\n")
	sum := sha256.Sum256(content)
	r := &Fragment{InventoryComplete: true}
	Extend(r, []AdapterFile{{Path: "Cargo.toml", Data: content, Status: "complete", SHA256: hex.EncodeToString(sum[:])}}, nil, AdapterLimits{})
	if len(r.Units) != 1 || r.Units[0].Coverage.LocalMembership != "complete" || r.Units[0].Fingerprint.Status != "complete" {
		t.Fatalf("unexpected Cargo unit: %+v", r.Units)
	}
}

func TestNamespaceXMLHierarchyAndMutation(t *testing.T) {
	tests := []struct {
		content string
		want    int
		partial bool
	}{
		{`<Project><ItemGroup><PackageReference Include="Example.Core" /></ItemGroup></Project>`, 1, false},
		{`<Other><ItemGroup><PackageReference Include="Example.Core" /></ItemGroup></Other>`, 0, true},
		{`<Project><PropertyGroup><PackageReference Include="Example.Core" /></PropertyGroup></Project>`, 0, true},
		{`<Project><ItemGroup><PackageReference Remove="Example.Core" /></ItemGroup></Project>`, 0, true},
		{`<Project><ItemGroup><PackageReference Update="Example.Core" /></ItemGroup></Project>`, 0, true},
	}
	for _, tc := range tests {
		budget, text := 1000, 10000
		got := readNamespaceFacts("nuget", AdapterFile{Path: "a.props", Data: []byte(tc.content)}, &budget, &text)
		if len(got.facts) != tc.want || got.partial != tc.partial {
			t.Errorf("%s: %+v", tc.content, got)
		}
	}
}

func TestNamespaceSharedInputDigestMismatch(t *testing.T) {
	rules, err := ParseNamespaces([]string{"nuget:example.*"})
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`<Project><ItemGroup><PackageVersion Include="Example.Core" /></ItemGroup></Project>`)
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	report := &mapdoc.ResolutionReport{Units: []mapdoc.ResolutionUnit{{Ecosystem: "nuget", Inputs: []mapdoc.ResolutionInput{{Path: "Directory.Packages.props", Status: "complete", SHA256: digest}}}}}
	rules.ApplyFiles(report, nil, []AdapterFile{{Path: "Directory.Packages.props", Status: "complete", SHA256: digest, Data: append(body, ' ')}})
	got := report.Units[0].NamespaceEvidence
	if got.Status != "partial" || len(got.Matches) != 0 {
		t.Fatalf("untrusted bytes produced evidence: %+v", got)
	}
}

func TestNamespaceOmittedDiagnosticsQualifyCoverage(t *testing.T) {
	rules, err := ParseNamespaces([]string{"npm:dep2049"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		omitted int
		want    string
	}{{0, "complete"}, {1, "partial"}} {
		report := &mapdoc.ResolutionReport{InventoryComplete: true, Units: []mapdoc.ResolutionUnit{{Ecosystem: "npm", Coverage: mapdoc.ResolutionCoverage{LocalInputs: "complete", LocalMembership: "complete"}, Inputs: []mapdoc.ResolutionInput{{Path: "package.json", Status: "complete"}}}}}
		decl := &declarations.Report{Coverage: declarations.Coverage{OmittedDiagnostics: tc.omitted}, Projects: []declarations.Project{{ID: "package.json"}}}
		rules.applyDeclarations(report, decl)
		if got := report.Units[0].NamespaceEvidence.Status; got != tc.want {
			t.Fatalf("omitted=%d: status %q, want %q", tc.omitted, got, tc.want)
		}
	}
}

func TestCargoUnsetInputStatus(t *testing.T) {
	r := &Fragment{InventoryComplete: true}
	Extend(r, []AdapterFile{{Path: "Cargo.toml", SHA256: "ignored"}}, nil, AdapterLimits{})
	in := r.Units[0].Inputs[0]
	if in.Status != "uninspected" || in.SHA256 != "" {
		t.Fatalf("unset observation: %+v", in)
	}
}

func TestNamespaceMissingGoWorkspaceDeclarations(t *testing.T) {
	rules, err := ParseNamespaces([]string{"go:example.org/*"})
	if err != nil {
		t.Fatal(err)
	}
	report := &Fragment{InventoryComplete: true, Units: []Unit{{Ecosystem: "go", Coverage: Coverage{LocalMembership: "complete", LocalInputs: "complete"}, Inputs: []Input{{Path: "go.work", Status: "complete"}}}}}
	rules.ApplyFiles(report, &declarations.Report{}, nil)
	if got := report.Units[0].NamespaceEvidence.Status; got != "partial" {
		t.Fatal(got)
	}
}
