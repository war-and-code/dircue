package resolution

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func observation(p, contents string) InputObservation {
	s := sha256.Sum256([]byte(contents))
	return InputObservation{Path: p, SHA256: hex.EncodeToString(s[:]), Status: "complete"}
}

func project(id, artifact string) declarations.Project {
	return declarations.Project{ID: id, Kind: "maven", Requirements: []declarations.Requirement{{Kind: "maven-groupId", Value: "example", State: "declared"}, {Kind: "maven-artifactId", Value: artifact, State: "declared"}, {Kind: "maven-version", Value: "1", State: "declared"}}}
}

func parent(p *declarations.Project, target string) {
	p.Requirements = append(p.Requirements, declarations.Requirement{Kind: "maven-parent", Value: "example:parent:1", State: "declared"})
	p.References = append(p.References, declarations.Reference{Kind: "parent", Target: target, State: "declared", Evidence: p.ID})
}

func TestSharedParentFingerprintIsolation(t *testing.T) {
	a, b, p := project("a/pom.xml", "a"), project("b/pom.xml", "b"), project("parent/pom.xml", "parent")
	parent(&a, p.ID)
	parent(&b, p.ID)
	report := &declarations.Report{Status: "complete", Projects: []declarations.Project{b, p, a}}
	obs := []InputObservation{observation(a.ID, "a"), observation(b.ID, "b"), observation(p.ID, "p"), observation("README.md", "readme")}
	base := Build(report, obs, true, 0)
	if len(base.Units) != 3 {
		t.Fatal(base)
	}
	for _, tc := range []struct {
		index   int
		changed []int
	}{{0, []int{0}}, {1, []int{1}}, {2, []int{0, 1, 2}}, {3, nil}} {
		next := append([]InputObservation{}, obs...)
		next[tc.index] = observation(next[tc.index].Path, "changed")
		got := Build(report, next, true, 0)
		for i, u := range base.Units {
			want := false
			for _, j := range tc.changed {
				if i == j {
					want = true
				}
			}
			if (u.Fingerprint.Digest != got.Units[i].Fingerprint.Digest) != want {
				t.Fatalf("input %d unit %d digest isolation failed", tc.index, i)
			}
			if u.ID != got.Units[i].ID {
				t.Fatal("content changed identity")
			}
		}
	}
	reversed := []InputObservation{obs[3], obs[2], obs[1], obs[0]}
	if !reflect.DeepEqual(base, Build(report, reversed, true, 0)) {
		t.Fatal("input order changed result")
	}
}

func TestAggregationAndAmbiguity(t *testing.T) {
	a, b, c := project("a/pom.xml", "a"), project("b/pom.xml", "b"), project("child/pom.xml", "child")
	module := declarations.Reference{Kind: "module", Target: c.ID, State: "declared"}
	a.References = []declarations.Reference{module}
	b.References = []declarations.Reference{module}
	obs := []InputObservation{observation(a.ID, "a"), observation(b.ID, "b"), observation(c.ID, "c")}
	report := &declarations.Report{Status: "complete", Projects: []declarations.Project{a, b, c}}
	got := Build(report, obs, true, 0)
	if len(got.Unassigned) != 1 || got.Unassigned[0].Reason != "competing_roots" {
		t.Fatal(got)
	}
	for _, u := range got.Units {
		if u.Fingerprint.Digest != "" {
			t.Fatal("ambiguous unit fingerprint")
		}
	}
	report.Projects = []declarations.Project{a, c}
	got = Build(report, obs[:1], true, 0)
	if got.Units[0].Coverage.LocalInputs != "partial" {
		t.Fatal("missing bytes complete")
	}
}

func TestUncertaintyAndCoordinateChecks(t *testing.T) {
	a, p := project("a/pom.xml", "a"), project("parent/pom.xml", "wrong")
	parent(&a, p.ID)
	report := &declarations.Report{Status: "complete", Projects: []declarations.Project{a, p}}
	obs := []InputObservation{observation(a.ID, "a"), observation(p.ID, "p"), {Path: "unparsed/pom.xml", Status: "oversize"}}
	got := Build(report, obs, true, 0)
	if got.Units[0].Fingerprint.Digest != "" || got.Units[0].ExternalReferences[0].Reason != "parent_coordinates_unconfirmed" || len(got.Unassigned) != 1 {
		t.Fatal(got)
	}
	p = project(p.ID, "parent")
	report.Projects[1] = p
	for _, status := range []string{"unreadable", "oversize", "nonregular", "changed"} {
		obs[1].Status = status
		got = Build(report, obs, true, 0)
		if got.Units[0].Fingerprint.Digest != "" {
			t.Fatal(status)
		}
	}
	got = Build(report, obs, false, 0)
	if got.InventoryComplete || got.Units[0].Coverage.LocalMembership != "partial" {
		t.Fatal(got)
	}
}

