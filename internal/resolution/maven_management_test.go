package resolution

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/declarations"
)

func managementReq(kind, value string) declarations.Requirement {
	return declarations.Requirement{Kind: kind, Value: value, State: "declared"}
}
func TestManagementSharedParentAndBOM(t *testing.T) {
	a, b, p, bom := project("a/pom.xml", "a"), project("b/pom.xml", "b"), project("parent/pom.xml", "parent"), project("bom/pom.xml", "bom")
	parent(&a, p.ID)
	parent(&b, p.ID)
	a.Requirements = append(a.Requirements, managementReq("maven-dependency", "org.example:lib"))
	b.Requirements = append(b.Requirements, managementReq("maven-dependency", "org.example:lib"))
	p.Requirements = append(p.Requirements, managementReq("maven-managed-dependency", "org.example:lib:2"), managementReq("maven-bom-import", "example:bom:1"))
	bom.Requirements = append(bom.Requirements, managementReq("maven-managed-dependency", "org.example:lib:3"))
	report := &declarations.Report{Status: "complete", Projects: []declarations.Project{a, b, p, bom}}
	obs := []InputObservation{observation(a.ID, "a"), observation(b.ID, "b"), observation(p.ID, "p"), observation(bom.ID, "bom")}
	got := Build(report, obs, true, 0)
	for _, u := range got.Units {
		if u.Root != "a" && u.Root != "b" {
			continue
		}
		if u.MavenManagement == nil || len(u.MavenManagement.Declarations) != 1 {
			t.Fatalf("missing observation: %+v", u)
		}
		d := u.MavenManagement.Declarations[0]
		if len(d.Candidates) != 2 || len(d.Reasons) == 0 {
			t.Fatalf("missing candidates/conflict: %+v", d)
		}
		if d.Candidates[0].Path != p.ID || len(d.Candidates[1].Chain) != 2 {
			t.Fatalf("wrong chains: %+v", d.Candidates)
		}
	}
	p.Requirements = p.Requirements[:len(p.Requirements)-2]
	report.Projects[2] = p
	next := Build(report, obs, true, 0)
	for _, u := range next.Units {
		if u.Root == "a" && len(u.MavenManagement.Declarations[0].Candidates) != 0 {
			t.Fatal("deleted candidate survived")
		}
	}
}
func TestManagementLimitDoesNotChangeFingerprint(t *testing.T) {
	p := project("pom.xml", "root")
	for i := 0; i < 100; i++ {
		p.Requirements = append(p.Requirements, managementReq("maven-dependency", fmt.Sprintf("g:a%d", i)))
	}
	report := &declarations.Report{Status: "complete", Projects: []declarations.Project{p}}
	obs := []InputObservation{observation(p.ID, "p")}
	limited := Build(report, obs, true, 150)
	full := Build(report, obs, true, 10000)
	if limited.Units[0].Fingerprint != full.Units[0].Fingerprint || limited.Units[0].MavenManagement.Status != "partial" {
		t.Fatalf("limit changed fingerprint: %+v", limited.Units[0])
	}
}
func BenchmarkManagementSharedParent(b *testing.B) {
	p := project("parent/pom.xml", "parent")
	p.Requirements = append(p.Requirements, managementReq("maven-managed-dependency", "g:a:1"))
	report := &declarations.Report{Status: "complete", Projects: []declarations.Project{p}}
	obs := []InputObservation{observation(p.ID, "p")}
	for i := 0; i < 200; i++ {
		a := project(fmt.Sprintf("app%d/pom.xml", i), "app")
		parent(&a, p.ID)
		a.Requirements = append(a.Requirements, managementReq("maven-dependency", "g:a"))
		report.Projects = append(report.Projects, a)
		obs = append(obs, observation(a.ID, "a"))
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Build(report, obs, true, 0)
	}
}

func TestManagementDefaultsExplicitAndProperty(t *testing.T) {
	p := project("pom.xml", "root")
	direct := managementReq("maven-dependency", "g:a")
	explicit := managementReq("maven-dependency", "g:b:5")
	managed := managementReq("maven-managed-dependency", "g:a:2")
	managed.MavenLiteralVersion = "${revision}"
	other := managementReq("maven-managed-dependency", "g:b:9")
	classifier := "tests"
	mismatch := managementReq("maven-managed-dependency", "g:a:3")
	mismatch.Maven = &declarations.MavenDependencyQualifiers{Classifier: &classifier}
	p.Requirements = append(p.Requirements, direct, explicit, managed, other, mismatch)
	r := Build(&declarations.Report{Status: "complete", Projects: []declarations.Project{p}}, []InputObservation{observation(p.ID, "p")}, true, 0)
	ds := r.Units[0].MavenManagement.Declarations
	if len(ds) != 2 || len(ds[0].Candidates) != 1 || ds[0].Candidates[0].Version != "${revision}" || len(ds[0].Candidates[0].Chain) != 0 || len(ds[1].Candidates) != 0 {
		t.Fatalf("unexpected candidates: %+v", ds)
	}
}

