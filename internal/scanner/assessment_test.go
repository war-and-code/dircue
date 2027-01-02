package scanner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/assessment"
	"github.com/war-and-code/dircue/v2/internal/lockfiles"
	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/schema"
)

func scanAssessment(t *testing.T, root string, opts Options) *profile.Report {
	t.Helper()
	opts.Assessment = true
	report, err := Scan(context.Background(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	if report.Assessment == nil || report.SchemaVersion != profile.AssessmentSchemaVersion {
		t.Fatalf("assessment output missing or wrong schema version: version=%s report=%+v", report.SchemaVersion, report.Assessment)
	}
	if err := assessment.ValidateReport(report.Assessment); err != nil {
		t.Fatalf("native assessment validation: %v", err)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var value any
	if err := json.Unmarshal(encoded, &value); err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateProfile(value); err != nil {
		t.Fatalf("bundled profile/assessment schema validation: %v", err)
	}
	return report
}

func assessmentLockState(t *testing.T, report *profile.Report, manifest string) string {
	t.Helper()
	if report.Lockfiles == nil {
		t.Fatal("assessment did not include lockfile observations")
	}
	for _, c := range report.Lockfiles.Contexts {
		if c.ManifestPath == manifest {
			return c.AssociationState
		}
	}
	t.Fatalf("lockfile context %q absent: %+v", manifest, report.Lockfiles.Contexts)
	return ""
}

func metricReason(metric assessment.Metric, reason string) bool {
	return metric.Completeness == "lower_bound" && slicesContains(metric.Reasons, reason)
}

func TestAssessmentExactInventoryLanguagesAndSharedWorkspaceLocks(t *testing.T) {
	files := map[string]string{
		"package.json":              `{"name":"repo","workspaces":["packages/*"]}`,
		"package-lock.json":         `{"lockfileVersion":3,"packages":{"":{"dependencies":{}},"packages/app":{"dependencies":{"left-pad":"1.0.0"}}}}`,
		"packages/app/package.json": `{"name":"app","dependencies":{"left-pad":"1.0.0"}}`,
		"main.go":                   goSource,
	}
	root := fixtures(t, files)
	report := scanAssessment(t, root, Options{Source: "directory", Workers: 2})
	var expectedBytes int64
	for _, content := range files {
		expectedBytes += int64(len(content))
	}
	a := report.Assessment
	if a.Source.Mode != "directory" || a.Source.Tree != "" || a.Source.Consistency != "live_directory_metadata" {
		t.Fatalf("directory identity: %+v", a.Source)
	}
	if a.Inventory.Files.Count != int64(len(files)) || a.Inventory.Bytes.Count != expectedBytes || a.Inventory.Files.Completeness != "complete" || a.Inventory.Bytes.Completeness != "complete" {
		t.Fatalf("inventory is not exact: %+v", a.Inventory)
	}
	if a.Projects.Count != 2 || a.ProjectRoots.Count != 2 || a.WorkspaceMembership.Count != 1 {
		t.Fatalf("project/workspace counts: projects=%+v roots=%+v workspace=%+v", a.Projects, a.ProjectRoots, a.WorkspaceMembership)
	}
	if state := assessmentLockState(t, report, "packages/app/package.json"); state != "observed" {
		t.Fatalf("assessment did not associate the selected shared lock: %s", state)
	}
	if report.Lockfiles == nil {
		t.Fatal("lockfile report missing")
	}
	for _, c := range report.Lockfiles.Contexts {
		if c.ManifestPath == "packages/app/package.json" && (len(c.Checks) != 1 || c.Checks[0].Status != "match" || len(c.Boundaries) != 1 || c.Boundaries[0].Reason != "npm-workspace-lock-ownership-observed") {
			t.Fatalf("member lock check did not use and disclose its own descriptor: %+v", c)
		}
	}
	legacyLanguages, err := Scan(context.Background(), root, Options{Source: "directory", Workers: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(report.Languages, legacyLanguages.Languages) || len(report.Languages) != 1 || report.Languages[0].Name != "Go" || report.Languages[0].Bytes != int64(len(goSource)) {
		t.Fatalf("assessment changed language analysis: %+v", report.Languages)
	}

	legacy, err := Scan(context.Background(), root, Options{Source: "directory", Lockfiles: true, DeclarationsOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Assessment != nil || assessmentLockState(t, legacy, "packages/app/package.json") != "indeterminate" {
		t.Fatalf("legacy lockfiles mode inherited the new opt-in association: %+v", legacy)
	}
}

func TestAssessmentKeepsPyprojectWithEmptyBuildSystem(t *testing.T) {
	root := fixtures(t, map[string]string{
		"python/pyproject.toml": "[build-system]\nrequires = []\n",
	})
	report := scanAssessment(t, root, Options{Source: "directory", Workers: 2})
	if report.Assessment.Projects.Count != 1 || report.Assessment.ProjectRoots.Count != 1 || len(report.Assessment.ProjectRootEvidence) != 1 || report.Assessment.ProjectRootEvidence[0] != "python" {
		t.Fatalf("empty build-system pyproject was excluded: projects=%+v roots=%+v evidence=%v", report.Assessment.Projects, report.Assessment.ProjectRoots, report.Assessment.ProjectRootEvidence)
	}
}

func TestAssessmentSummarizedTreesBoundProjectCoverage(t *testing.T) {
	t.Run("venv can hide a project", func(t *testing.T) {
		root := fixtures(t, map[string]string{
			"package.json":                       `{"name":"root"}`,
			".venv/pyvenv.cfg":                   "home = /usr/bin\n",
			".venv/packages/hidden/package.json": `{"name":"hidden"}`,
		})
		full := scanAssessment(t, root, Options{Source: "directory", Workers: 2})
		summarized := scanAssessment(t, root, Options{Source: "directory", Workers: 2, SummarizeTrees: true})
		if full.Assessment.Projects.Count != 2 || full.Assessment.Projects.Completeness != "complete" {
			t.Fatalf("full scan did not find both projects: %+v", full.Assessment.Projects)
		}
		if summarized.Assessment.Projects.Count != 1 || summarized.Assessment.Projects.Completeness != "lower_bound" || !slicesContains(summarized.Assessment.Projects.Reasons, "declaration_files_omitted") {
			t.Fatalf("summarized venv did not qualify project count: %+v", summarized.Assessment.Projects)
		}
		if summarized.Assessment.WorkspaceMembership.Completeness != "lower_bound" || summarized.Assessment.LockfilesOverall.Projects.Completeness != "lower_bound" {
			t.Fatalf("summarized venv did not qualify related metrics: workspace=%+v lockfiles=%+v", summarized.Assessment.WorkspaceMembership, summarized.Assessment.LockfilesOverall.Projects)
		}
	})
	t.Run("installed npm contents do not hide counted projects", func(t *testing.T) {
		root := fixtures(t, map[string]string{
			"package.json":                                 `{"name":"root"}`,
			"node_modules/dependency/package.json":         `{"name":"dependency"}`,
			"node_modules/dependency/lib/package.json":     `{"name":"nested"}`,
			"node_modules/another-dependency/package.json": `{"name":"another"}`,
		})
		report := scanAssessment(t, root, Options{Source: "directory", Workers: 2, SummarizeTrees: true})
		if report.Assessment.Projects.Count != 1 || report.Assessment.Projects.Completeness != "complete" {
			t.Fatalf("node_modules summary changed the project population: %+v", report.Assessment.Projects)
		}
	})
}

func TestAssessmentNPMWorkspaceRejectsMalformedSelectedIntermediateOwner(t *testing.T) {
	files := map[string]string{
		"package.json":              `{"name":"repo","workspaces":["packages/app"]}`,
		"package-lock.json":         `{"lockfileVersion":3,"packages":{"":{"dependencies":{}},"packages/app":{"dependencies":{"alpha":"1.0.0"}}}}`,
		"packages/app/package.json": `{"name":"app","dependencies":{"alpha":"1.0.0"}}`,
	}
	for _, tc := range []struct {
		name         string
		intermediate map[string]string
		want         string
	}{
		{name: "invalid JSON intermediate", intermediate: map[string]string{"packages/package.json": "{"}, want: "indeterminate"},
		{name: "invalid workspace declaration intermediate", intermediate: map[string]string{"packages/package.json": `{"name":"ordinary","workspaces":"not-an-array"}`}, want: "indeterminate"},
		{name: "unrelated invalid package", intermediate: map[string]string{"elsewhere/package.json": "{"}, want: "observed"},
		{name: "complete ordinary intermediate", intermediate: map[string]string{"packages/package.json": `{"name":"ordinary"}`}, want: "observed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := make(map[string]string, len(files)+len(tc.intermediate))
			for name, content := range files {
				input[name] = content
			}
			for name, content := range tc.intermediate {
				input[name] = content
			}
			report := scanAssessment(t, fixtures(t, input), Options{Source: "directory"})
			if got := assessmentLockState(t, report, "packages/app/package.json"); got != tc.want {
				t.Fatalf("member lock association=%q want %q; locks=%+v", got, tc.want, report.Lockfiles.Contexts)
			}
			for _, context := range report.Lockfiles.Contexts {
				if context.ManifestPath != "packages/app/package.json" {
					continue
				}
				if tc.want == "indeterminate" && (len(context.Checks) != 0 || len(context.Boundaries) != 1 || context.Boundaries[0].Reason != "npm-workspace-lock-owner-incomplete") {
					t.Fatalf("malformed selected ancestor did not qualify ownership: %+v", context)
				}
				if tc.want == "observed" && (len(context.Checks) != 1 || context.Checks[0].Status != "match") {
					t.Fatalf("ordinary/unrelated manifests changed valid ownership: %+v", context)
				}
			}
		})
	}
}

func TestAssessmentPreservesLiteralPOSIXBackslashProjectPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows physical paths treat backslashes as separators, so this literal POSIX filename cannot be represented")
	}
	manifest := `a\b/package.json`
	root := fixtures(t, map[string]string{
		manifest:                `{"name":"backslash-app","dependencies":{"left-pad":"1.0.0"}}`,
		`a\b/package-lock.json`: `{"lockfileVersion":3,"packages":{"":{"dependencies":{"left-pad":"1.0.0"}}}}`,
		"a/b/package.json":      `{"name":"slash-app","dependencies":{"other":"2.0.0"}}`,
		"a/b/package-lock.json": `{"lockfileVersion":3,"packages":{"":{"dependencies":{"other":"2.0.0"}}}}`,
	})
	report := scanAssessment(t, root, Options{Source: "directory"})
	if got := assessmentLockState(t, report, manifest); got != "observed" {
		t.Fatalf("selected literal-backslash project lost its own lock association: %s", got)
	}
	if got := assessmentLockState(t, report, "a/b/package.json"); got != "observed" {
		t.Fatalf("slash-separated sibling was poisoned by literal-backslash path: %s", got)
	}
	for _, expected := range []struct{ manifest, lock string }{{manifest, `a\b/package-lock.json`}, {"a/b/package.json", "a/b/package-lock.json"}} {
		found := false
		for _, ctx := range report.Lockfiles.Contexts {
			if ctx.ManifestPath == expected.manifest {
				found = ctx.ProjectID == expected.manifest && ctx.LockfilePath == expected.lock
				break
			}
		}
		if !found {
			t.Fatalf("selected path identity lost: manifest=%q lock=%q contexts=%+v", expected.manifest, expected.lock, report.Lockfiles.Contexts)
		}
	}
	mutated := *report
	mutatedLockfiles := *report.Lockfiles
	mutatedLockfiles.Semantics = append([]string(nil), mutatedLockfiles.Semantics[:2]...)
	mutated.Lockfiles = &mutatedLockfiles
	if err := lockfiles.ValidateReport(&mutatedLockfiles); err == nil {
		t.Fatal("native lockfile validator accepted literal POSIX paths without the opt-in semantics marker")
	}
	encoded, err := json.Marshal(&mutated)
	if err != nil {
		t.Fatal(err)
	}
	var value any
	if err := json.Unmarshal(encoded, &value); err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateProfile(value); err == nil {
		t.Fatal("JSON Schema accepted literal POSIX paths without the opt-in semantics marker")
	}
}

func TestAssessmentCountsResolvedNPMWorkspaceDependencySeparatelyFromMembership(t *testing.T) {
	root := fixtures(t, map[string]string{
		"package.json":              `{"name":"repo","workspaces":["packages/*"]}`,
		"packages/app/package.json": `{"name":"app","dependencies":{"lib":"workspace:*"}}`,
		"packages/lib/package.json": `{"name":"lib"}`,
	})
	report := scanAssessment(t, root, Options{Source: "directory"})
	if report.Assessment.WorkspaceMembership.Count != 2 {
		t.Fatalf("workspace members were not counted: %+v", report.Assessment.WorkspaceMembership)
	}
	if report.Assessment.LocalDependencies.Count != 1 {
		t.Fatalf("resolved workspace dependency was not counted as a local dependency: %+v", report.Assessment.LocalDependencies)
	}
}

func TestAssessmentGitUsesSelectedTreeAndDirectoryUsesLiveFiles(t *testing.T) {
	committed := map[string]string{
		"main.go":                   goSource,
		"package.json":              `{"name":"repo","workspaces":["packages/*"]}`,
		"package-lock.json":         `{"lockfileVersion":3,"packages":{"":{"dependencies":{}},"packages/app":{"dependencies":{"left-pad":"1.0.0"}}}}`,
		"packages/app/package.json": `{"name":"app","dependencies":{"left-pad":"1.0.0"}}`,
	}
	root, _, selected := gitFixture(t, committed)
	writeLockfileFixtures(t, root, map[string]string{
		"packages/app/package.json": `{"name":"app","dependencies":{"left-pad":"2.0.0"}}`,
		"untracked/package.json":    `{"name":"new"}`,
		"untracked.txt":             "untracked\n",
	})
	gitReport := scanAssessment(t, root, Options{Source: "git", Revision: selected.String()})
	if gitReport.Assessment.Source.Mode != "git" || len(gitReport.Assessment.Source.Tree) != 40 || gitReport.Assessment.Inventory.Files.Count != 4 {
		t.Fatalf("Git assessment did not describe committed tree only: %+v", gitReport.Assessment)
	}
	if assessmentLockState(t, gitReport, "packages/app/package.json") != "observed" {
		t.Fatal("selected tree lost the shared workspace lock association")
	}
	directoryReport := scanAssessment(t, root, Options{Source: "directory"})
	if directoryReport.Assessment.Source.Mode != "directory" || directoryReport.Assessment.Inventory.Files.Count != 6 || directoryReport.Assessment.Projects.Count != 3 {
		t.Fatalf("directory assessment did not include dirty and untracked files: %+v", directoryReport.Assessment)
	}
	var gitBytes int64
	for _, value := range committed {
		gitBytes += int64(len(value))
	}
	if gitReport.Assessment.Inventory.Bytes.Count != gitBytes || directoryReport.Assessment.Inventory.Bytes.Count <= gitBytes {
		t.Fatalf("logical byte totals did not follow source selection: git=%d directory=%d committed=%d", gitReport.Assessment.Inventory.Bytes.Count, directoryReport.Assessment.Inventory.Bytes.Count, gitBytes)
	}
}

func TestAssessmentExactCountsSurviveIndependentEvidenceSampleCap(t *testing.T) {
	files := make(map[string]string, 300)
	for i := 0; i < 300; i++ {
		files[fmt.Sprintf("packages/p%03d/package.json", i)] = `{"name":"p"}`
	}
	root := fixtures(t, files)
	report := scanAssessment(t, root, Options{Source: "directory", Workers: 4})
	a := report.Assessment
	if a.Inventory.Files.Count != 300 || a.Projects.Count != 300 || a.ProjectRoots.Count != 300 || a.ManifestCandidatePopulation.Count != 300 {
		t.Fatalf("sample cap changed exact counts: inventory=%+v projects=%+v roots=%+v manifests=%+v", a.Inventory.Files, a.Projects, a.ProjectRoots, a.ManifestCandidatePopulation)
	}
	if a.Inventory.Files.Completeness != "complete" || a.Projects.Completeness != "complete" || len(a.CandidateEvidence) != assessment.EvidenceLimitPerKind || a.OmittedCandidateEvidence["manifest"] != 300-assessment.EvidenceLimitPerKind {
		t.Fatalf("sample cap incorrectly changed completeness or omission counts: evidence=%d omitted=%v", len(a.CandidateEvidence), a.OmittedCandidateEvidence)
	}
}

func TestGradleBuildEvaluationQualifiesOnlyDependencyCoverage(t *testing.T) {
	root := fixtures(t, map[string]string{
		"gradle/settings.gradle": "rootProject.name = 'static-only'\n",
		"gradle/build.gradle":    "plugins { id 'base' }\n",
		"package.json":           `{"name":"unrelated-npm"}`,
	})
	report := scanAssessment(t, root, Options{Source: "directory"})
	structure := report.Assessment.Structure
	if structure == nil {
		t.Fatal("structure report missing")
	}
	if structure.Dependencies.Projects.Count != 2 || structure.Dependencies.Projects.Completeness != "complete" {
		t.Fatalf("exact parsed project vertices were changed by build-evaluation uncertainty: %+v", structure.Dependencies.Projects)
	}
	coverage := func(scope, ecosystem string) (string, []string) {
		for _, row := range structure.Coverage {
			if row.Scope == scope && row.Ecosystem == ecosystem {
				return row.Status, row.Reasons
			}
		}
		return "", nil
	}
	for _, scope := range []string{"project_dependencies", "dependency_connectivity"} {
		got, reasons := coverage(scope, "gradle")
		if got != "partial" || !slicesContains(reasons, "build_declarations_require_evaluation") {
			t.Fatalf("Gradle %s coverage must disclose build-evaluation boundary: status=%s reasons=%v", scope, got, reasons)
		}
		if got, _ := coverage(scope, "npm"); got != "complete" {
			t.Fatalf("unrelated npm %s coverage was downgraded: %+v", scope, structure.Coverage)
		}
	}
	if structure.Dependencies.ConnectedGroups.Count != 2 || structure.Dependencies.DefiniteEdges.Count != 0 {
		t.Fatalf("isolated vertices should remain exact facts about the observed graph: %+v", structure.Dependencies)
	}
}

func TestAssessmentMavenExactCaseExplicitReactorDependency(t *testing.T) {
	root := fixtures(t, map[string]string{
		"pom.xml":     `<project><modelVersion>4.0.0</modelVersion><groupId>Org.Example</groupId><artifactId>root</artifactId><version>1</version><packaging>pom</packaging><modules><module>app</module><module>lib</module></modules></project>`,
		"app/pom.xml": `<project><modelVersion>4.0.0</modelVersion><parent><groupId>Org.Example</groupId><artifactId>root</artifactId><version>1</version></parent><artifactId>app</artifactId><version>1</version><dependencies><dependency><groupId>Org.Example</groupId><artifactId>Lib</artifactId><version>1</version></dependency></dependencies></project>`,
		"lib/pom.xml": `<project><modelVersion>4.0.0</modelVersion><parent><groupId>Org.Example</groupId><artifactId>root</artifactId><version>1</version></parent><artifactId>Lib</artifactId><version>1</version></project>`,
	})
	report := scanAssessment(t, root, Options{Source: "directory"})
	structure := report.Assessment.Structure
	found := false
	for _, edge := range structure.Dependencies.Edges {
		if edge.From == "app/pom.xml" && edge.To == "lib/pom.xml" && edge.Kind == "maven-sibling-dependency" {
			found = true
		}
	}
	if !found {
		t.Fatalf("case-exact Maven reactor edge missing: %+v", structure.Dependencies)
	}
	if structure.Dependencies.DefiniteEdges.Count != 3 || structure.Dependencies.ConnectedGroups.Count != 1 {
		t.Fatalf("Maven graph totals should include two parent edges and the sibling edge: %+v", structure.Dependencies)
	}
	for _, row := range structure.Coverage {
		if row.Ecosystem == "maven" && (row.Scope == "project_dependencies" || row.Scope == "dependency_connectivity") && row.Status != "complete" {
			t.Fatalf("exact, unconditional reactor dependency should retain complete coverage: %+v", row)
		}
	}
}

func TestAssessmentPerMetricLowerBoundsForContentSummaryAndTreeLimits(t *testing.T) {
	t.Run("content cap", func(t *testing.T) {
		root := fixtures(t, map[string]string{
			"package.json":      `{"name":"a","description":"` + strings.Repeat("x", 100) + `"}`,
			"large.go":          strings.Repeat("package main\n", 20),
			"package-lock.json": `{"lockfileVersion":3,"packages":{"":{"dependencies":{}}}}`,
		})
		report := scanAssessment(t, root, Options{Source: "directory", MaxFileBytes: 32})
		a := report.Assessment
		if a.Inventory.Files.Completeness != "complete" || a.Inventory.Bytes.Completeness != "complete" || a.ManifestCandidatePopulation.Completeness != "complete" {
			t.Fatalf("content cap hid known filesystem metadata: inventory=%+v manifests=%+v", a.Inventory, a.ManifestCandidatePopulation)
		}
		if !metricReason(a.Projects, "manifest_candidates_unparsed") || !metricReason(a.ProjectRoots, "manifest_candidates_unparsed") {
			t.Fatalf("skipped declaration content did not qualify project metrics: projects=%+v roots=%+v", a.Projects, a.ProjectRoots)
		}
	})
	t.Run("summarized tree", func(t *testing.T) {
		root := fixtures(t, map[string]string{"main.go": goSource, "node_modules/pkg/index.js": "module.exports = 1\n"})
		report := scanAssessment(t, root, Options{Source: "directory", SummarizeTrees: true})
		a := report.Assessment
		if !metricReason(a.Inventory.Files, "summarized_tree") || !metricReason(a.Inventory.Bytes, "summarized_tree") {
			t.Fatalf("summarized subtree did not lower-bound inventory: %+v", a.Inventory)
		}
		if a.Inventory.Files.Count != 1 || a.Inventory.Bytes.Count != int64(len(goSource)) {
			t.Fatalf("tree summary admitted unknown inner files into exact counters: %+v", a.Inventory)
		}
	})
	t.Run("tree size limit", func(t *testing.T) {
		root := fixtures(t, map[string]string{"main.go": goSource, "package.json": `{"name":"a"}`})
		report := scanAssessment(t, root, Options{Source: "directory", MaxTreeSize: 1})
		a := report.Assessment
		if !metricReason(a.Inventory.Files, "tree_size_limit") || !metricReason(a.Inventory.Bytes, "tree_size_limit") || !metricReason(a.Projects, "declarations_skipped") || !metricReason(a.LockfilesOverall.Unknown, "declarations_skipped") {
			t.Fatalf("tree-size omissions were not qualified per metric: inventory=%+v projects=%+v locks=%+v", a.Inventory, a.Projects, a.LockfilesOverall)
		}
	})
}

func TestAssessmentEmptyDirectoryAndSymlinkLockDoNotInventEvidence(t *testing.T) {
	t.Run("empty directory", func(t *testing.T) {
		report := scanAssessment(t, t.TempDir(), Options{Source: "directory"})
		if report.Assessment.Inventory.Files.Count != 0 || report.Assessment.Inventory.Bytes.Count != 0 || report.Assessment.Inventory.Files.Completeness != "complete" || report.SchemaVersion != profile.AssessmentSchemaVersion {
			t.Fatalf("empty directory contract: %+v", report.Assessment)
		}
	})
	t.Run("symlink lock", func(t *testing.T) {
		root := fixtures(t, map[string]string{"app/package.json": lockfilesNPMManifest, "target.json": lockfilesNPMMatching})
		if err := os.Symlink(filepath.Join(root, "target.json"), filepath.Join(root, "app", "package-lock.json")); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		report := scanAssessment(t, root, Options{Source: "directory"})
		if got := assessmentLockState(t, report, "app/package.json"); got != "indeterminate" || report.Lockfiles.Coverage.LockfilesRead != 0 {
			t.Fatalf("assessment read or trusted symlink lock: state=%s coverage=%+v", got, report.Lockfiles.Coverage)
		}
	})
}

func slicesContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
