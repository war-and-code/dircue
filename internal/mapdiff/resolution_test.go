package mapdiff

import (
	"testing"

	"github.com/war-and-code/dircue/pkg/mapdoc"
)

func TestUnitRemovalUsesBothInventories(t *testing.T) {
	unit := func(id string) mapdoc.ResolutionUnit {
		return mapdoc.ResolutionUnit{ID: id, Fingerprint: mapdoc.ResolutionFingerprint{Status: "complete", Digest: id}, Inputs: []mapdoc.ResolutionInput{{Path: id, Status: "complete", Roles: []string{"parent"}}}}
	}
	a, b := &mapdoc.ResolutionReport{InventoryComplete: true}, &mapdoc.ResolutionReport{InventoryComplete: true}
	a.Units = []mapdoc.ResolutionUnit{unit("old/pom.xml")}
	b.Units = []mapdoc.ResolutionUnit{unit("new/pom.xml")}
	result := compareUnits(a, b)
	if result.Uncertain || len(result.Units) != 2 || result.Units[0].Status != "added" || result.Units[1].Status != "removed" || result.Units[1].Inputs[0].BaseRoles[0] != "parent" {
		t.Fatal(result)
	}
	b.Unassigned = []mapdoc.ResolutionUnassigned{{Path: "old/pom.xml", Reason: "ambiguous"}}
	result = compareUnits(a, b)
	if !result.Uncertain || result.Units[1].Status != "unmappable" || len(result.Unmappable) != 1 {
		t.Fatal(result)
	}
}
