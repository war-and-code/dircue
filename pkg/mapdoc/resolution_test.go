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

// lockfileDoc returns a document whose single npm unit has a "missing" lockfile
// with one expected path and no lockfile inputs. Callers mutate for their case.
func lockfileDoc() mapdoc.Document {
	d := resolutionDoc()
	r := d.ResolutionUnits
	r.RuleSet = "multi-ecosystem-local-inputs-v1"
	u := &r.Units[0]
	u.Ecosystem, u.AdapterVersion, u.ID = "npm", "npm-local-inputs-v1", "npm:package.json"
	u.Root = "."
	u.Members = []string{"package.json"}
	u.Inputs = []mapdoc.ResolutionInput{
		{Path: "package.json", Roles: []string{"manifest"}, Status: "complete", SHA256: strings.Repeat("a", 64)},
	}
	u.Relationships = []mapdoc.ResolutionRelationship{}
	u.Fingerprint.Digest = mapdoc.ResolutionDigest(u.Inputs)
	u.Lockfile = &mapdoc.ResolutionLockfile{
		Manager:       "npm",
		Support:       "default",
		State:         "missing",
		ExpectedPaths: []string{"package-lock.json"},
		Paths:         []string{},
		Reasons:       []string{},
	}
	return d
}

// lockfileObservedDoc returns a document whose single npm unit has an "observed"
// lockfile. The lock input has role "lockfile".
func lockfileObservedDoc() mapdoc.Document {
	d := resolutionDoc()
	r := d.ResolutionUnits
	r.RuleSet = "multi-ecosystem-local-inputs-v1"
	u := &r.Units[0]
	u.Ecosystem, u.AdapterVersion, u.ID = "npm", "npm-local-inputs-v1", "npm:package.json"
	u.Root = "."
	u.Members = []string{"package.json"}
	lock := strings.Repeat("b", 64)
	u.Inputs = []mapdoc.ResolutionInput{
		{Path: "package-lock.json", Roles: []string{"lockfile"}, Status: "complete", SHA256: lock},
		{Path: "package.json", Roles: []string{"manifest"}, Status: "complete", SHA256: strings.Repeat("a", 64)},
	}
	u.Relationships = []mapdoc.ResolutionRelationship{}
	u.Fingerprint.Digest = mapdoc.ResolutionDigest(u.Inputs)
	u.Lockfile = &mapdoc.ResolutionLockfile{
		Manager:       "npm",
		Support:       "default",
		State:         "observed",
		ExpectedPaths: []string{},
		Paths:         []string{"package-lock.json"},
		Reasons:       []string{},
	}
	return d
}

func TestLockfileNormalizeSorts(t *testing.T) {
	// Observed: unsorted reasons become sorted.
	d := lockfileObservedDoc()
	u := &d.ResolutionUnits.Units[0]
	u.Lockfile.Reasons = []string{"locking_enabled", "disabled_by_setting"}
	got, err := mapdoc.Normalize(d)
	if err != nil {
		t.Fatal(err)
	}
	l := got.ResolutionUnits.Units[0].Lockfile
	if len(l.Reasons) != 2 || l.Reasons[0] != "disabled_by_setting" || l.Reasons[1] != "locking_enabled" {
		t.Fatalf("reasons not sorted: %v", l.Reasons)
	}
	// Missing: unsorted expected_paths become sorted.
	d2 := lockfileDoc()
	d2.ResolutionUnits.Units[0].Lockfile.ExpectedPaths = []string{"b/package-lock.json", "a/package-lock.json"}
	got2, err := mapdoc.Normalize(d2)
	if err != nil {
		t.Fatal(err)
	}
	l2 := got2.ResolutionUnits.Units[0].Lockfile
	if len(l2.ExpectedPaths) != 2 || l2.ExpectedPaths[0] != "a/package-lock.json" || l2.ExpectedPaths[1] != "b/package-lock.json" {
		t.Fatalf("expected_paths not sorted: %v", l2.ExpectedPaths)
	}
}

