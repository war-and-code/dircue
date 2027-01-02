package resolution

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/registries"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestNamespaceBounds(t *testing.T) {
	for _, s := range []string{"maven:.*", "maven:org.*.pkg", "maven:foo..bar", "maven:", "maven:org.example/secret", "maven:" + strings.Repeat("a", 260)} {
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
	rules.applyDeclarations(r, report)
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
	registry := &registries.Report{Coverage: registries.Coverage{EnumerationComplete: true}, Omissions: map[string]int64{"configuration_limit": 1}, Configurations: []registries.Configuration{{Path: a.ID, Status: "complete", SyntaxStatus: "complete", DeclarationCountComplete: true}}}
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

func TestSettingsOriginsFollowMarkersAndSharedInputs(t *testing.T) {
	complete := func(p string) registries.Configuration {
		return registries.Configuration{Path: p, Status: "complete", SyntaxStatus: "complete", DeclarationCountComplete: true, Declarations: []registries.Declaration{{Section: "mirrors", Endpoint: &registries.Endpoint{Status: "origin", Origin: "https://mirror.example"}}}}
	}
	r := &mapdoc.ResolutionReport{Units: []mapdoc.ResolutionUnit{{Ecosystem: "maven", Inputs: []mapdoc.ResolutionInput{{Path: "consumer/pom.xml"}, {Path: "shared/pom.xml"}}}, {Ecosystem: "maven", Inputs: []mapdoc.ResolutionInput{{Path: "other/pom.xml"}}}}}
	registry := &registries.Report{Coverage: registries.Coverage{EnumerationComplete: true}, Configurations: []registries.Configuration{complete("consumer/pom.xml"), complete("shared/pom.xml"), complete("other/pom.xml"), complete("settings.xml"), complete("shared/.mvn/settings.xml"), complete("sibling/settings.xml")}}
	Annotate(r, map[string][]string{"settings.xml": {}, "shared/.mvn/settings.xml": {}, "sibling/settings.xml": {}}, false, nil, registry)
	for i, u := range r.Units {
		got := map[string]bool{}
		for _, s := range u.PackageSources {
			got[s.Path] = true
		}
		if !got["settings.xml"] || got["sibling/settings.xml"] || got["shared/.mvn/settings.xml"] != (i == 0) {
			t.Fatalf("unit %d sources: %+v", i, u.PackageSources)
		}
	}
}

func TestRegistryCompletenessUsesExtractionFields(t *testing.T) {
	base := registries.Configuration{Path: "pom.xml", Status: "partial", SyntaxStatus: "complete", DeclarationCountComplete: true}
	for _, tc := range []struct {
		name       string
		mutate     func(*registries.Configuration)
		incomplete bool
	}{
		{"benign metadata", func(c *registries.Configuration) { c.Omissions = map[string]int64{"unsupported_maven_section": 1} }, false},
		{"syntax", func(c *registries.Configuration) { c.SyntaxStatus = "invalid" }, true},
		{"count", func(c *registries.Configuration) { c.DeclarationCountComplete = false }, true},
		{"omitted", func(c *registries.Configuration) { c.OmittedDeclarations = 1 }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := base
			tc.mutate(&c)
			r := &mapdoc.ResolutionReport{Units: []mapdoc.ResolutionUnit{{Ecosystem: "maven", Inputs: []mapdoc.ResolutionInput{{Path: "pom.xml"}}}}}
			Annotate(r, nil, false, nil, &registries.Report{Coverage: registries.Coverage{EnumerationComplete: true}, Configurations: []registries.Configuration{c}})
			found := false
			for _, x := range r.Units[0].Conditions {
				if x.Code == "registry_evidence_incomplete" {
					found = true
				}
			}
			if found != tc.incomplete {
				t.Fatalf("conditions: %+v", r.Units[0].Conditions)
			}
		})
	}
}

