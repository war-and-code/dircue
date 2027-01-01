package mapdiff

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestUnitRegroupingAndPartialEvidence(t *testing.T) {
	input := func(path string) mapdoc.ResolutionInput {
		return mapdoc.ResolutionInput{Path: path, Roles: []string{"manifest"}, Status: "complete", SHA256: path}
	}
	unit := func(root string, members ...string) mapdoc.ResolutionUnit {
		u := mapdoc.ResolutionUnit{Ecosystem: "maven", ID: "maven:" + root, Members: members, Fingerprint: mapdoc.ResolutionFingerprint{Status: "complete", RuleSet: mapdoc.ResolutionFingerprintRuleSet}}
		for _, p := range members {
			u.Inputs = append(u.Inputs, input(p))
		}
		u.Fingerprint.Digest = strings.Join(members, ",")
		return u
	}
	report := func(units ...mapdoc.ResolutionUnit) *mapdoc.ResolutionReport {
		return &mapdoc.ResolutionReport{Version: "1", RuleSet: "maven-local-inputs-v1", InventoryComplete: true, Units: units}
	}
	a := unit("a/pom.xml", "a/pom.xml", "shared/pom.xml")
	b := unit("b/pom.xml", "b/pom.xml")
	aWithout := unit("a/pom.xml", "a/pom.xml")
	bWith := unit("b/pom.xml", "b/pom.xml", "shared/pom.xml")
	for _, tc := range []struct {
		name          string
		before, after *mapdoc.ResolutionReport
		want          []string
	}{
		{"transfer", report(a, b), report(aWithout, bWith), []string{"changed", "changed"}},
		{"split", report(a), report(aWithout, unit("shared/pom.xml", "shared/pom.xml")), []string{"changed", "added"}},
		{"merge", report(aWithout, unit("shared/pom.xml", "shared/pom.xml")), report(a), []string{"changed", "removed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := CompareUnits(tc.before, tc.after)
			statuses := []string{}
			for _, change := range got.Units {
				statuses = append(statuses, change.Status)
			}
			if got.Uncertain || !reflect.DeepEqual(statuses, tc.want) {
				t.Fatalf("got %+v", got)
			}
		})
	}
	partial := aWithout
	partial.Fingerprint.Status = "partial"
	partial.Fingerprint.Digest = ""
	partial.Coverage.LocalInputs = "partial"
	got := CompareUnits(report(a), report(partial))
	if !got.Uncertain || got.Units[0].Status != "unmappable" {
		t.Fatalf("got %+v", got)
	}
	for _, change := range got.Units[0].Inputs {
		if change.Status != "unmappable" {
			t.Fatalf("unqualified partial input: %+v", change)
		}
	}
	if len(got.Units[0].Inputs) != 2 || got.Units[0].Inputs[1].Path != "shared/pom.xml" || !reflect.DeepEqual(got.Units[0].Inputs[1].BaseRoles, []string{"manifest"}) {
		t.Fatalf("missing prior input evidence: %+v", got.Units[0].Inputs)
	}
}

func TestUnitRemovalUsesBothInventories(t *testing.T) {
	unit := func(id string) mapdoc.ResolutionUnit {
		return mapdoc.ResolutionUnit{Ecosystem: "maven", ID: id, Fingerprint: mapdoc.ResolutionFingerprint{Status: "complete", Digest: id, Algorithm: "sha256", RuleSet: mapdoc.ResolutionFingerprintRuleSet}, Inputs: []mapdoc.ResolutionInput{{Path: id, Status: "complete", Roles: []string{"parent"}}}}
	}
	a, b := &mapdoc.ResolutionReport{InventoryComplete: true, Version: "1", RuleSet: "maven-local-inputs-v1"}, &mapdoc.ResolutionReport{InventoryComplete: true, Version: "1", RuleSet: "maven-local-inputs-v1"}
	a.Units = []mapdoc.ResolutionUnit{unit("old/pom.xml")}
	b.Units = []mapdoc.ResolutionUnit{unit("new/pom.xml")}
	result := CompareUnits(a, b)
	if result.Uncertain || len(result.Units) != 2 || result.Units[0].Status != "added" || result.Units[1].Status != "removed" || result.Units[1].Inputs[0].BaseRoles[0] != "parent" {
		t.Fatal(result)
	}
	b.Unassigned = []mapdoc.ResolutionUnassigned{{Path: "old/pom.xml", Reason: "ambiguous"}}
	result = CompareUnits(a, b)
	if !result.Uncertain || result.Units[1].Status != "unmappable" || len(result.Unmappable) != 1 {
		t.Fatal(result)
	}
}