func TestCyclesAndConditionalModules(t *testing.T) {
	a, b := project("a/pom.xml", "a"), project("b/pom.xml", "b")
	a.References = []declarations.Reference{{Kind: "module", Target: b.ID, State: "declared"}}
	b.References = []declarations.Reference{{Kind: "module", Target: a.ID, State: "declared"}}
	report := &declarations.Report{Status: "complete", Projects: []declarations.Project{a, b}}
	obs := []InputObservation{observation(a.ID, "a"), observation(b.ID, "b")}
	got := Build(report, obs, true, 0)
	if len(got.Unassigned) != 2 || len(got.Units) != 0 {
		t.Fatal(got)
	}
	report.Projects[0].References[0].Condition = "profile=x"
	report.Projects[1].References = nil
	got = Build(report, obs, true, 0)
	if len(got.Units) != 2 || got.Units[0].Fingerprint.Digest != "" || got.Units[1].Fingerprint.Digest != "" {
		t.Fatal(got)
	}
}

func TestDigestFramingAndRoles(t *testing.T) {
	h := observation("pom.xml", "<project/>").SHA256
	in := []Input{{Path: "pom.xml", SHA256: h, Roles: []string{"manifest"}}}
	got := mapdoc.ResolutionDigest(in)
	const want = "51aa03e5c04bc0c75acb6269f5794888d58e4657786a51a5d2d02e1f5e28c799"
	if got != want {
		t.Fatalf("vector = %s", got)
	}
	in = append(in, Input{Path: "pom.xml", SHA256: h, Roles: []string{"parent"}})
	if mapdoc.ResolutionDigest(in) != got {
		t.Fatal("duplicate role changed digest")
	}
	in[0].Path = "é/pom.xml"
	if mapdoc.ResolutionDigest(in) == got {
		t.Fatal("path missing from digest")
	}
}

func TestReachableAggregationCycle(t *testing.T) {
	a, b, c := project("a/pom.xml", "a"), project("b/pom.xml", "b"), project("c/pom.xml", "c")
	a.References = []declarations.Reference{{Kind: "module", Target: b.ID, State: "declared"}}
	b.References = []declarations.Reference{{Kind: "module", Target: c.ID, State: "declared"}}
	c.References = []declarations.Reference{{Kind: "module", Target: b.ID, State: "declared"}}
	got := Build(&declarations.Report{Status: "complete", Projects: []declarations.Project{a, b, c}}, []InputObservation{observation(a.ID, "a"), observation(b.ID, "b"), observation(c.ID, "c")}, true, 0)
	if len(got.Units) != 1 || got.Units[0].Fingerprint.Digest != "" {
		t.Fatal(got)
	}
}

func TestBOMAndDisabledParentLookup(t *testing.T) {
	a, b := project("a/pom.xml", "a"), project("bom/pom.xml", "bom")
	a.Requirements = append(a.Requirements, declarations.Requirement{Kind: "maven-parent", Value: "external:parent:1", State: "declared"}, declarations.Requirement{Kind: "maven-parent-lookup", Value: "repository_only", State: "declared"}, declarations.Requirement{Kind: "maven-bom-import", Value: "example:bom:1", State: "declared"})
	got := Build(&declarations.Report{Status: "complete", Projects: []declarations.Project{a, b}}, []InputObservation{observation(a.ID, "a"), observation(b.ID, "b")}, true, 0)
	u := got.Units[0]
	if len(u.Inputs) != 2 || u.Inputs[1].Roles[0] != "bom-import" || u.ExternalReferences[0].Value != "external:parent:1" || u.Coverage.ExternalInputs != "unknown" {
		t.Fatal(u)
	}
}

