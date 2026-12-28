package resolution

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/pkg/mapdoc"
)

// AddCargo adds conservative standalone candidates only when Cargo rules were
// requested. Workspace ownership and inherited inputs are not inferred here.
func AddCargo(r *Fragment, files []AdapterFile, limits AdapterLimits) {
	if r == nil {
		return
	}
	limits = limits.Normalized()
	files = slices.Clone(files)
	slices.SortFunc(files, func(a, b AdapterFile) int { return strings.Compare(a.Path, b.Path) })
	count, bytes := 0, 0
	for _, f := range files {
		if path.Base(f.Path) != "Cargo.toml" || !ValidPath(f.Path) {
			continue
		}
		if count >= limits.MaxFiles || int64(bytes+len(f.Data)) > limits.MaxBytes {
			r.InventoryComplete = false
			r.OmittedManifests++
			continue
		}
		count++
		bytes += len(f.Data)
		status := f.Status
		if status == "" {
			status = "uninspected"
		} else if status == "complete" {
			sum := sha256.Sum256(f.Data)
			if hex.EncodeToString(sum[:]) != f.SHA256 {
				status = "invalid_digest"
			}
		}
		in := mapdoc.ResolutionInput{Path: f.Path, Roles: []string{"manifest"}, Status: status}
		if status == "complete" {
			in.SHA256 = f.SHA256
		}
		u := mapdoc.ResolutionUnit{ID: "cargo:" + f.Path, Ecosystem: "cargo", Root: path.Dir(f.Path), AdapterVersion: "cargo-local-inputs-v1", Members: []string{f.Path}, Inputs: []mapdoc.ResolutionInput{in}, ExternalReferences: []mapdoc.ResolutionExternalReference{}, Relationships: []mapdoc.ResolutionRelationship{}, Coverage: mapdoc.ResolutionCoverage{LocalMembership: "partial", LocalInputs: "partial", ExternalInputs: "unknown"}, ReasonCodes: []string{"cargo_workspace_unresolved"}, Fingerprint: mapdoc.ResolutionFingerprint{Algorithm: "sha256", RuleSet: FingerprintRuleSet, Status: "partial"}}
		r.Units = append(r.Units, u)
	}
	slices.SortFunc(r.Units, func(a, b Unit) int { return strings.Compare(a.ID, b.ID) })
}
