package mapdoc_test

import (
	"bytes"
	"path"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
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
			Inputs: inputs, Relationships: []mapdoc.ResolutionRelationship{
				{From: "pom.xml", To: "a/pom.xml", Evidence: "pom.xml", Kind: "module"},
				{From: "pom.xml", To: "a/pom.xml", Evidence: "pom.xml", Kind: "parent"},
			}, ExternalReferences: []mapdoc.ResolutionExternalReference{}, ReasonCodes: []string{},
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
		"unsupported parent":        func(u *mapdoc.ResolutionUnit) { u.Relationships = u.Relationships[:1] },
		"missing module":            func(u *mapdoc.ResolutionUnit) { u.Relationships = u.Relationships[1:] },
		"unrecognized role":         func(u *mapdoc.ResolutionUnit) { u.Inputs[0].Roles = append(u.Inputs[0].Roles, "mystery") },
		"unobserved external state": func(u *mapdoc.ResolutionUnit) { u.Coverage.ExternalInputs = "complete" },
		"parent cycle": func(u *mapdoc.ResolutionUnit) {
			u.Inputs[0].Roles = append(u.Inputs[0].Roles, "parent")
			u.Relationships = append(u.Relationships, mapdoc.ResolutionRelationship{From: "a/pom.xml", To: "pom.xml", Evidence: "a/pom.xml", Kind: "parent"})
		},
		"invalid identity": func(u *mapdoc.ResolutionUnit) { u.ID = "maven:wrong/pom.xml" },
		"bad member role":  func(u *mapdoc.ResolutionUnit) { u.Inputs[0].Roles = []string{"parent"} },
		"bad evidence": func(u *mapdoc.ResolutionUnit) {
			u.Relationships = append(u.Relationships, mapdoc.ResolutionRelationship{From: "pom.xml", To: "a/pom.xml", Evidence: "other/pom.xml", Kind: "parent"})
		},
		"complete input missing digest": func(u *mapdoc.ResolutionUnit) { u.Inputs[0].SHA256 = "" },
		"partial input with digest": func(u *mapdoc.ResolutionUnit) {
			u.Inputs[0].Status = "partial"
			u.Fingerprint.Status = "partial"
			u.Fingerprint.Digest = ""
		},
		"partial fingerprint with digest":     func(u *mapdoc.ResolutionUnit) { u.Fingerprint.Status = "partial" },
		"complete fingerprint missing digest": func(u *mapdoc.ResolutionUnit) { u.Fingerprint.Digest = "" },
		"dot input":                           func(u *mapdoc.ResolutionUnit) { u.Inputs[0].Path = "." },
		"empty role":                          func(u *mapdoc.ResolutionUnit) { u.Inputs[0].Roles = []string{""} },
		"complete with reason":                func(u *mapdoc.ResolutionUnit) { u.ReasonCodes = []string{"partial"} },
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
	if mapdoc.ResolutionDigest([]mapdoc.ResolutionInput{{Path: "pom.xml", SHA256: strings.Repeat("A", 64)}}) != "" {
		t.Fatal("accepted uppercase digest")
	}
	if mapdoc.ResolutionDigest([]mapdoc.ResolutionInput{{Path: "pom.xml", Status: "changed", SHA256: strings.Repeat("0", 64)}}) != "" {
		t.Fatal("accepted a changed input")
	}
}

func TestResolutionInventoryConsistency(t *testing.T) {
	d := resolutionDoc()
	r := d.ResolutionUnits
	r.OmittedManifests = 1
	if _, err := mapdoc.Normalize(d); err == nil {
		t.Fatal("complete inventory included omitted manifests")
	}
	r.OmittedManifests = 0
	u := resolutionDoc().ResolutionUnits.Units[0]
	u.ID, u.Root = "maven:other/pom.xml", "other"
	u.Members = []string{"other/pom.xml"}
	u.Inputs[0].Path = "other/pom.xml"
	u.Inputs[1].Roles = []string{"parent"}
	u.Relationships = []mapdoc.ResolutionRelationship{{From: "other/pom.xml", To: "a/pom.xml", Kind: "parent", Evidence: "other/pom.xml"}}
	u.Fingerprint.Digest = mapdoc.ResolutionDigest(u.Inputs)
	r.Units = append(r.Units, u)
	if _, err := mapdoc.Normalize(d); err != nil {
		t.Fatal(err)
	}
	u.Inputs[1].SHA256 = strings.Repeat("f", 64)
	r.Units[1].Fingerprint.Digest = mapdoc.ResolutionDigest(u.Inputs)
	if _, err := mapdoc.Normalize(d); err == nil {
		t.Fatal("conflicting hashes for one shared input")
	}
}

