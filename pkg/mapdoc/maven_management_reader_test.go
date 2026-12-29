package mapdoc_test

import (
	"encoding/json"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestStrictReaderRejectsUnqualifiedWithheldMavenVersion(t *testing.T) {
	d := resolutionDoc()
	d.ResolutionUnits.Units[0].MavenManagement = &mapdoc.MavenManagementObservation{Version: "1", Status: "partial", Reasons: []string{}, Declarations: []mapdoc.MavenManagementDeclaration{{Path: "pom.xml", Group: "g", Artifact: "a", Type: "jar", Version: "[value-withheld]", State: "declared", Candidates: []mapdoc.MavenManagementCandidate{}, Reasons: []string{"explicit_version", "unresolved_or_conditional_declaration"}}}}
	raw, err := mapdoc.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mapdoc.UnmarshalStrict(raw); err != nil {
		t.Fatalf("qualified observation rejected: %v", err)
	}
	for _, status := range []string{"complete", "partial"} {
		m := d.ResolutionUnits.Units[0].MavenManagement
		m.Status = status
		m.Declarations[0].Reasons = []string{"explicit_version"}
		bad, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mapdoc.UnmarshalStrict(bad); err == nil {
			t.Fatalf("strict reader accepted unqualified withheld version with %s status", status)
		}
	}
}