func TestUnitComparisonQualifications(t *testing.T) {
	complete := mapdoc.ResolutionUnit{Ecosystem: "maven", ID: "maven:a/pom.xml", Members: []string{"a/pom.xml"}, Inputs: []mapdoc.ResolutionInput{{Path: "a/pom.xml", Roles: []string{"manifest"}, Status: "complete"}}, Fingerprint: mapdoc.ResolutionFingerprint{Status: "complete", Algorithm: "sha256", RuleSet: mapdoc.ResolutionFingerprintRuleSet}}
	report := func() *mapdoc.ResolutionReport {
		return &mapdoc.ResolutionReport{Version: "1", RuleSet: "maven-local-inputs-v1", InventoryComplete: true}
	}
	a, b := report(), report()
	a.Units = []mapdoc.ResolutionUnit{complete}
	b.Unassigned = []mapdoc.ResolutionUnassigned{{Path: "other/pom.xml", Reason: "uninspected"}}
	if c := CompareUnits(a, b); c.Units[0].Status != "removed" || !c.Uncertain {
		t.Fatalf("unrelated unassigned: %+v", c)
	}
	a.Units[0].Fingerprint.Status = "partial"
	if c := CompareUnits(a, b); c.Units[0].Status != "unmappable" || c.Units[0].Reason != "incomplete_inputs" {
		t.Fatalf("partial: %+v", c)
	}
	a.Units[0] = complete
	a.Units[0].Fingerprint.RuleSet = "future"
	if c := CompareUnits(a, b); c.Units[0].Reason != "incompatible_fingerprints" {
		t.Fatalf("unknown fingerprint rule: %+v", c)
	}
	a.Units[0] = complete
	a.RuleSet = "future"
	if c := CompareUnits(a, b); c.Reason != "incompatible_rules" {
		t.Fatalf("unknown rules: %+v", c)
	}
	b.RuleSet = a.RuleSet
	if c := CompareUnits(a, b); c.Reason != "incompatible_rules" {
		t.Fatalf("future rules should be qualified: %+v", c)
	}
}

func TestMarkdownResolutionUncertaintyAndLabels(t *testing.T) {
	var out strings.Builder
	report := Report{Status: "indeterminate", ResolutionUnits: &UnitComparison{Uncertain: true, Reason: "missing_inventory\n# injected", Units: []UnitChange{{ID: "maven:a`\n# injected", Status: "unmappable", Reason: "missing_inventory"}}}, Changes: []Change{{Entity: "resolution_unit", Status: "changed", Material: true, Label: "bad`\n# injected"}}}
	if err := WriteMarkdown(&out, report); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, "missing_inventory") || strings.Contains(text, "\n# injected") || strings.Contains(text, "bad`") {
		t.Fatalf("unsafe or missing detail: %s", text)
	}
}

func TestMarkdownResolutionInputEvidence(t *testing.T) {
	var out strings.Builder
	report := Report{ResolutionUnits: &UnitComparison{Uncertain: true, Units: []UnitChange{{ID: "maven:a/pom.xml", Status: "unmappable", Reason: "incomplete_inputs", Inputs: []InputChange{{Path: "old`\n\x1b/pom.xml", Status: "unmappable", BaseRoles: []string{"manifest"}, HeadRoles: []string{"parent"}}}}}}}
	if err := WriteMarkdown(&out, report); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if strings.Contains(text, "old`") || strings.ContainsAny(text, "\x1b") || !strings.Contains(text, "old‵  /pom.xml") || !strings.Contains(text, "base roles `manifest`, head roles `parent`") || !strings.Contains(text, "External state is unknown") {
		t.Fatalf("unsafe or missing input evidence: %q", text)
	}
}

