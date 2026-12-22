package mapdoc_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func evidence(path string) mapdoc.Evidence {
	return mapdoc.Evidence{Basis: mapdoc.BasisDeclaredConfig, Path: path, SourceKind: mapdoc.SourceConfiguration, Rule: &mapdoc.Producer{ID: "manifest", Version: "1.0.0"}}
}

func document() mapdoc.Document {
	a := mapdoc.NewNode(mapdoc.NodeComponent, []string{"b/package.json", "b/package.json"}, "npm")
	a.Name, a.Coverage, a.Evidence = "b", mapdoc.Coverage{Status: mapdoc.CoverageComplete}, []mapdoc.Evidence{evidence("b/package.json")}
	b := mapdoc.NewNode(mapdoc.NodeContent, []string{"a.go"}, "source")
	b.Name, b.Properties, b.Coverage, b.Evidence = "a.go", map[string]string{"role": "source"}, mapdoc.Coverage{Status: mapdoc.CoverageComplete}, []mapdoc.Evidence{{Basis: mapdoc.BasisFilenameHint, Path: "a.go", SourceKind: mapdoc.SourceFile, Rule: &mapdoc.Producer{ID: "content", Version: "1"}}}
	e := mapdoc.NewEdge(mapdoc.EdgeContains, a.ID, b.ID, "")
	e.Coverage, e.Evidence = mapdoc.Coverage{Status: mapdoc.CoverageComplete}, []mapdoc.Evidence{evidence("b/package.json")}
	return mapdoc.Document{SchemaVersion: mapdoc.SchemaVersion, Kind: "map", Status: mapdoc.CoverageComplete, Source: mapdoc.Source{Mode: "directory", Digest: &mapdoc.Digest{Algorithm: "sha256", Scope: "full_selected_tree", Value: strings.Repeat("a", 64)}}, Coverage: []mapdoc.QuestionCoverage{{Question: "components", Scope: ".", Coverage: mapdoc.Coverage{Status: mapdoc.CoverageComplete}}}, Nodes: []mapdoc.Node{a, b}, Edges: []mapdoc.Edge{e}}
}

func TestMarshalDeterministicAndDetached(t *testing.T) {
	d := document()
	first, err := mapdoc.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	d.Nodes[0], d.Nodes[1] = d.Nodes[1], d.Nodes[0]
	d.Nodes[1].Paths = []string{"b/package.json"}
	second, err := mapdoc.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("different canonical output:\n%s\n%s", first, second)
	}
	if !bytes.HasSuffix(first, []byte("\n")) {
		t.Fatal("canonical JSON lacks final newline")
	}
}

func TestStableIDsArePortableAndOrderIndependent(t *testing.T) {
	a := mapdoc.NodeID(mapdoc.NodeComponent, []string{"z", "a"}, "go")
	b := mapdoc.NodeID(mapdoc.NodeComponent, []string{"a", "z"}, "go")
	if a != b {
		t.Fatalf("path order changed id: %q != %q", a, b)
	}
	if a == mapdoc.NodeID(mapdoc.NodeComponent, []string{"a", "z"}, "npm") {
		t.Fatal("discriminator did not affect id")
	}
	if strings.Contains(a, "/") {
		t.Fatalf("id exposed a path: %q", a)
	}
}

func TestRejectsAbsolutePathsAndDocumentationEvidence(t *testing.T) {
	for name, mutate := range map[string]func(*mapdoc.Document){
		"absolute node":      func(d *mapdoc.Document) { d.Nodes[0].Paths = []string{"/tmp/package.json"}; d.Nodes[0].ID = "" },
		"absolute evidence":  func(d *mapdoc.Document) { d.Nodes[0].Evidence[0].Path = `C:\\repo\\package.json` },
		"documentation path": func(d *mapdoc.Document) { d.Nodes[0].Evidence[0].Path = "README.md" },
		"comment source":     func(d *mapdoc.Document) { d.Nodes[0].Evidence[0].SourceKind = mapdoc.SourceComment },
		"docstring source":   func(d *mapdoc.Document) { d.Nodes[0].Evidence[0].SourceKind = mapdoc.SourceDocstring },
	} {
		t.Run(name, func(t *testing.T) {
			d := document()
			mutate(&d)
			if _, err := mapdoc.Marshal(d); err == nil {
				t.Fatal("invalid document accepted")
			}
		})
	}
}

