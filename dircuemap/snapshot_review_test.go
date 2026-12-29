package dircuemap_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func TestSnapshotCrossSectionConsistency(t *testing.T) {
	opts := snapshotOptions()
	opts.Assessment = true
	raw := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, opts)
	for name, mutate := range map[string]func(*dircuemap.SnapshotReport){
		"assessment": func(s *dircuemap.SnapshotReport) {
			src := &s.Profile.Assessment.Source
			src.Mode, src.Tree, src.Consistency = "git", strings.Repeat("a", 40), "selected_git_tree"
		},
		"skipped declarations": func(s *dircuemap.SnapshotReport) { s.Profile.Declarations.Status = "skipped" },
		"missing observations": func(s *dircuemap.SnapshotReport) { d := s.Profile.Declarations; d.Projects = d.Projects[:0] },
		"duplicate project": func(s *dircuemap.SnapshotReport) {
			d := s.Profile.Declarations
			d.Projects = append(d.Projects, d.Projects[0])
			d.Coverage.RetainedObservations *= 2
		},
		"oversized rules": func(s *dircuemap.SnapshotReport) { s.Map.ResolutionUnits.RuleSet = strings.Repeat("x", 129) },
		"order digest":    func(s *dircuemap.SnapshotReport) { s.ManifestFacts.Files[0].Order[0] = strings.Repeat("a", 64) },
		"manifest digest": func(s *dircuemap.SnapshotReport) { s.ManifestFacts.Files[0].SHA256 = strings.Repeat("c", 64) },
		"inventory digest": func(s *dircuemap.SnapshotReport) {
			e := &s.Targets.Entries[0]
			e.Identity.SHA256 = strings.Repeat("b", 64)
		},
		"missing known target": func(s *dircuemap.SnapshotReport) {
			r := s.Targets
			r.Entries = r.Entries[:0]
			r.Coverage.Observed, r.Coverage.Retained, r.Coverage.HashBytes, r.Coverage.InspectionBytes = 0, 0, 0, 0
		},
		"selection": func(s *dircuemap.SnapshotReport) { s.Selection.TreeSize++ },
	} {
		t.Run(name, func(t *testing.T) {
			s, err := dircuemap.ReadSnapshot(raw)
			if err != nil {
				t.Fatal(err)
			}
			mutate(s)
			if _, err := dircuemap.ReadSnapshot(snapshotBytes(t, s)); err == nil {
				t.Fatal("accepted contradictory snapshot")
			}
		})
	}
}

func TestContextObserverCompatibility(t *testing.T) {
	s, err := dircuemap.ReadSnapshot(saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions()))
	if err != nil {
		t.Fatal(err)
	}
	u := &s.Map.ResolutionUnits.Units[0]
	digest := strings.Repeat("a", 64)
	s.Contexts = []dircuemap.GenerationContext{
		{Kind: "member", ID: "pom.xml", Scope: "build", SHA256: digest},
		{Kind: "target", ID: s.Targets.Entries[0].ID, Scope: "build", SHA256: digest},
		{Kind: "unit", ID: u.ID, Scope: "build", SHA256: digest},
	}
	base := snapshotBytes(t, s)
	adapter := u.AdapterVersion
	u.AdapterVersion = "future"
	c := compareSaved(t, base, snapshotBytes(t, s))
	rows := c.Contexts.Entries
	if len(rows) != 3 || rows[0].Reason != "incompatible_context_unit" || rows[1].Status != "equal" || rows[2].Status != "incompatible" || c.Contexts.Coverage != "partial" || c.ResolutionUnits.Units[0].HeadAdapter != "future" {
		t.Fatal(c.Contexts)
	}
	u.AdapterVersion = adapter
	// Earlier observers counted unsupported manifest inspections as partial.
	s.Targets.Status, s.Targets.Coverage.Inspection = "partial", "partial"
	for _, previous := range []struct{ targets, facts string }{{"1.0.0", "1"}, {"1.1.0", "2"}, {"1.2.0", "2"}} {
		s.Targets.Version, s.ManifestFacts.Version = previous.targets, previous.facts
		c = compareSaved(t, base, snapshotBytes(t, s))
		d := c.ResolutionUnits.Units[0].DependencyDelta
		if c.Targets.Compatibility != "incompatible" || c.Contexts.Entries[1].Reason != "incompatible_target_rules" || c.Contexts.Entries[2].Status != "equal" || d.Coverage != "unavailable" || !slices.Contains(d.Reasons, "incompatible_manifest_facts") {
			t.Fatal(c.Contexts, d)
		}
	}
	for i := range s.Contexts {
		s.Contexts[i].Scope = "test"
	}
	if disjoint := compareSaved(t, base, snapshotBytes(t, s)).Contexts; disjoint.Compatibility != "unavailable" || len(disjoint.Entries) != 6 {
		t.Fatal(disjoint)
	}
}

