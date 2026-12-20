package mapdoc_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/pkg/mapdoc"
)

func resolutionDoc() mapdoc.Document {
	d := document()
	inputs := []mapdoc.ResolutionInput{
		{Path: "pom.xml", Roles: []string{"manifest"}, Status: "complete", SHA256: strings.Repeat("a", 64)},
		{Path: "a/pom.xml", Roles: []string{"manifest", "parent"}, Status: "complete", SHA256: strings.Repeat("b", 64)},
	}
	d.ResolutionUnits = &mapdoc.ResolutionReport{
		Version: "1", RuleSet: "maven-local-inputs-v1", InventoryComplete: true, Unassigned: []mapdoc.ResolutionUnassigned{},
		Units: []mapdoc.ResolutionUnit{{
			ID: "maven:pom.xml", Ecosystem: "maven", Root: ".", Members: []string{"pom.xml", "a/pom.xml"},
			Inputs: inputs, Relationships: []mapdoc.ResolutionRelationship{}, ExternalReferences: []mapdoc.ResolutionExternalReference{}, ReasonCodes: []string{},
			Coverage:    mapdoc.ResolutionCoverage{LocalMembership: "complete", LocalInputs: "complete", ExternalInputs: "unknown"},
			Fingerprint: mapdoc.ResolutionFingerprint{Algorithm: "sha256", RuleSet: mapdoc.ResolutionFingerprintRuleSet, Status: "complete", Digest: mapdoc.ResolutionDigest(inputs)},
		}},
	}
	return d
}

func TestResolutionCanonicalOrder(t *testing.T) {
	a := resolutionDoc()
	b := resolutionDoc()
	u := &b.ResolutionUnits.Units[0]
	u.Members[0], u.Members[1] = u.Members[1], u.Members[0]
	u.Inputs[1].Roles[0], u.Inputs[1].Roles[1] = u.Inputs[1].Roles[1], u.Inputs[1].Roles[0]
	u.Inputs[0], u.Inputs[1] = u.Inputs[1], u.Inputs[0]
	x, err := mapdoc.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	y, err := mapdoc.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(x, y) {
		t.Fatal("order changed canonical JSON")
	}
}
func TestResolutionValidation(t *testing.T) {
	cases := map[string]func(*mapdoc.ResolutionUnit){
		"unknown rule bad digest": func(u *mapdoc.ResolutionUnit) {
			u.Fingerprint.RuleSet = "future"
			u.Fingerprint.Digest = strings.Repeat("z", 64)
		},
		"missing member input": func(u *mapdoc.ResolutionUnit) {
			u.Inputs = u.Inputs[:1]
			u.Fingerprint.Digest = mapdoc.ResolutionDigest(u.Inputs)
		},
		"mismatched role": func(u *mapdoc.ResolutionUnit) {
			u.Relationships = []mapdoc.ResolutionRelationship{{From: "pom.xml", To: "a/pom.xml", Evidence: "pom.xml", Kind: "bom-import"}}
		},
		"invalid identity": func(u *mapdoc.ResolutionUnit) { u.ID = "maven:wrong/pom.xml" },
		"bad member role":  func(u *mapdoc.ResolutionUnit) { u.Inputs[0].Roles = []string{"parent"} },
		"bad evidence": func(u *mapdoc.ResolutionUnit) {
			u.Relationships = append(u.Relationships, mapdoc.ResolutionRelationship{From: "pom.xml", To: "a/pom.xml", Evidence: "other/pom.xml", Kind: "parent"})
		},
		"dot input":            func(u *mapdoc.ResolutionUnit) { u.Inputs[0].Path = "." },
		"empty role":           func(u *mapdoc.ResolutionUnit) { u.Inputs[0].Roles = []string{""} },
		"complete with reason": func(u *mapdoc.ResolutionUnit) { u.ReasonCodes = []string{"partial"} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			d := resolutionDoc()
			mutate(&d.ResolutionUnits.Units[0])
			if _, err := mapdoc.Normalize(d); err == nil {
				t.Fatal("accepted invalid resolution")
			}
		})
	}
	d := resolutionDoc()
	u := &d.ResolutionUnits.Units[0]
	u.Fingerprint.Status = "partial"
	u.Fingerprint.Digest = ""
	u.Coverage.LocalMembership = "partial"
	u.Members = []string{}
	u.ReasonCodes = []string{"competing_roots"}
	if _, err := mapdoc.Normalize(d); err != nil {
		t.Fatalf("qualified partial unit: %v", err)
	}
}

func TestResolutionDigestRejectsUnusableEvidence(t *testing.T) {
	for _, p := range []string{".", "../outside", "x\x00y", "x\xffy"} {
		if mapdoc.ResolutionDigest([]mapdoc.ResolutionInput{{Path: p, SHA256: strings.Repeat("0", 64)}}) != "" {
			t.Errorf("accepted invalid path %q", p)
		}
	}
	if mapdoc.ResolutionDigest([]mapdoc.ResolutionInput{{Path: "pom.xml", Status: "changed", SHA256: strings.Repeat("0", 64)}}) != "" {
		t.Fatal("accepted a changed input")
	}
}
