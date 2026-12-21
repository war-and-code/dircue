package resolution

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/internal/declarations"
	"github.com/war-and-code/dircue/internal/registries"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

func TestNamespaceBounds(t *testing.T) {
	for _, s := range []string{"maven:.*", "maven:org.*.pkg", "maven:foo..bar", "maven:", "npm:org", "maven:org.example/secret", "maven:" + strings.Repeat("a", 260)} {
		if _, err := ParseNamespaces([]string{s}); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	if _, err := ParseNamespaces(make([]string, 65)); err == nil {
		t.Fatal("accepted too many rules")
	}
}

func TestNamespaceMatchesSharedParentInput(t *testing.T) {
	parent, child := project("parent/pom.xml", "parent"), project("app/pom.xml", "app")
	parent.Requirements = append(parent.Requirements, declarations.Requirement{Kind: "maven-managed-dependency", Value: "org.example.lib:x:1", State: "declared"})
	child.Requirements = append(child.Requirements, declarations.Requirement{Kind: "maven-parent", Value: "example:parent:1", State: "declared"})
	child.References = append(child.References, declarations.Reference{Kind: "parent", Target: parent.ID, State: "declared", Evidence: child.ID})
	report := &declarations.Report{Status: "complete", Projects: []declarations.Project{parent, child}}
	r := Build(report, []InputObservation{observation(child.ID, "child"), observation(parent.ID, "parent")}, true, 0)
	rules, err := ParseNamespaces([]string{"maven:org.example.*"})
	if err != nil {
		t.Fatal(err)
	}
	rules.Apply(r, report)
	for _, u := range r.Units {
		if len(u.NamespaceEvidence.Matches) != 1 || u.NamespaceEvidence.Matches[0].Manifest != parent.ID {
			t.Fatal(u)
		}
	}
}

func TestContextLimitOnlyQualifiesOmittedEvidence(t *testing.T) {
	paths := make([]string, 65536)
	for i := range paths {
		paths[i] = "observed_" + strconv.Itoa(i)
	}
	r := &Fragment{Units: []Unit{
		{Inputs: []Input{{Path: "first"}}},
		{Inputs: []Input{{Path: "empty"}}},
		{Inputs: []Input{{Path: "last"}}},
	}}
	Annotate(r, map[string][]string{"first": paths, "last": {"unseen"}}, false, nil, nil)
	for i, u := range r.Units {
		if (len(u.ReasonCodes) > 0) != (i == 2) {
			t.Fatalf("unit %d: %v", i, u.ReasonCodes)
		}
	}
}

func TestMarkerOverflowProducesUsablePartialMap(t *testing.T) {
	p := project("pom.xml", "app")
	report := &declarations.Report{Status: "complete", Projects: []declarations.Project{p}}
	r := Build(report, []InputObservation{observation(p.ID, "app")}, true, 0)
	if r.Units[0].Fingerprint.Status != "complete" {
		t.Fatal("bad fixture")
	}
	Annotate(r, nil, true, report, nil)
	u := r.Units[0]
	if u.Coverage.LocalInputs != "partial" || u.Fingerprint.Status != "partial" || u.Fingerprint.Digest != "" || !slices.Equal(u.ReasonCodes, []string{"context_limit"}) {
		t.Errorf("unit not qualified: %+v", u)
	}
	_, err := mapdoc.Normalize(mapdoc.Document{Kind: "map", SchemaVersion: mapdoc.SchemaVersion, Status: mapdoc.CoveragePartial, Source: mapdoc.Source{Mode: "git", Revision: "HEAD", Tree: strings.Repeat("a", 40)}, ResolutionUnits: r})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRegistryQualificationIsPerUnitAndDoesNotChangeFingerprint(t *testing.T) {
	a, b := project("a/pom.xml", "a"), project("b/pom.xml", "b")
	report := &declarations.Report{Status: "complete", Projects: []declarations.Project{a, b}}
	r := Build(report, []InputObservation{observation(a.ID, "a"), observation(b.ID, "b")}, true, 0)
	registry := &registries.Report{Coverage: registries.Coverage{EnumerationComplete: true}, Omissions: map[string]int64{"configuration_limit": 1}, Configurations: []registries.Configuration{{Path: a.ID, Status: "complete"}}}
	Annotate(r, nil, false, report, registry)
	for _, u := range r.Units {
		marked := false
		for _, c := range u.Conditions {
			if c.Code == "registry_evidence_incomplete" {
				marked = true
			}
		}
		if marked != (u.Root == "b") || u.Fingerprint.Status != "complete" {
			t.Fatalf("unit: %+v", u)
		}
	}
}