func TestUnitComparisonRequiresKnownAdapterOnBothSides(t *testing.T) {
	report := func() *mapdoc.ResolutionReport {
		return &mapdoc.ResolutionReport{Version: "1", RuleSet: "multi-ecosystem-local-inputs-v1", InventoryComplete: true, Units: []mapdoc.ResolutionUnit{{
			ID: "go:go.mod", Ecosystem: "go", AdapterVersion: "go-local-inputs-v1", Members: []string{"go.mod"},
			Fingerprint: mapdoc.ResolutionFingerprint{Status: "complete", RuleSet: mapdoc.ResolutionFingerprintRuleSet, Digest: "same"},
		}}}
	}
	left, right := report(), report()
	if got := CompareUnits(left, right); got.Uncertain || got.Units[0].Status != "unchanged" {
		t.Fatalf("supported inputs: %+v", got)
	}
	right.Units[0].Fingerprint.Digest = "changed"
	if got := CompareUnits(left, right); got.Uncertain || got.Units[0].Status != "changed" {
		t.Fatalf("edit: %+v", got)
	}
	for _, version := range []string{"", "go-local-inputs-v2"} {
		for _, side := range []string{"old", "both", "removal", "addition"} {
			left, right = report(), report()
			left.Units[0].AdapterVersion = version
			switch side {
			case "both":
				right.Units[0].AdapterVersion = version
			case "removal":
				right.Units = nil
			case "addition":
				right.Units = nil
				left, right = right, left
			}
			if got := CompareUnits(left, right); !got.Uncertain || got.Units[0].Status != "unmappable" || got.Units[0].Reason != "incompatible_rules" {
				t.Errorf("%s %q: %+v", side, version, got)
			}
		}
	}
}

func TestIncompleteInventoryStillComparesPresentCompleteUnits(t *testing.T) {
	unit := mapdoc.ResolutionUnit{ID: "go:go.mod", Ecosystem: "go", AdapterVersion: "go-local-inputs-v1", Members: []string{"go.mod"}, Fingerprint: mapdoc.ResolutionFingerprint{Status: "complete", RuleSet: mapdoc.ResolutionFingerprintRuleSet, Digest: "before"}}
	a := &mapdoc.ResolutionReport{Version: "1", RuleSet: "multi-ecosystem-local-inputs-v1", Units: []mapdoc.ResolutionUnit{unit}}
	b := &mapdoc.ResolutionReport{Version: a.Version, RuleSet: a.RuleSet, InventoryComplete: true, Units: []mapdoc.ResolutionUnit{unit}}
	check := func(left, right *mapdoc.ResolutionReport, want string) {
		t.Helper()
		got := CompareUnits(left, right)
		if !got.Uncertain || got.Reason != "incomplete_inventory" || len(got.Units) != 1 || got.Units[0].Status != want || want != "unmappable" && got.Units[0].Reason != "" {
			t.Fatalf("want %s, got %+v", want, got)
		}
	}
	check(a, b, "unchanged")
	b.Units[0].Fingerprint.Digest = "after"
	check(a, b, "changed")
	a.Units = nil
	check(a, b, "unmappable")
	check(b, a, "unmappable")
}

func partialConsumers(count int, digest string) *mapdoc.ResolutionReport {
	r := &mapdoc.ResolutionReport{Version: "1", RuleSet: "multi-ecosystem-local-inputs-v1", InventoryComplete: true}
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("app%04d/App.csproj", i)
		r.Units = append(r.Units, mapdoc.ResolutionUnit{ID: "nuget:" + id, Ecosystem: "nuget", AdapterVersion: "nuget-local-inputs-v1", Members: []string{id}, Fingerprint: mapdoc.ResolutionFingerprint{Status: "partial", RuleSet: mapdoc.ResolutionFingerprintRuleSet}, Inputs: []mapdoc.ResolutionInput{{Path: "Directory.Packages.props", Roles: []string{"manifest-or-import"}, SHA256: digest, Status: "complete"}}})
	}
	return r
}

func TestPartialInputComparisonBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		mutate     func(*mapdoc.ResolutionReport)
	}{
		{"role-only", "equal", func(r *mapdoc.ResolutionReport) { r.Units[0].Inputs[0].Roles = []string{"other"} }},
		{"incompatible", "unavailable", func(r *mapdoc.ResolutionReport) { r.Units[0].AdapterVersion = "future" }},
		{"inaccessible", "unavailable", func(r *mapdoc.ResolutionReport) { r.Units[0].Inputs[0].Status = "unreadable" }},
		{"truncated", "unavailable", func(r *mapdoc.ResolutionReport) { r.Units[0].Inputs[0].Status = "oversize" }},
		{"one-sided", "unavailable", func(r *mapdoc.ResolutionReport) { r.Units[0].Inputs = nil }},
		{"competing", "unavailable", func(r *mapdoc.ResolutionReport) {
			r.Unassigned = []mapdoc.ResolutionUnassigned{{Path: r.Units[0].Members[0], Reason: "competing_roots"}}
			r.Units = nil
		}},
		{"transfer", "unavailable", func(r *mapdoc.ResolutionReport) {
			r.Units[0].ID = "nuget:other/App.csproj"
			r.Units[0].Members = []string{"other/App.csproj"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := partialConsumers(1, "x"), partialConsumers(1, "x")
			tc.mutate(b)
			got := CompareUnits(a, b)
			if !got.Uncertain || len(got.Units) == 0 {
				t.Fatal(got)
			}
			for _, u := range got.Units {
				if u.Status != "unmappable" || len(u.Inputs) != 1 || u.Inputs[0].ObservedBytes != tc.want || u.Inputs[0].Status != "unmappable" {
					t.Fatalf("%+v", u)
				}
			}
		})
	}
}