func TestManagementPotentialBOMIsQualified(t *testing.T) {
	p := project("pom.xml", "root")
	managed := managementReq("maven-managed-dependency", "g:a:1")
	managed.PotentialBOM = true
	p.Requirements = append(p.Requirements, managementReq("maven-dependency", "g:a"), managed)
	r := Build(&declarations.Report{Status: "complete", Projects: []declarations.Project{p}}, []InputObservation{observation(p.ID, "p")}, true, 0)
	d := r.Units[0].MavenManagement.Declarations[0]
	if len(d.Candidates) != 1 || !slices.Contains(d.Reasons, "unresolved_or_conditional_candidate") {
		t.Fatalf("unqualified potential BOM: %+v", d)
	}
}

func TestManagementExternalUncertaintyOnlyOnReachablePaths(t *testing.T) {
	a, b := project("a/pom.xml", "a"), project("b/pom.xml", "b")
	a.Requirements = append(a.Requirements, managementReq("maven-dependency", "g:a"))
	u := Unit{Members: []string{a.ID, b.ID}, Coverage: Coverage{LocalInputs: "complete", LocalMembership: "complete"}, ExternalReferences: []ExternalReference{{From: b.ID, Kind: "parent"}}}
	ps := map[string]declarations.Project{a.ID: a, b.ID: b}
	work, size := 100, 10000
	addMavenManagement(&u, ps, nil, &work, &size)
	if slices.Contains(u.MavenManagement.Declarations[0].Reasons, "external_parent_or_bom") {
		t.Fatal("unreachable external parent qualified declaration")
	}
	u.ExternalReferences[0].From = a.ID
	addMavenManagement(&u, ps, nil, &work, &size)
	if !slices.Contains(u.MavenManagement.Declarations[0].Reasons, "external_parent_or_bom") {
		t.Fatal("reachable external parent omitted")
	}
}

func TestMavenWithholdsVersionsBeforeResolution(t *testing.T) {
	const pom = `<project>
<parent><groupId>g</groupId><artifactId>parent</artifactId><version>ghp_CANARY_PARENT</version></parent>
<artifactId>app</artifactId><version>password=CANARY_VERSION</version>
<properties><revision>ghp_CANARY_REVISION</revision></properties>
<dependencies>
<dependency><groupId>g</groupId><artifactId>literal</artifactId><version>ghp_CANARY_LITERAL</version></dependency>
<dependency><groupId>g</groupId><artifactId>prop</artifactId><version>${revision}</version></dependency>
<dependency><groupId>g</groupId><artifactId>inherited</artifactId><version>${project.parent.version}</version></dependency>
<dependency><groupId>g</groupId><artifactId>qualified</artifactId><version>1</version><classifier>ghp_CANARY_CLASSIFIER</classifier><type>token=CANARY_TYPE</type><scope>ghp_CANARY_SCOPE</scope><optional>npm_CANARY_OPTIONAL</optional></dependency>
<dependency><groupId>g</groupId><artifactId>sk-normal</artifactId><version>1.2.3</version><classifier>sources</classifier></dependency>
</dependencies>
<profiles><profile><id>ghp_CANARY_PROFILE</id><modules><module>demo</module></modules></profile></profiles>
<build><plugins><plugin><artifactId>openapi-generator-maven-plugin</artifactId><version>token=CANARY_PLUGIN</version></plugin></plugins></build>
</project>`
	d := declarations.Parse("pom.xml", []byte(pom))
	if len(d.Diagnostics) != 1 || d.Diagnostics[0].Code != "version-withheld" {
		t.Fatal("expected one version warning")
	}
	for _, req := range d.Project.Requirements {
		if strings.Contains(req.MavenLiteralVersion, "CANARY") || req.Value == "[value-withheld]" && req.State != "unresolved" {
			t.Fatal("unsafe version retained or treated as a literal")
		}
	}
	report := &declarations.Report{Status: "partial", Projects: []declarations.Project{*d.Project}, Diagnostics: d.Diagnostics}
	units := Build(report, []InputObservation{observation("pom.xml", pom)}, true, 0)
	if len(units.Units) != 1 || units.Units[0].Fingerprint.Status == "complete" {
		t.Fatal("missing or unqualified resolution unit")
	}
	for _, value := range []any{report, units} {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("CANARY")) {
			t.Fatal("credential-like value reached output")
		}
		for _, want := range []string{"[value-withheld]", "g:sk-normal:1.2.3", "sources"} {
			if !bytes.Contains(data, []byte(want)) {
				t.Errorf("missing %q in %T", want, value)
			}
		}
	}
}