func TestLargeSharingBound(t *testing.T) {
	if testing.Short() {
		t.Skip("bounded sharing stress")
	}
	report := &declarations.Report{Status: "complete"}
	obs := []InputObservation{}
	// 400 roots share a 400-module chain: an uncapped inventory retains 160k memberships.
	for i := 0; i < 800; i++ {
		id := fmt.Sprintf("p%04d/pom.xml", i)
		p := project(id, fmt.Sprint(i))
		target := ""
		if i < 400 {
			target = "p0400/pom.xml"
		} else if i < 799 {
			target = fmt.Sprintf("p%04d/pom.xml", i+1)
		}
		if target != "" {
			p.References = []declarations.Reference{{Kind: "module", Target: target, State: "declared"}}
		}
		report.Projects = append(report.Projects, p)
		obs = append(obs, observation(id, "x"))
	}
	got := Build(report, obs, true, 0)
	if !got.InventoryComplete || len(got.Units) != 400 || len(got.Unassigned) != 400 {
		t.Fatalf("shared chain: complete=%t, roots=%d, unassigned=%d", got.InventoryComplete, len(got.Units), len(got.Unassigned))
	}
	for _, u := range got.Units {
		if len(u.Members) != 1 || u.Fingerprint.Status != "partial" || len(u.ReasonCodes) != 1 || u.ReasonCodes[0] != "competing_roots" {
			t.Fatal(u)
		}
	}
	got = Build(report, obs, true, 1000)
	if got.InventoryComplete {
		t.Fatal("work limit not reported")
	}
	accounted := map[string]int{}
	for _, x := range got.Unassigned {
		accounted[x.Path]++
	}
	for _, u := range got.Units {
		for _, id := range u.Members {
			accounted[id]++
		}
		if u.Fingerprint.Digest != "" {
			t.Fatal("limited traversal retained digest")
		}
	}
	for _, p := range report.Projects {
		if accounted[p.ID] != 1 {
			t.Fatalf("%s accounted for %d times", p.ID, accounted[p.ID])
		}
	}
}

func TestInputSetChangesAndConflictingObservations(t *testing.T) {
	h := observation("pom.xml", "same").SHA256
	base := []Input{{Path: "pom.xml", SHA256: h}}
	renamed := []Input{{Path: "other/pom.xml", SHA256: h}}
	added := append(append([]Input{}, base...), renamed...)
	if mapdoc.ResolutionDigest(base) == mapdoc.ResolutionDigest(renamed) || mapdoc.ResolutionDigest(added) == mapdoc.ResolutionDigest(base) || mapdoc.ResolutionDigest(added) == mapdoc.ResolutionDigest(renamed) {
		t.Fatal("path addition/removal/rename collision")
	}
	if mapdoc.ResolutionDigest([]Input{{Path: "pom.xml", SHA256: h}, {Path: "pom.xml", SHA256: observation("pom.xml", "different").SHA256}}) != "" {
		t.Fatal("conflicting evidence accepted")
	}
	p := project("pom.xml", "a")
	report := &declarations.Report{Status: "complete", Projects: []declarations.Project{p}}
	one := observation(p.ID, "same")
	two := observation(p.ID, "different")
	a, b := Build(report, []InputObservation{one, two}, true, 0), Build(report, []InputObservation{two, one}, true, 0)
	if !reflect.DeepEqual(a, b) || a.Units[0].Fingerprint.Digest != "" {
		t.Fatal("conflicting observations not deterministic partial")
	}
}

func TestExplicitUnresolvedCoordinateDoesNotInherit(t *testing.T) {
	for _, index := range []int{0, 2} {
		p := project("parent/pom.xml", "parent")
		parent(&p, "base/pom.xml")
		p.Requirements[index].State = "unresolved"
		p.Requirements[index].Value = "${unknown}"
		if c, _ := coordinates(p); c.complete() {
			t.Fatalf("accepted unresolved %s", p.Requirements[index].Kind)
		}
	}
	for _, version := range []string{"RELEASE", "LATEST", "[1,2)"} {
		if parseCoordinate("example:parent:" + version).complete() {
			t.Fatalf("accepted dynamic version %q", version)
		}
	}
}

func TestModuleReachableFromRootAndCycleIsUnassigned(t *testing.T) {
	root, cycle, child := project("pom.xml", "root"), project("b/pom.xml", "b"), project("c/pom.xml", "c")
	root.References = []declarations.Reference{{Kind: "module", State: "declared", Target: child.ID, Evidence: root.ID}}
	cycle.References = []declarations.Reference{{Kind: "module", State: "declared", Target: child.ID, Evidence: cycle.ID}, {Kind: "module", State: "declared", Target: cycle.ID, Evidence: cycle.ID}}
	r := &declarations.Report{Status: "complete", Projects: []declarations.Project{root, cycle, child}}
	got := Build(r, []InputObservation{observation(root.ID, "root"), observation(cycle.ID, "cycle"), observation(child.ID, "child")}, true, 0)
	if len(got.Unassigned) != 2 || got.Unassigned[1].Path != child.ID || len(got.Units) != 1 || len(got.Units[0].Members) != 1 || got.Units[0].Fingerprint.Status != "partial" {
		t.Fatalf("ambiguous ownership: %+v", got)
	}
}