func TestSettingsSourceBudgetAndEnumeration(t *testing.T) {
	for _, tc := range []struct {
		name             string
		enumerated, full bool
	}{
		{"incomplete enumeration", false, false},
		{"context limit after marker", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &Fragment{Units: []Unit{{Ecosystem: "maven", Inputs: []Input{{Path: "pom.xml"}}}}}
			codes := map[string][]string{"settings.xml": {}}
			if tc.full {
				codes["pom.xml"] = make([]string, 65535)
				for i := range codes["pom.xml"] {
					codes["pom.xml"][i] = "maven_profile"
				}
			}
			registry := &registries.Report{Coverage: registries.Coverage{EnumerationComplete: tc.enumerated}, Configurations: []registries.Configuration{
				{Path: "pom.xml", SyntaxStatus: "complete", DeclarationCountComplete: true},
				{Path: "settings.xml", SyntaxStatus: "complete", DeclarationCountComplete: true, Declarations: []registries.Declaration{{Section: "mirrors", Endpoint: &registries.Endpoint{Status: "origin", Origin: "https://mirror.example"}}}},
			}}
			Annotate(r, codes, false, nil, registry)
			u := r.Units[0]
			if !slices.Contains(u.Conditions, condition("settings.xml", "maven_settings")) {
				t.Fatal("missing settings marker")
			}
			if tc.full {
				if len(u.PackageSources) != 0 || !slices.Contains(u.ReasonCodes, "context_limit") || u.Fingerprint.Status != "partial" {
					t.Fatal("settings source bypassed the context budget")
				}
			} else if len(u.PackageSources) != 1 || !slices.Contains(u.Conditions, mapdoc.ResolutionCondition{Path: "settings.xml", Code: "registry_evidence_incomplete", State: "unresolved"}) {
				t.Fatalf("missing qualified source: %+v", u)
			}
		})
	}
}

func TestNamespaceCoverageRequiresKnownIndependentInventory(t *testing.T) {
	rules, err := ParseNamespaces([]string{"maven:org.example"})
	if err != nil {
		t.Fatal(err)
	}
	pom := project("pom.xml", "app")
	decl := &declarations.Report{Status: "complete", Projects: []declarations.Project{pom}}
	for _, tc := range []struct {
		name, ruleset, adapter string
		incompleteMaven        bool
	}{
		{"legacy", "maven-local-inputs-v1", "", false},
		{"unknown", RuleSet, "maven-local-inputs-v2", false},
		{"incomplete Maven", RuleSet, "maven-local-inputs-v1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Build(decl, []InputObservation{observation(pom.ID, "app")}, !tc.incompleteMaven, 0)
			r.InventoryComplete = false
			r.RuleSet = tc.ruleset
			u := &r.Units[0]
			u.AdapterVersion = tc.adapter
			u.Fingerprint.Status = "partial"
			u.Fingerprint.Digest = ""
			rules.applyDeclarations(r, decl)
			if u.NamespaceEvidence.Status != "partial" {
				t.Fatal(u.NamespaceEvidence)
			}
			doc := mapdoc.Document{Kind: "map", SchemaVersion: mapdoc.SchemaVersion, Status: mapdoc.CoveragePartial, Source: mapdoc.Source{Mode: "git", Revision: "HEAD", Tree: strings.Repeat("a", 40)}, ResolutionUnits: r}
			if _, err := mapdoc.Normalize(doc); err != nil {
				t.Fatal(err)
			}
			u.NamespaceEvidence.Status = "complete"
			if _, err := mapdoc.Normalize(doc); err == nil || !strings.Contains(err.Error(), "inconsistent namespace coverage") {
				t.Fatalf("accepted unsupported namespace evidence: %v", err)
			}
		})
	}
}

func TestNamespaceSyntaxAndLegacyDigest(t *testing.T) {
	for _, value := range []string{"cargo:foo.bar", "go:example.org/./pkg", "go:example.org/pkg/../other", "go:example.org/pkg//other", "nuget:" + strings.Repeat("a", 101)} {
		if _, err := ParseNamespaces([]string{value}); err == nil {
			t.Errorf("unexpected valid rule %q", value)
		}
	}
	for _, input := range [][]string{{"maven:org.example.*", "maven:org.example"}, {"maven:org.example", "maven:org.example.*", "maven:org.example"}} {
		rules, err := ParseNamespaces(input)
		if err != nil {
			t.Fatal(err)
		}
		if rules.digest != "b67b27190469728515c6c30737b7d44b209b37c9f566f04673c807fc647d4191" || len(rules.rules) != 2 || rules.rules[0].ID != "fda3b6823017618f3c803b3e40c98a62" || rules.rules[1].ID != "4de9c79f4f87a6aac09d74fa5bdc6d07" {
			t.Fatalf("Maven namespace rule identity changed: %+v", rules)
		}
	}
}
