// Package resolution inventories observed dependency inputs without evaluating builds.
package resolution

import (
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// DefaultWork bounds membership traversal and repeated evidence across units.
const DefaultWork = 100_000
const MaxWork = 1_000_000

const Version = resolutionrules.Version
const RuleSet = resolutionrules.Current
const FingerprintRuleSet = mapdoc.ResolutionFingerprintRuleSet

// InputObservation contains a bounded selected-source read, never retained bytes.
// Only complete regular files can supply a SHA256 digest.
type InputObservation struct {
	Path, SHA256, Status string
	MavenConfig          bool
}
type Input = mapdoc.ResolutionInput
type ExternalReference = mapdoc.ResolutionExternalReference
type Relationship = mapdoc.ResolutionRelationship
type Coverage = mapdoc.ResolutionCoverage
type Fingerprint = mapdoc.ResolutionFingerprint
type Unit = mapdoc.ResolutionUnit
type Unassigned = mapdoc.ResolutionUnassigned
type Fragment = mapdoc.ResolutionReport
