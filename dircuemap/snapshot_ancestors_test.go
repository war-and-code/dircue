package dircuemap_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestSavedSubtreeAncestorEvidence(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{"mod/package.json": `{"name":"demo"}`})
	git := scopeGitFixture(t, root)
	opts := snapshotOptions()
	opts.Map.Source = "git"
	opts.Map.Tree = git("rev-parse", "HEAD:mod")
	s, err := dircuemap.Snapshot(t.Context(), filepath.Join(root, "mod"), opts)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Selection.AncestorInputsUninspected || len(s.Map.ResolutionUnits.Units) != 1 {
		t.Fatal("tree replay lost the subtree boundary")
	}
	// A snapshot predating the selection flag has a valid local digest
	// and only a source warning to identify the missing ancestor context.
	s.Selection.AncestorInputsUninspected = false
	u := &s.Map.ResolutionUnits.Units[0]
	u.Fingerprint.Status, u.Coverage.LocalInputs = "complete", "complete"
	u.Fingerprint.Digest = mapdoc.ResolutionDigest(u.Inputs)
	u.ReasonCodes = []string{}
	saved := snapshotBytes(t, s)
	c := compareSaved(t, saved, saved)
	row := c.ResolutionUnits.Units[0]
	if !c.Base.Selection.AncestorInputsUninspected || row.Status != "unmappable" ||
		row.Reason != "git_subtree_ancestor_inputs_uninspected" || !slices.Contains(row.DependencyDelta.Reasons, row.Reason) {
		t.Fatalf("legacy ancestor evidence lost: %+v", row)
	}
}