func TestDocumentationContentMayEvidenceItself(t *testing.T) {
	d := document()
	n := mapdoc.NewNode(mapdoc.NodeContent, []string{"README.md"}, "documentation")
	n.Properties = map[string]string{"role": "documentation"}
	n.Coverage = mapdoc.Coverage{Status: mapdoc.CoverageComplete}
	n.Evidence = []mapdoc.Evidence{{Basis: mapdoc.BasisFilenameHint, Path: "README.md", SourceKind: mapdoc.SourceDocumentation, Rule: &mapdoc.Producer{ID: "content", Version: "1"}}}
	d.Nodes = append(d.Nodes, n)
	if _, err := mapdoc.Marshal(d); err != nil {
		t.Fatal(err)
	}
}

func TestUnknownRequiresReasonAndNeverMeansAbsent(t *testing.T) {
	d := document()
	d.Nodes[0].Coverage = mapdoc.Coverage{Status: mapdoc.CoverageUnknown}
	if _, err := mapdoc.Marshal(d); err == nil {
		t.Fatal("unknown coverage without a reason accepted")
	}
	d.Nodes[0].Coverage.Reasons = []string{"manifest exceeded byte limit"}
	if _, err := mapdoc.Marshal(d); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPRoutePropertyIsNotTreatedAsAHostPath(t *testing.T) {
	d := document()
	d.Nodes[0].Properties = map[string]string{"route": "/users/{id}"}
	if _, err := mapdoc.Marshal(d); err != nil {
		t.Fatalf("HTTP route rejected as filesystem path: %v", err)
	}
	d.Nodes[0].Properties = map[string]string{"other": "/Users/alice/secret"}
	if _, err := mapdoc.Marshal(d); err == nil {
		t.Fatal("absolute host path accepted in ordinary property")
	}
}

func TestDirectorySourceMayBeHonestlyUnbound(t *testing.T) {
	d := document()
	d.Source.Digest = nil
	d.Coverage = append(d.Coverage, mapdoc.QuestionCoverage{Question: mapdoc.QuestionSourceBinding, Scope: ".", Coverage: mapdoc.Coverage{Status: mapdoc.CoverageUnknown, Reasons: []string{"full selected tree content was not read"}}})
	if _, err := mapdoc.Marshal(d); err != nil {
		t.Fatal(err)
	}
	d.Coverage[len(d.Coverage)-1].Status = mapdoc.CoverageComplete
	if _, err := mapdoc.Marshal(d); err == nil {
		t.Fatal("unbound directory source reported complete binding")
	}
}

func TestGitSourceSeparatesSymbolicSelectorFromResolvedCommit(t *testing.T) {
	d := document()
	d.Source = mapdoc.Source{Mode: "git", Revision: "HEAD", Commit: strings.Repeat("a", 40), Tree: strings.Repeat("b", 40)}
	if _, err := mapdoc.Marshal(d); err != nil {
		t.Fatalf("resolved Git commit rejected: %v", err)
	}
	d.Source.Commit = "HEAD"
	if _, err := mapdoc.Marshal(d); err == nil {
		t.Fatal("symbolic selector was accepted as resolved commit")
	}
	d.Source.Mode, d.Source.Revision, d.Source.Tree = "directory", "", ""
	d.Source.Commit = strings.Repeat("a", 40)
	if _, err := mapdoc.Marshal(d); err == nil {
		t.Fatal("directory source retained Git commit identity")
	}
}

func TestDirectoryDigestRequiresAlgorithmScopeAndValue(t *testing.T) {
	for name, digest := range map[string]*mapdoc.Digest{
		"algorithm": {Scope: "full_selected_tree", Value: strings.Repeat("a", 64)},
		"scope":     {Algorithm: "sha256", Value: strings.Repeat("a", 64)},
		"value":     {Algorithm: "sha256", Scope: "full_selected_tree"},
	} {
		t.Run(name, func(t *testing.T) {
			d := document()
			d.Source.Digest = digest
			if _, err := mapdoc.Marshal(d); err == nil {
				t.Fatal("incomplete digest accepted")
			}
		})
	}
}

func TestCoverageLedgerRequiresConfinedFilesAndBinding(t *testing.T) {
	d := document()
	d.CoverageLedger = []mapdoc.CoverageLedgerEntry{{Tool: "syft", ReportKind: "syft-json", Scope: ".", Binding: "unknown", Ran: true, CoveredFiles: []string{"b/package.json"}, State: "covered_files_reported", Reason: "report_has_no_snapshot_identity"}}
	if _, err := mapdoc.Marshal(d); err != nil {
		t.Fatalf("valid provider-run ledger rejected: %v", err)
	}
	d.CoverageLedger[0].CoveredFiles = []string{"../../outside"}
	if _, err := mapdoc.Marshal(d); err == nil {
		t.Fatal("provider-run ledger accepted a path outside the selected root")
	}
	d.CoverageLedger[0].CoveredFiles = []string{"b/package.json"}
	d.CoverageLedger[0].Binding = "clean"
	if _, err := mapdoc.Marshal(d); err == nil {
		t.Fatal("provider-run ledger accepted an invalid binding")
	}
}

// TestAllProducerBindingConstantsAcceptedByValidator enumerates every binding
// value defined in the public contract and verifies the validator accepts each
// one.  A new constant must appear here before it can be shipped.
func TestAllProducerBindingConstantsAcceptedByValidator(t *testing.T) {
	allBindings := []string{"verified", "mismatch", "unknown", "caller_asserted"}
	for _, b := range allBindings {
		t.Run(b, func(t *testing.T) {
			d := document()
			d.CoverageLedger = []mapdoc.CoverageLedgerEntry{{
				Tool:         "syft",
				ReportKind:   "syft-json",
				Scope:        ".",
				Binding:      b,
				Ran:          true,
				CoveredFiles: []string{"b/package.json"},
				State:        "covered_files_reported",
				Reason:       "test_binding_" + b,
			}}
			if _, err := mapdoc.Marshal(d); err != nil {
				t.Fatalf("binding %q rejected by validator: %v", b, err)
			}
		})
	}
	// A value outside the contract must be rejected.
	d := document()
	d.CoverageLedger = []mapdoc.CoverageLedgerEntry{{
		Tool: "syft", ReportKind: "syft-json", Scope: ".",
		Binding: "invented", Ran: true, CoveredFiles: []string{"b/package.json"},
		State: "covered_files_reported", Reason: "bad",
	}}
	if _, err := mapdoc.Marshal(d); err == nil {
		t.Fatal("invalid binding value accepted by validator")
	}
}

func TestRejectsUnimplementedRelationshipKinds(t *testing.T) {
	d := document()
	edge := mapdoc.NewEdge(mapdoc.EdgeType("conflicts_with"), d.Nodes[0].ID, d.Nodes[1].ID, "")
	edge.Coverage = mapdoc.Coverage{Status: mapdoc.CoverageComplete}
	edge.Evidence = []mapdoc.Evidence{evidence("b/package.json")}
	d.Edges = append(d.Edges, edge)
	if _, err := mapdoc.Marshal(d); err == nil {
		t.Fatal("relationship without an observer was accepted into the map contract")
	}
}

func TestDirectoryEvidenceOnlySupportsContentNodes(t *testing.T) {
	d := document()
	d.Nodes[1].Evidence = []mapdoc.Evidence{{Basis: mapdoc.BasisRuleInferred, Path: ".", SourceKind: mapdoc.SourceDirectory, Rule: &mapdoc.Producer{ID: "inventory", Version: "1"}}}
	if _, err := mapdoc.Marshal(d); err != nil {
		t.Fatal(err)
	}
	d.Nodes[0].Evidence = d.Nodes[1].Evidence
	if _, err := mapdoc.Marshal(d); err == nil {
		t.Fatal("directory aggregate evidence supported a component")
	}
}

func TestDocumentationOnlyRootCanEvidenceDocumentationContent(t *testing.T) {
	d := document()
	n := mapdoc.NewNode(mapdoc.NodeContent, []string{"."}, "documentation")
	n.Properties = map[string]string{"role": "documentation"}
	n.Coverage = mapdoc.Coverage{Status: mapdoc.CoverageComplete}
	n.Evidence = []mapdoc.Evidence{{Basis: mapdoc.BasisRuleInferred, Path: ".", SourceKind: mapdoc.SourceDirectory, Rule: &mapdoc.Producer{ID: "content-population", Version: "1"}}}
	d.Nodes = append(d.Nodes, n)
	if _, err := mapdoc.Marshal(d); err != nil {
		t.Fatal(err)
	}
}

func TestUnmarshalStrict(t *testing.T) {
	raw, err := mapdoc.Marshal(document())
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	value["invented"] = true
	bad, _ := json.Marshal(value)
	if _, err := mapdoc.UnmarshalStrict(bad); err == nil {
		t.Fatal("unknown field accepted")
	}
	if _, err := mapdoc.UnmarshalStrict(append(raw, raw...)); err == nil {
		t.Fatal("trailing JSON accepted")
	}
}

// TestDocumentationPathClassifier verifies that isDocumentationPath (exercised
// through the validator) classifies paths correctly so that config/workflow
// files whose basenames share the readme/changelog/contributing prefix are not
// mistaken for documentation files.
//
// A deployable node uses SourceConfiguration evidence.  If the evidence path
// is classified as documentation the validator rejects the whole document with
// "documentation cannot evidence a non-documentation fact".  This was the root
// cause of dircue aborting on repos containing
// .github/workflows/changelog.yml or similar files.
func TestDocumentationPathClassifier(t *testing.T) {
	// docPaths must be accepted as documentation evidence on a documentation
	// content node and must be rejected as evidence on a non-documentation node.
	docPaths := []string{
		"README.md",
		"readme.md",
		"CHANGELOG.md",
		"CONTRIBUTING.md",
		"docs/CHANGELOG.rst",
		"CONTRIBUTING.adoc",
		// Bare files with no extension.
		"README",
		"CHANGELOG",
		"CONTRIBUTING",
		// Plain-text prose.
		"README.txt",
		"CHANGELOG.txt",
		// Nested paths.
		"docs/README.md",
		".github/CONTRIBUTING.md",
	}
	// nonDocPaths must be accepted as non-documentation evidence
	// (SourceConfiguration) on a non-documentation node (component).
	nonDocPaths := []string{
		// Workflows and manifests whose basenames share the readme/changelog/contributing prefix.
		".github/workflows/changelog.yml",
		".github/workflows/readme.yml",
		".github/workflows/contributing-check.yaml",
		"deploy/changelog-service.yaml",
		"deploy/readme-init.yaml",
		"config/contributing.json",
		"changelog.yaml",
		"readme.yaml",
		"contributing.json",
		"changelog.toml",
		"README.yaml",
		"CHANGELOG.yml",
		// Plain-text manifests without a prose prefix.
		"requirements.txt",
		"constraints.txt",
	}

	// Build a documentation content node that references the doc path — must pass.
	buildDocNode := func(path string) func(*mapdoc.Document) {
		return func(d *mapdoc.Document) {
			n := mapdoc.NewNode(mapdoc.NodeContent, []string{path}, "documentation")
			n.Name = path
			n.Properties = map[string]string{"role": "documentation"}
			n.Coverage = mapdoc.Coverage{Status: mapdoc.CoverageComplete}
			n.Evidence = []mapdoc.Evidence{{Basis: mapdoc.BasisFilenameHint, Path: path, SourceKind: mapdoc.SourceDocumentation, Rule: &mapdoc.Producer{ID: "content", Version: "1"}}}
			d.Nodes = append(d.Nodes, n)
		}
	}
	// Build a component node that references the path as SourceConfiguration — must pass for nonDocPaths.
	buildConfigNode := func(path string) func(*mapdoc.Document) {
		return func(d *mapdoc.Document) {
			n := mapdoc.NewNode(mapdoc.NodeComponent, []string{path}, "npm")
			n.Name = "cfg"
			n.Coverage = mapdoc.Coverage{Status: mapdoc.CoverageComplete}
			n.Evidence = []mapdoc.Evidence{{Basis: mapdoc.BasisDeclaredConfig, Path: path, SourceKind: mapdoc.SourceConfiguration, Rule: &mapdoc.Producer{ID: "manifest", Version: "1.0.0"}}}
			d.Nodes = append(d.Nodes, n)
		}
	}

	t.Run("doc_paths_accepted_on_documentation_nodes", func(t *testing.T) {
		for _, p := range docPaths {
			t.Run(p, func(t *testing.T) {
				d := document()
				buildDocNode(p)(&d)
				if _, err := mapdoc.Marshal(d); err != nil {
					t.Fatalf("path %q rejected on documentation node: %v", p, err)
				}
			})
		}
	})

	t.Run("doc_paths_rejected_on_non_documentation_nodes", func(t *testing.T) {
		for _, p := range docPaths {
			t.Run(p, func(t *testing.T) {
				d := document()
				d.Nodes[0].Evidence[0].Path = p
				if _, err := mapdoc.Marshal(d); err == nil {
					t.Fatalf("doc path %q accepted on non-documentation component node", p)
				}
			})
		}
	})

	t.Run("non_doc_config_paths_accepted_on_component_nodes", func(t *testing.T) {
		for _, p := range nonDocPaths {
			t.Run(p, func(t *testing.T) {
				d := document()
				buildConfigNode(p)(&d)
				if _, err := mapdoc.Marshal(d); err != nil {
					t.Fatalf("config path %q rejected on component node: %v", p, err)
				}
			})
		}
	})
}

func TestStrictMapRejectsAmbiguousWireFields(t *testing.T) {
	d := resolutionDoc()
	d.Nodes[0].Properties = map[string]string{"Label": "A", "label": "B", "π": "π"}
	good, err := mapdoc.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mapdoc.UnmarshalStrict(good); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ old, replacement string }{
		{`"kind": "map"`, `"kind":"other","kind":"map"`},
		{`"kind": "map"`, `"Kind":"map"`},
		{`"kind": "map"`, `"\u212Aind":"map"`},
		{`"inventory_complete": true`, `"inventory_complete":false,"INVENTORY_COMPLETE":true`},
		{`"inventory_complete": true`, `"inventory_complete":false,"inventory_\u0063omplete":true`},
		{`"label": "B"`, `"label":"A","label":"B"`},
		{`"label": "B"`, `"label":"\ud800"`},
	} {
		data := bytes.Replace(good, []byte(tc.old), []byte(tc.replacement), 1)
		if bytes.Equal(data, good) {
			t.Fatalf("missing fixture field %q", tc.old)
		}
		if _, err := mapdoc.UnmarshalStrict(data); err == nil {
			t.Errorf("accepted ambiguous input %s", tc.replacement)
		}
	}
}

func BenchmarkStrictMapRead(b *testing.B) {
	d := document()
	for i := range 1000 {
		n := mapdoc.NewNode(mapdoc.NodeContent, []string{fmt.Sprintf("src/file-%d.go", i)}, "source")
		n.Name, n.Coverage, n.Evidence = n.Paths[0], mapdoc.Coverage{Status: mapdoc.CoverageComplete}, []mapdoc.Evidence{evidence(n.Paths[0])}
		d.Nodes = append(d.Nodes, n)
	}
	data, err := mapdoc.Marshal(d)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		if _, err := mapdoc.UnmarshalStrict(data); err != nil {
			b.Fatal(err)
		}
	}
}