func BenchmarkObservedBytesSharedProps(b *testing.B) {
	left, right := partialConsumers(1000, "old"), partialConsumers(1000, "new")
	b.ReportAllocs()
	for b.Loop() {
		if len(CompareUnits(left, right).Units) != 1000 {
			b.Fatal("lost a consumer")
		}
	}
}

func TestCargoInventoryVersionCompatibility(t *testing.T) {
	old := &mapdoc.ResolutionReport{Version: "1", RuleSet: resolutionrules.Previous, InventoryComplete: true, Units: []mapdoc.ResolutionUnit{}}
	current := &mapdoc.ResolutionReport{Version: "1", RuleSet: resolutionrules.Current, InventoryComplete: true, Units: []mapdoc.ResolutionUnit{{ID: "cargo:Cargo.toml", Ecosystem: "cargo", AdapterVersion: "cargo-local-inputs-v2", Fingerprint: mapdoc.ResolutionFingerprint{Status: "complete", RuleSet: mapdoc.ResolutionFingerprintRuleSet, Digest: "digest"}}}}
	if got := CompareUnits(old, current); got.Reason != "incompatible_rules" || !got.Uncertain || got.Units[0].Status != "unmappable" {
		t.Fatalf("old inventory claims Cargo absence: %+v", got)
	}
	if got := CompareUnits(old, old); got.Reason != "" || got.Uncertain {
		t.Fatalf("previous rules no longer comparable: %+v", got)
	}
}

func TestGradleAdapterVersionCompatibility(t *testing.T) {
	makeReport := func(adapterVersion string) *mapdoc.ResolutionReport {
		return &mapdoc.ResolutionReport{
			Version: "1", RuleSet: resolutionrules.Current, InventoryComplete: true,
			Units: []mapdoc.ResolutionUnit{{
				ID: "gradle:settings.gradle", Ecosystem: "gradle", AdapterVersion: adapterVersion,
				Fingerprint: mapdoc.ResolutionFingerprint{Status: "complete", RuleSet: mapdoc.ResolutionFingerprintRuleSet, Digest: "digest"},
			}},
			Unassigned: []mapdoc.ResolutionUnassigned{},
		}
	}
	v1, v2 := makeReport("gradle-local-inputs-v1"), makeReport("gradle-local-inputs-v2")
	// Same version on both sides: comparable.
	if got := CompareUnits(v1, v1); got.Uncertain || got.Units[0].Status != "unchanged" {
		t.Fatalf("v1 vs v1: %+v", got)
	}
	if got := CompareUnits(v2, v2); got.Uncertain || got.Units[0].Status != "unchanged" {
		t.Fatalf("v2 vs v2: %+v", got)
	}
	// Different adapter versions: incompatible_rules for that unit.
	got := CompareUnits(v1, v2)
	if got.Reason != "" || !got.Uncertain || got.Units[0].Status != "unmappable" || got.Units[0].Reason != "incompatible_rules" {
		t.Fatalf("v1 vs v2: %+v", got)
	}
	got = CompareUnits(v2, v1)
	if got.Reason != "" || !got.Uncertain || got.Units[0].Status != "unmappable" || got.Units[0].Reason != "incompatible_rules" {
		t.Fatalf("v2 vs v1: %+v", got)
	}
}