func TestContextLimitKeepsLateDifference(t *testing.T) {
	s, err := dircuemap.ReadSnapshot(saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions()))
	if err != nil {
		t.Fatal(err)
	}
	for i := range 513 {
		s.Contexts = append(s.Contexts, dircuemap.GenerationContext{Kind: "unit", ID: "maven:pom.xml", Scope: fmt.Sprintf("scope-%04d", i), SHA256: strings.Repeat("a", 64)})
	}
	base := snapshotBytes(t, s)
	s.Contexts[512].SHA256 = strings.Repeat("b", 64)
	slices.Reverse(s.Contexts)
	c := compareSaved(t, base, snapshotBytes(t, s)).Contexts
	if len(c.Entries) != 512 || c.Entries[511].Status != "different" || c.Omitted != 1 || c.Coverage != "partial" || !slices.Contains(c.Reasons, "context_limit_reached") {
		t.Fatal(c.ComparisonCoverage)
	}
}

func TestUnassignedManifestGainsOwner(t *testing.T) {
	root := "<project><artifactId>parent</artifactId><modules><module>../child</module></modules></project>"
	files := map[string]string{"a/pom.xml": root, "b/pom.xml": root, "child/pom.xml": fixturePOM}
	opts := snapshotOptions()
	opts.Targets.Rows = 1
	base := saveFixture(t, files, opts)
	delete(files, "b/pom.xml")
	for _, want := range []string{"equal", "different"} {
		if want == "different" {
			files["child/pom.xml"] = fixturePOM + "\n"
		}
		c := compareSaved(t, base, saveFixture(t, files, opts))
		if c.Base.TargetCoverage.Omitted != 2 || c.Head.TargetOmissions["row_limit"] != 1 || c.Targets.Omitted != 0 {
			t.Fatal(c.Base, c.Head)
		}
		if rows := c.Unassigned.Entries; len(rows) != 1 || rows[0].ObservedBytes != want || rows[0].Status != "removed" {
			t.Fatal(rows)
		}
	}
}

func TestWithheldVersionDoesNotImplyRemoval(t *testing.T) {
	save := func(v string) []byte {
		pom := strings.Replace(fixturePOM, ">1</version></dependency>", ">"+v+"</version></dependency>", 1)
		return saveFixture(t, map[string]string{"pom.xml": pom}, snapshotOptions())
	}
	base := save("release")
	for _, v := range []string{"ghp_private-canary", "sk-private-canary", "1; private-canary"} {
		head := save(v)
		for _, c := range []*dircuemap.SnapshotComparison{compareSaved(t, base, head), compareSaved(t, head, base)} {
			d := c.ResolutionUnits.Units[0].DependencyDelta
			if d.Coverage != "partial" || len(d.Added)+len(d.Removed)+len(d.Changed) != 0 || strings.Contains(string(snapshotBytes(t, c)), "private-canary") || !slices.Contains(d.Reasons, "declaration_absence_unverified") {
				t.Fatalf("withheld version yielded an unsupported change or escaped the comparison")
			}
		}
	}
}

func TestMavenEvidenceAcrossReadPaths(t *testing.T) {
	dep := "<dependency><groupId>org.example</groupId><artifactId>other</artifactId><version>1</version></dependency>"
	a := strings.Replace(fixturePOM, "<dependencies>", "<dependencies>"+dep, 1)
	b := strings.Replace(fixturePOM, "</dependencies>", dep+"</dependencies>", 1)
	for _, projects := range []bool{false, true} {
		opts := snapshotOptions()
		opts.Projects = projects
		opts.Map.DeclarationMaxInputBytes = int64(len(a))
		d := compareSaved(t, saveFixture(t, map[string]string{"pom.xml": a}, opts), saveFixture(t, map[string]string{"pom.xml": b}, opts)).ResolutionUnits.Units[0].DependencyDelta
		if len(d.StructuralChanges) != 1 || d.StructuralChanges[0].Code != "declaration_order_changed" {
			t.Fatalf("projects=%v: %+v", projects, d)
		}
	}
}

func TestVendoredSignaturesIndependentOfMetrics(t *testing.T) {
	files := map[string]string{"vendor/tool": "\x7fELFexample", "vendor/asset": "PK\x03\x04test", "vendor/data": strings.Repeat("0", 257) + "ustar"}
	opts := snapshotOptions()
	base := saveFixture(t, files, opts)
	opts.Metrics, opts.MetricsScope = true, "text"
	c := compareSaved(t, base, saveFixture(t, files, opts))
	if c.Base.TargetCoverage.Retained != 3 || c.Head.TargetCoverage.Retained != 3 {
		t.Fatal(c.Base.TargetCoverage, c.Head.TargetCoverage)
	}
	for _, row := range c.Targets.Entries {
		if row.Status == "added" || row.Status == "removed" {
			t.Fatal(row)
		}
	}
}

func TestSharedMSBuildImportChanges(t *testing.T) {
	for _, name := range []string{"Directory.Build.props", "Directory.Build.targets", "Directory.Packages.props"} {
		save := func(condition string) []byte {
			return saveFixture(t, map[string]string{
				"App.csproj": "<Project Sdk=\"Microsoft.NET.Sdk\"></Project>",
				name:         "<Project><Import Project=\"x.props\" Condition=\"" + condition + "\" /></Project>",
				"x.props":    "<Project/>",
			}, snapshotOptions())
		}
		d := compareSaved(t, save("A==1"), save("A==2")).ResolutionUnits.Units[0].DependencyDelta
		found := false
		for _, v := range d.StructuralChanges {
			if v.Code == "conditional_imports_changed" && v.Path == name {
				found = true
			}
		}
		if !found || d.Coverage == "complete" {
			t.Fatalf("%s: %+v", name, d)
		}
	}
}