func TestStrictReaderRejectsLossyUTF8(t *testing.T) {
	data, err := mapdoc.Marshal(resolutionDoc())
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Replace(data, []byte("directory"), []byte("d\xffrectory"), 1)
	if _, err := mapdoc.UnmarshalStrict(data); err == nil {
		t.Fatal("invalid UTF-8 was silently replaced")
	}
}

func TestAdapterEvidenceValidation(t *testing.T) {
	build := func() mapdoc.Document {
		d := resolutionDoc()
		r := d.ResolutionUnits
		r.RuleSet = "multi-ecosystem-local-inputs-v1"
		u := &r.Units[0]
		u.Ecosystem, u.AdapterVersion, u.ID = "npm", "npm-local-inputs-v1", "npm:package.json"
		u.Members = []string{"package.json", "a/package.json"}
		for i := range u.Inputs {
			u.Inputs[i].Path = u.Members[i]
			u.Inputs[i].Roles = []string{"manifest"}
		}
		u.Relationships = []mapdoc.ResolutionRelationship{{From: "package.json", To: "a/package.json", Kind: "workspace-member", Evidence: "package.json"}}
		u.Fingerprint.Digest = mapdoc.ResolutionDigest(u.Inputs)
		return d
	}
	if _, err := mapdoc.Normalize(build()); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*mapdoc.ResolutionUnit){
		"root mismatch":         func(u *mapdoc.ResolutionUnit) { u.Root = "elsewhere" },
		"wrong ecosystem":       func(u *mapdoc.ResolutionUnit) { u.ID = "pnpm:package.json" },
		"missing root":          func(u *mapdoc.ResolutionUnit) { u.Members = u.Members[1:] },
		"unobserved evidence":   func(u *mapdoc.ResolutionUnit) { u.Relationships[0].Evidence = "unselected/package.json" },
		"unobserved workspace":  func(u *mapdoc.ResolutionUnit) { u.Relationships[0].To = "unselected/package.json" },
		"unsupported certainty": func(u *mapdoc.ResolutionUnit) { u.Coverage.ExternalInputs = "complete" },
		"unqualified reason":    func(u *mapdoc.ResolutionUnit) { u.ReasonCodes = []string{"adapter_limit"} },
	} {
		t.Run(name, func(t *testing.T) {
			d := build()
			mutate(&d.ResolutionUnits.Units[0])
			if _, err := mapdoc.Normalize(d); err == nil {
				t.Fatal("accepted inconsistent saved adapter evidence")
			}
		})
	}
}

func TestAdapterMemberIdentityUsesManifestAndRole(t *testing.T) {
	for _, tc := range []struct{ ecosystem, file, role string }{
		{"npm", "App.csproj", "manifest"},
		{"nuget", "app.csproj", "lockfile"},
		{"gradle", "gradle/libs.versions.toml", "version-catalog"},
		{"go", "go.sum", "checksum"},
		{"python", "helper.txt", "manifest-or-include"},
		{"pub", "pubspec.lock", "lockfile"},
	} {
		d := resolutionDoc()
		r := d.ResolutionUnits
		r.RuleSet = "multi-ecosystem-local-inputs-v1"
		u := &r.Units[0]
		u.Ecosystem = tc.ecosystem
		u.AdapterVersion = tc.ecosystem + "-local-inputs-v1"
		u.ID = tc.ecosystem + ":" + tc.file
		u.Root = path.Dir(tc.file)
		u.Members = []string{tc.file}
		u.Inputs = u.Inputs[:1]
		u.Inputs[0].Path = tc.file
		u.Inputs[0].Roles = []string{tc.role}
		u.Relationships = []mapdoc.ResolutionRelationship{}
		u.Fingerprint.Digest = mapdoc.ResolutionDigest(u.Inputs)
		if _, err := mapdoc.Marshal(d); err == nil {
			t.Errorf("accepted %s with role %q", u.ID, tc.role)
		}
		u.AdapterVersion = "future"
		if _, err := mapdoc.Marshal(d); err != nil {
			t.Errorf("applied current semantics to unknown adapter: %v", err)
		}
	}
}