func TestSolutionGroupComparison(t *testing.T) {
	group := mapdoc.SolutionGroup{Version: "1", Path: "App.sln", SHA256: "a", Status: "complete", Members: []mapdoc.SolutionMember{{Path: "A.csproj", Kind: "managed", Status: "observed", Unit: "a"}}, Reasons: []string{}}
	report := func(g ...mapdoc.SolutionGroup) *mapdoc.ResolutionReport {
		return &mapdoc.ResolutionReport{Version: "1", RuleSet: resolutionrules.Current, InventoryComplete: true, SolutionGroups: g}
	}
	changed := group
	changed.SHA256 = "b"
	changed.Members = append(slices.Clone(group.Members), mapdoc.SolutionMember{Path: "B.csproj", Kind: "managed", Status: "observed", Unit: "b"})
	partial := changed
	partial.Status = "partial"
	for _, tc := range []struct {
		name                  string
		a, b                  *mapdoc.ResolutionReport
		status, reason, bytes string
		uncertain             bool
	}{
		{"changed", report(group), report(changed), "changed", "", "different", false},
		{"added", report(), report(group), "added", "", "", false},
		{"removed", report(group), report(), "removed", "", "", false},
		{"unchanged", report(group), report(group), "unchanged", "", "equal", false},
		{"partial", report(group), report(partial), "unmappable", "incomplete_solution_group", "different", true},
		{"incomplete inventory", report(group), &mapdoc.ResolutionReport{Version: "1", RuleSet: resolutionrules.Current}, "unmappable", "incomplete_inventory", "", true},
		{"old inventory", &mapdoc.ResolutionReport{Version: "1", RuleSet: resolutionrules.Previous, InventoryComplete: true}, report(group), "unmappable", "incompatible_rules", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := CompareUnits(tc.a, tc.b)
			if len(c.Solutions) != 1 || c.Solutions[0].Status != tc.status || c.Solutions[0].Reason != tc.reason || c.Solutions[0].ObservedBytes != tc.bytes || c.Uncertain != tc.uncertain {
				t.Fatalf("%+v", c)
			}
		})
	}
}

func TestSolutionFilterAndMixedComparison(t *testing.T) {
	old := mapdoc.SolutionGroup{Version: "1", Path: "Subset.slnf", SHA256: "a", Status: "complete", Base: "Old.sln", Members: []mapdoc.SolutionMember{}, Reasons: []string{}}
	next := old
	next.Base = "New.sln"
	a := &mapdoc.ResolutionReport{Version: "1", RuleSet: resolutionrules.Current, InventoryComplete: true, SolutionGroups: []mapdoc.SolutionGroup{old}}
	b := &mapdoc.ResolutionReport{Version: "1", RuleSet: resolutionrules.Current, InventoryComplete: true, SolutionGroups: []mapdoc.SolutionGroup{next}}
	if c := CompareUnits(a, b); len(c.Solutions) != 1 || c.Solutions[0].Status != "changed" {
		t.Fatalf("base solution change lost: %+v", c)
	}
	next.Status = "partial"
	next.Reasons = []string{"mixed_project_unmodeled"}
	next.SHA256 = "b"
	b.SolutionGroups = []mapdoc.SolutionGroup{next}
	if c := CompareUnits(a, b); !c.Uncertain || c.Solutions[0].Status != "unmappable" || c.Solutions[0].ObservedBytes != "different" {
		t.Fatalf("mixed evidence overclaimed: %+v", c)
	}
}

func TestSolutionChangeFieldsSeparateBytesAndMembership(t *testing.T) {
	old := mapdoc.SolutionGroup{Version: "1", Path: "App.sln", SHA256: "a", Status: "complete", Members: []mapdoc.SolutionMember{}, Reasons: []string{}}
	report := func(group mapdoc.SolutionGroup) mapdoc.Document {
		return mapdoc.Document{ResolutionUnits: &mapdoc.ResolutionReport{Version: "1", RuleSet: resolutionrules.Current, InventoryComplete: true, SolutionGroups: []mapdoc.SolutionGroup{group}}}
	}
	for _, tc := range []struct {
		name   string
		next   mapdoc.SolutionGroup
		fields []string
	}{
		{"bytes only", mapdoc.SolutionGroup{Version: "1", Path: "App.sln", SHA256: "b", Status: "complete", Members: []mapdoc.SolutionMember{}, Reasons: []string{}}, []string{"solution_manifest"}},
		{"membership only", mapdoc.SolutionGroup{Version: "1", Path: "App.sln", SHA256: "a", Status: "complete", Members: []mapdoc.SolutionMember{{Path: "A.proj", Kind: "other", Status: "observed"}}, Reasons: []string{}}, []string{"solution_membership"}},
		{"both", mapdoc.SolutionGroup{Version: "1", Path: "App.sln", SHA256: "b", Status: "complete", Members: []mapdoc.SolutionMember{{Path: "A.proj", Kind: "other", Status: "observed"}}, Reasons: []string{}}, []string{"solution_manifest", "solution_membership"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &Report{}
			r.compareResolution(report(old), report(tc.next))
			if len(r.Changes) != 1 || !slices.Equal(r.Changes[0].Fields, tc.fields) {
				t.Fatalf("changes: %+v", r.Changes)
			}
		})
	}
}