func TestLockfileValidation(t *testing.T) {
	for name, mutate := range map[string]func(*mapdoc.ResolutionUnit, *mapdoc.ResolutionReport){
		"duplicate expected path": func(u *mapdoc.ResolutionUnit, _ *mapdoc.ResolutionReport) {
			// Normalize sorts, so duplicates become adjacent; validation rejects them.
			u.Lockfile.ExpectedPaths = []string{"package-lock.json", "package-lock.json"}
		},
		"duplicate reason": func(u *mapdoc.ResolutionUnit, _ *mapdoc.ResolutionReport) {
			u.Lockfile.State = "indeterminate"
			u.Lockfile.ExpectedPaths = []string{}
			u.Lockfile.Reasons = []string{"lockfile_uninspected", "lockfile_uninspected"}
		},
		"duplicate path": func(u *mapdoc.ResolutionUnit, _ *mapdoc.ResolutionReport) {
			d2 := lockfileObservedDoc()
			*u = d2.ResolutionUnits.Units[0]
			u.Lockfile.Paths = []string{"package-lock.json", "package-lock.json"}
		},
		"observed path no lock role": func(u *mapdoc.ResolutionUnit, _ *mapdoc.ResolutionReport) {
			// Switch to observed state; use the manifest input (no lock role) as the observed lock.
			u.Lockfile.State = "observed"
			u.Lockfile.ExpectedPaths = []string{}
			u.Lockfile.Paths = []string{"package.json"}
		},
		"observed path nonregular": func(u *mapdoc.ResolutionUnit, _ *mapdoc.ResolutionReport) {
			// Add a lock input with nonregular status.
			u.Inputs = append(u.Inputs, mapdoc.ResolutionInput{Path: "package-lock.json", Roles: []string{"lockfile"}, Status: "nonregular"})
			u.Fingerprint.Status = "partial"
			u.Fingerprint.Digest = ""
			u.Coverage.LocalInputs = "partial"
			u.ReasonCodes = []string{"adapter_limit"}
			u.Lockfile.State = "observed"
			u.Lockfile.ExpectedPaths = []string{}
			u.Lockfile.Paths = []string{"package-lock.json"}
		},
		"missing with doubt reason": func(u *mapdoc.ResolutionUnit, _ *mapdoc.ResolutionReport) {
			u.Lockfile.Reasons = []string{"lockfile_uninspected"}
		},
		"missing expected path is a unit input": func(u *mapdoc.ResolutionUnit, _ *mapdoc.ResolutionReport) {
			// The manifest is already an input; use it as expected path.
			u.Lockfile.ExpectedPaths = []string{"package.json"}
		},
		"missing beside its own lockfile": func(u *mapdoc.ResolutionUnit, _ *mapdoc.ResolutionReport) {
			lockfile := *u.Lockfile
			*u = lockfileObservedDoc().ResolutionUnits.Units[0]
			u.Lockfile = &lockfile
			u.Lockfile.ExpectedPaths = []string{"other.lock"}
		},
		"gap that is a manifest": func(u *mapdoc.ResolutionUnit, _ *mapdoc.ResolutionReport) {
			*u = lockfileObservedDoc().ResolutionUnits.Units[0]
			u.Lockfile.ExpectedPaths = []string{"package.json"}
			u.Lockfile.Reasons = []string{"members_without_lockfile"}
		},
		"gap without a path": func(u *mapdoc.ResolutionUnit, _ *mapdoc.ResolutionReport) {
			*u = lockfileObservedDoc().ResolutionUnits.Units[0]
			u.Lockfile.Reasons = []string{"members_without_lockfile"}
		},
		"gap without a reason": func(u *mapdoc.ResolutionUnit, _ *mapdoc.ResolutionReport) {
			*u = lockfileObservedDoc().ResolutionUnits.Units[0]
			u.Lockfile.ExpectedPaths = []string{"a/package-lock.json"}
		},
		"gap that is in the inventory": func(u *mapdoc.ResolutionUnit, r *mapdoc.ResolutionReport) {
			*u = lockfileObservedDoc().ResolutionUnits.Units[0]
			u.Lockfile.ExpectedPaths = []string{"a/package-lock.json"}
			u.Lockfile.Reasons = []string{"members_without_lockfile"}
			r.Unassigned = append(r.Unassigned, mapdoc.ResolutionUnassigned{Path: "a/package-lock.json", Reason: "unowned_lockfile"})
		},
		"indeterminate path that is a manifest": func(u *mapdoc.ResolutionUnit, _ *mapdoc.ResolutionReport) {
			u.Lockfile.State = "indeterminate"
			u.Lockfile.ExpectedPaths = []string{"package.json"}
			u.Lockfile.Reasons = []string{"lockfile_uninspected"}
		},
		"missing expected path in unassigned": func(u *mapdoc.ResolutionUnit, r *mapdoc.ResolutionReport) {
			r.Unassigned = append(r.Unassigned, mapdoc.ResolutionUnassigned{Path: "package-lock.json", Reason: "competing_roots"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := lockfileDoc()
			mutate(&d.ResolutionUnits.Units[0], d.ResolutionUnits)
			if _, err := mapdoc.Normalize(d); err == nil {
				t.Fatal("accepted invalid lockfile observation")
			}
		})
	}
	// Verify valid cases still pass.
	if _, err := mapdoc.Normalize(lockfileDoc()); err != nil {
		t.Fatalf("valid missing lockfile: %v", err)
	}
	if _, err := mapdoc.Normalize(lockfileObservedDoc()); err != nil {
		t.Fatalf("valid observed lockfile: %v", err)
	}
	// A confirmed gap, with or without a reason of a later release.
	for _, reasons := range [][]string{{"members_without_lockfile"}, {"members_without_lockfile", "a_later_reason"}, {"a_later_reason"}} {
		d := lockfileObservedDoc()
		d.ResolutionUnits.Units[0].Lockfile.ExpectedPaths = []string{"a/package-lock.json"}
		d.ResolutionUnits.Units[0].Lockfile.Reasons = reasons
		if _, err := mapdoc.Normalize(d); err != nil {
			t.Errorf("valid gap with %v: %v", reasons, err)
		}
	}
	// Missing with a compatible reason is allowed.
	d := lockfileDoc()
	d.ResolutionUnits.Units[0].Lockfile.Reasons = []string{"locking_not_enabled"}
	if _, err := mapdoc.Normalize(d); err != nil {
		t.Fatalf("missing with locking_not_enabled should be valid: %v", err)
	}
	// A role alone does not make an input the lockfile of the unit.
	for _, tc := range []struct {
		ecosystem, manager, file, role string
		valid                          bool
	}{
		{"npm", "npm", "package-lock.json", "lockfile", true},
		{"pnpm", "pnpm", "a/pnpm-lock.yaml", "nested-lock", true},
		{"npm", "rush", "common/config/rush/pnpm-lock.yaml", "lockfile", true},
		{"nuget", "nuget", "locks/custom.json", "lockfile", true},
		{"python", "uv", "uv.lock", "environment-input", true},
		{"python", "pixi", "pixi.lock", "environment-input", true},
		{"python", "unknown", "pylock.dev.toml", "environment-input", true},
		{"python", "uv", "uv.toml", "environment-input", false},
		{"gradle", "gradle", "gradle.lockfile", "dependency-lock", true},
		{"gradle", "gradle", "gradle/dependency-locks/a.lockfile", "dependency-lock", true},
		{"gradle", "gradle", "buildscript-gradle.lockfile", "dependency-lock", false},
		{"gradle", "gradle", "settings-gradle.lockfile", "dependency-lock", false},
		{"bazel", "bazel", "maven_install.json", "additional-lockfile", false},
		{"npm", "nuget", "package-lock.json", "lockfile", false},
		{"python", "npm", "uv.lock", "environment-input", false},
		// A later release can add managers and ecosystems.
		{"npm", "later", "package-lock.json", "lockfile", true},
		{"later", "npm", "package-lock.json", "lockfile", true},
	} {
		d := lockfileObservedDoc()
		u := &d.ResolutionUnits.Units[0]
		u.Ecosystem, u.AdapterVersion, u.ID = tc.ecosystem, "later", tc.ecosystem+":package.json"
		u.Inputs[0].Path, u.Inputs[0].Roles = tc.file, []string{tc.role}
		u.Fingerprint.Digest = mapdoc.ResolutionDigest(u.Inputs)
		u.Lockfile.Manager, u.Lockfile.Paths = tc.manager, []string{tc.file}
		if _, err := mapdoc.Normalize(d); (err == nil) != tc.valid {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	// A Node unit with a lockfile of its own has something to lock.
	for _, status := range []string{"complete", "nonregular"} {
		d := lockfileObservedDoc()
		u := &d.ResolutionUnits.Units[0]
		u.Lockfile.State, u.Lockfile.Paths, u.Lockfile.Reasons = "not_applicable", []string{}, []string{"no_declared_dependencies"}
		if status != "complete" {
			u.Inputs[0].Status, u.Inputs[0].SHA256 = status, ""
			u.Fingerprint.Status, u.Fingerprint.Digest, u.Coverage.LocalInputs = "partial", "", "partial"
			u.ReasonCodes = []string{"input_" + status}
		}
		if _, err := mapdoc.Normalize(d); (err == nil) != (status != "complete") {
			t.Errorf("not_applicable beside a %s lockfile: %v", status, err)
		}
	}
	// Legacy maps without a lockfile object still read.
	d2 := lockfileDoc()
	d2.ResolutionUnits.Units[0].Lockfile = nil
	if _, err := mapdoc.Normalize(d2); err != nil {
		t.Fatalf("unit without lockfile object: %v", err)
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
