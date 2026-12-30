package dircuemap_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Audit the production literals, including paths not reached by fixtures.
// Shared comparison coverage contributes reasons through these three functions.
func TestReconciliationReasonCatalog(t *testing.T) {
	data, err := os.ReadFile("../docs/RECONCILE.md")
	if err != nil {
		t.Fatal(err)
	}
	documented := map[string]bool{}
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Split(line, "|")
		if len(fields) == 5 && strings.TrimSpace(fields[2]) != "" && strings.TrimSpace(fields[3]) != "" {
			documented[strings.Trim(strings.TrimSpace(fields[1]), "\x60")] = true
		}
	}
	for _, pattern := range []string{"reconcile*.go", "snapshot_compare.go", "../internal/reconcilerules/*.go", "../internal/offlinebom/*.go"} {
		names, err := filepath.Glob(pattern)
		if err != nil || len(names) == 0 {
			t.Fatalf("missing sources: %s", pattern)
		}
		for _, name := range names {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			fs := token.NewFileSet()
			file, err := parser.ParseFile(fs, name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(file, func(n ast.Node) bool {
				if f, ok := n.(*ast.FuncDecl); ok && name == "snapshot_compare.go" {
					switch f.Name.Name {
					case "selectionCoverage", "unitCoverage", "declarationCoverage":
					default:
						return false
					}
				}
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING || !strings.HasPrefix(lit.Value, "\"") {
					return true
				}
				code, _ := strconv.Unquote(lit.Value)
				if !strings.Contains(code, "_") || strings.Trim(code, "abcdefghijklmnopqrstuvwxyz0123456789_") != "" {
					return true
				}
				// Input enums, binding states and comparison outcomes are not reasons.
				switch code {
				case "gradle_build_logic_unresolved", "gradle_buildsrc_uninspected", "gradle_build_syntax_unsupported", "registry_evidence_incomplete",
					"context_limit", "gradle_declaration_unread", "input_missing", "input_uninspected", "management_limit", "maven_extensions", "maven_profile", "maven_activation_", "property_identity",
					"_", "scope_hint", "scope_mismatch", "conditional_or_unresolved_reference", "local_target_uninspected", "parent_coordinates_unconfirmed", "parent_outside_inventory", "matched_assertion", "missing_from_report", "supported_match", "version_conflict", "repo_wide", "per_target", "transitive_only", "not_specified", "lock_evidence_unavailable", "unmodeled_input",
					"incomplete_first_party_only", "incomplete_first_party_opensource_only", "incomplete_first_party_proprietary_only", "incomplete_third_party_only", "incomplete_third_party_opensource_only", "incomplete_third_party_proprietary_only":
					return true
				}
				if !documented[code] {
					t.Errorf("%s: missing reason, meaning or remedy for %q", fs.Position(n.Pos()), code)
				}
				return true
			})
		}
	}
}
