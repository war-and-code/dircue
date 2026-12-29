package lockfiles

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/declarations"
)

func validNPMReport(t *testing.T) *Report {
	t.Helper()
	manifest := `{"dependencies":{"left-pad":"1.0.0"}}`
	lock := `{"name":"fixture","lockfileVersion":3,"packages":{"":{"dependencies":{"left-pad":"1.0.0"}},"node_modules/left-pad":{"version":"1.0.0"}}}`
	files := map[string][]byte{
		"package.json":      []byte(manifest),
		"package-lock.json": []byte(lock),
	}
	project := declarations.Project{ID: "package.json", Root: ".", Kind: "npm"}
	r, err := Analyze(context.Background(), Input{
		Source: "directory", InventoryComplete: true,
		Inventory:      []File{{Path: "package.json", Size: int64(len(manifest))}, {Path: "package-lock.json", Size: int64(len(lock))}},
		ProjectRecords: []declarations.ProjectRecord{{Project: project, Parsed: true, Complete: true}},
		ReadSelected: func(_ context.Context, name string, _ int64) ([]byte, int64, error) {
			content := files[name]
			return content, int64(len(content)), nil
		},
	}, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "complete" || len(r.Contexts) != 1 || len(r.Contexts[0].Checks) != 1 {
		t.Fatalf("fixture did not produce complete lockfile evidence: %+v", r)
	}
	return r
}

func TestValidateReportAcceptsAnalyzerOutput(t *testing.T) {
	r := validNPMReport(t)
	if err := ValidateReport(r); err != nil {
		t.Fatalf("valid analyzer output rejected: %v", err)
	}
}

func TestValidateReportAcceptsLegacyNuGetShapeAndRequiresCurrentEvidence(t *testing.T) {
	record := nugetRecord("app", "app/App.csproj", declarations.Requirement{Kind: "package-reference", Value: "A@1.0", State: "declared"})
	body := `{"version":1,"dependencies":{"net10.0":{"A":{"type":"Direct"}}}}`
	r, err := Analyze(context.Background(), testInput([]declarations.ProjectRecord{record}, map[string]string{"app/packages.lock.json": body}, true), Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if r.ProviderVersion != ProviderVersion || r.Contexts[0].NuGetEvidence == nil {
		t.Fatalf("current output lacks evidence: %+v", r.Contexts[0])
	}
	if err := ValidateReport(r); err != nil {
		t.Fatalf("current output rejected: %v", err)
	}

	legacy := *r
	legacy.ProviderVersion = LegacyProviderVersion
	legacy.Contexts = slices.Clone(r.Contexts)
	legacy.Contexts[0].NuGetEvidence = nil
	if err := ValidateReport(&legacy); err != nil {
		t.Fatalf("legacy 1.0 report rejected: %v", err)
	}

	currentWithoutEvidence := *r
	currentWithoutEvidence.Contexts = slices.Clone(r.Contexts)
	currentWithoutEvidence.Contexts[0].NuGetEvidence = nil
	if err := ValidateReport(&currentWithoutEvidence); err == nil {
		t.Fatal("1.1 NuGet context without evidence was accepted")
	}
}

func TestValidateReportGitTreeMatchesScannerSHA1Scope(t *testing.T) {
	r := validNPMReport(t)
	r.Source = "git"
	r.Tree = strings.Repeat("a", 40)
	if err := ValidateReport(r); err != nil {
		t.Fatalf("scanner-supported SHA-1 tree rejected: %v", err)
	}
	r.Tree = strings.Repeat("a", 64)
	if err := ValidateReport(r); err == nil {
		t.Fatal("SHA-256 tree accepted although the selected Git scanner requires a 40-character tree ID")
	}
}

func TestValidateReportAcceptsCompleteShrinkwrapPrecedence(t *testing.T) {
	manifest := `{"dependencies":{"left-pad":"1.0.0"}}`
	shrinkwrap := `{"name":"fixture","lockfileVersion":3,"packages":{"":{"dependencies":{"left-pad":"1.0.0"}},"node_modules/left-pad":{"version":"1.0.0"}}}`
	files := map[string][]byte{
		"package.json":        []byte(manifest),
		"npm-shrinkwrap.json": []byte(shrinkwrap),
		// The lower-precedence sibling is intentionally not opened when npm
		// associates this project with its selected shrinkwrap.
		"package-lock.json": []byte(`not-json`),
	}
	reads := map[string]int{}
	r, err := Analyze(context.Background(), Input{
		Source: "directory", InventoryComplete: true,
		Inventory:      []File{{Path: "package.json", Size: int64(len(manifest))}, {Path: "npm-shrinkwrap.json", Size: int64(len(shrinkwrap))}, {Path: "package-lock.json", Size: int64(len(files["package-lock.json"]))}},
		ProjectRecords: []declarations.ProjectRecord{{Project: declarations.Project{ID: "package.json", Root: ".", Kind: "npm"}, Parsed: true, Complete: true}},
		ReadSelected: func(_ context.Context, name string, _ int64) ([]byte, int64, error) {
			reads[name]++
			data := files[name]
			return data, int64(len(data)), nil
		},
	}, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "complete" || r.Coverage.LockCandidates != 2 || r.Coverage.LockfilesRead != 1 || reads["package-lock.json"] != 0 || len(r.Contexts) != 1 || r.Contexts[0].LockfilePath != "npm-shrinkwrap.json" {
		t.Fatalf("unexpected shrinkwrap precedence report: coverage=%+v contexts=%+v reads=%v", r.Coverage, r.Contexts, reads)
	}
	if err := ValidateReport(r); err != nil {
		t.Fatalf("valid scoped report rejected: %v", err)
	}
}

func TestValidateReportRejectsInconsistentCompleteCoverage(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Report)
	}{
		{"indeterminate check", func(r *Report) { r.Contexts[0].Checks[0].Status = "indeterminate" }},
		{"indeterminate association", func(r *Report) { r.Contexts[0].AssociationState = "indeterminate" }},
		{"unsupported association", func(r *Report) { r.Contexts[0].AssociationState = "unsupported" }},
		{"omitted contexts", func(r *Report) { r.Coverage.OmittedContexts = 1 }},
		{"diagnostic", func(r *Report) {
			r.Diagnostics = append(r.Diagnostics, Diagnostic{Path: "package.json", Code: "unresolved", Message: "incomplete"})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := validNPMReport(t)
			tt.mutate(r)
			if err := ValidateReport(r); err == nil {
				t.Fatal("inconsistent complete report was accepted")
			}
		})
	}
}

func TestValidateReportRejectsDuplicateProjectContexts(t *testing.T) {
	r := validNPMReport(t)
	r.Coverage.ProjectRecords = 2
	r.Contexts = append(r.Contexts, r.Contexts[0])
	if err := ValidateReport(r); err == nil {
		t.Fatal("duplicate project context was accepted")
	}
}

func TestValidateReportRequiresObservedLockPathAndSupportedEcosystemVersion(t *testing.T) {
	for _, mutate := range []func(*Report){
		func(r *Report) { r.Contexts[0].LockfilePath = "" },
		func(r *Report) { r.Contexts[0].LockfileVersion = "" },
		func(r *Report) { r.Contexts[0].LockfileVersion = "1" },
	} {
		r := validNPMReport(t)
		mutate(r)
		if err := ValidateReport(r); err == nil {
			t.Fatalf("inconsistent observed lock identity was accepted: %+v", r.Contexts[0])
		}
	}
}

func TestValidateReportRejectsUnconfinedPathsAndImpossibleCounters(t *testing.T) {
	for _, mutate := range []func(*Report){
		func(r *Report) { r.Contexts[0].LockfilePath = "../package-lock.json" },
		func(r *Report) { r.Contexts[0].ManifestPath = "/package.json" },
		func(r *Report) { r.Coverage.LockfilesRead = r.Coverage.LockCandidates + 1 },
		func(r *Report) { r.Coverage.LockfilesRead = 0 },
		func(r *Report) { r.Coverage.InputBytes = r.Limits.InputBytes + 1 },
		func(r *Report) { r.Limits.Contexts = DefaultMaxContexts + 1 },
		func(r *Report) { r.Coverage.ProjectRecords = 0 },
		func(r *Report) {
			r.Contexts[0].Checks[0].Missing = []string{"not-a-difference"}
			r.Contexts[0].Checks[0].Status = "match"
		},
	} {
		r := validNPMReport(t)
		mutate(r)
		if err := ValidateReport(r); err == nil {
			t.Fatalf("invalid report accepted: %+v", r)
		}
	}
}

func TestValidateReportAcceptsPartialDiagnosticsWithoutPromotingCoverage(t *testing.T) {
	r := validNPMReport(t)
	r.Status = "partial"
	r.Coverage.OmittedFiles++
	r.Diagnostics = append(r.Diagnostics, Diagnostic{Path: "package.json", Code: "bounded-read", Message: strings.Repeat("x", 20)})
	if err := ValidateReport(r); err != nil {
		t.Fatalf("partial report should remain loadable: %v", err)
	}
}
