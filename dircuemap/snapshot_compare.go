package dircuemap

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/dependencydelta"
	"github.com/war-and-code/dircue/v2/internal/manifestfacts"
	"github.com/war-and-code/dircue/v2/internal/mapdiff"
	"github.com/war-and-code/dircue/v2/internal/registries"
	"github.com/war-and-code/dircue/v2/internal/reportdiff"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/internal/targets"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
	"github.com/war-and-code/dircue/v2/schema"
)

// SnapshotComparison describes observations only. Source identities, local
// input bytes, declarations and caller assertions are independent evidence.
type SnapshotComparison struct {
	SchemaVersion   string            `json:"schema_version"`
	Kind            string            `json:"kind"`
	Base            SnapshotIdentity  `json:"base"`
	Head            SnapshotIdentity  `json:"head"`
	ResolutionUnits UnitChanges       `json:"resolution_units"`
	Targets         TargetChanges     `json:"targets"`
	Unassigned      UnassignedChanges `json:"unassigned"`
	Contexts        ContextChanges    `json:"contexts"`
}

type DeclarationCoverage = declarations.Coverage
type DeclarationLimits = declarations.Limits
type RegistryScope = registries.Scope
type RegistryCoverage = registries.Coverage

type SnapshotIdentity struct {
	SHA256                 string              `json:"snapshot_sha256"`
	Mode                   string              `json:"mode"`
	Tree                   string              `json:"tree,omitempty"`
	Commit                 string              `json:"commit,omitempty"`
	Digest                 *mapdoc.Digest      `json:"digest,omitempty"`
	Selection              *SnapshotSelection  `json:"selection,omitempty"`
	ResolutionVersion      string              `json:"resolution_version,omitempty"`
	ResolutionRules        string              `json:"resolution_rules,omitempty"`
	RegistryVersion        string              `json:"registry_version"`
	RegistryScope          RegistryScope       `json:"registry_scope"`
	RegistryCoverage       RegistryCoverage    `json:"registry_coverage"`
	DeclarationLimits      DeclarationLimits   `json:"declaration_limits"`
	DeclarationCoverage    DeclarationCoverage `json:"declaration_coverage"`
	EcosystemBudgets       bool                `json:"ecosystem_budgets"`
	ManifestFactsTruncated bool                `json:"manifest_facts_truncated,omitempty"`
	TargetCoverage         *TargetCoverage     `json:"target_coverage,omitempty"`
	TargetOmissions        map[string]int64    `json:"target_omissions,omitempty"`
	DeclarationsVersion    string              `json:"declarations_version"`
	ManifestFactsVersion   string              `json:"manifest_facts_version,omitempty"`
	TargetVersion          string              `json:"target_version,omitempty"`
	TargetLimits           *TargetLimits       `json:"target_limits,omitempty"`
}

type ComparisonCoverage struct {
	Compatibility string   `json:"compatibility"`
	Coverage      string   `json:"coverage"`
	Reasons       []string `json:"reasons"`
	Omitted       int      `json:"omitted"`
}

type UnitChanges struct {
	ComparisonCoverage
	Units []UnitChange `json:"units"`
}
type InputChange = mapdiff.InputChange
type DependencyDelta = dependencydelta.Delta
type DirectDeclaration = dependencydelta.Declaration
type DeclarationChange = dependencydelta.Change
type StructuralChange = dependencydelta.Signal
type UnitChange struct {
	ID              string          `json:"id"`
	Ecosystem       string          `json:"ecosystem"`
	Status          string          `json:"status"`
	Reason          string          `json:"reason,omitempty"`
	BaseAdapter     string          `json:"base_adapter,omitempty"`
	HeadAdapter     string          `json:"head_adapter,omitempty"`
	BaseFingerprint string          `json:"base_fingerprint,omitempty"`
	HeadFingerprint string          `json:"head_fingerprint,omitempty"`
	OmittedInputs   int             `json:"omitted_inputs,omitempty"`
	Inputs          []InputChange   `json:"inputs"`
	DependencyDelta DependencyDelta `json:"dependency_delta"`
}

type ContextChanges struct {
	ComparisonCoverage
	Entries []ContextChange `json:"entries"`
}
type ContextChange struct {
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	Scope      string `json:"scope"`
	BaseSHA256 string `json:"base_sha256,omitempty"`
	HeadSHA256 string `json:"head_sha256,omitempty"`
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
}

type savedSnapshot struct {
	SnapshotReport
	identity SnapshotIdentity
	owners   map[contextSubject]*mapdoc.ResolutionUnit
}

var errInvalidSnapshot = errors.New("invalid saved snapshot")

// ReadSnapshot validates bounded, untrusted bytes without opening any paths in
// the document. A valid report does not authenticate its producer.
func ReadSnapshot(data []byte) (*SnapshotReport, error) {
	s, err := readSnapshot(data)
	if err != nil {
		return nil, err
	}
	return &s.SnapshotReport, nil
}

func readSnapshot(data []byte) (*savedSnapshot, error) {
	value, err := reportdiff.DecodeJSON(data)
	if errors.Is(err, reportdiff.ErrLimit) {
		return nil, err
	}
	if err != nil || schema.ValidateSnapshot(value) != nil {
		return nil, errInvalidSnapshot
	}
	var s SnapshotReport
	if json.Unmarshal(data, &s) != nil || mapdoc.Validate(s.Map) != nil {
		return nil, errInvalidSnapshot
	}
	s.Map, err = mapdoc.Normalize(s.Map)
	if err != nil {
		return nil, errInvalidSnapshot
	}
	if s.Targets != nil && targets.Validate((*targets.Report)(s.Targets), &s.Map) != nil {
		return nil, errInvalidSnapshot
	}
	s.Contexts, err = canonicalContexts(s.Contexts)
	if err != nil {
		return nil, errInvalidSnapshot
	}
	if !reportdiff.ValidProfileStates(*s.Profile) || !s.ManifestFacts.Consistent() || !s.consistentEvidence() {
		return nil, errInvalidSnapshot
	}
	if s.Selection != nil && s.Selection.AncestorInputsUninspected && s.Map.Source.Mode != "git" {
		return nil, errInvalidSnapshot
	}
	// Early v2 snapshots predate the explicit subtree flag. The original Git
	// warning and the saved unit evidence still establish the same boundary.
	s.qualifyAncestorInputs()
	owners, err := s.resolveContexts()
	if err != nil {
		return nil, errInvalidSnapshot
	}
	return &savedSnapshot{SnapshotReport: s, owners: owners}, nil
}

func loadSnapshot(data []byte, role string) (*savedSnapshot, error) {
	s, err := readSnapshot(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", role, err)
	}
	digest := sha256.Sum256(data)
	src := s.Map.Source
	id := SnapshotIdentity{
		SHA256: hex.EncodeToString(digest[:]), Mode: src.Mode, Tree: src.Tree, Commit: src.Commit, Digest: src.Digest, Selection: s.Selection,
		DeclarationCoverage: s.Profile.Declarations.Coverage,
		DeclarationsVersion: s.Profile.Declarations.ProviderVersion,
		DeclarationLimits:   s.Profile.Declarations.Limits,
		EcosystemBudgets:    s.Profile.Declarations.EcosystemBudgets,
		RegistryScope:       s.Profile.Registries.Scope,
		RegistryCoverage:    s.Profile.Registries.Coverage,
		RegistryVersion:     s.Profile.Registries.RuleVersion,
	}
	if r := s.Map.ResolutionUnits; r != nil {
		id.ResolutionRules = r.RuleSet
		id.ResolutionVersion = r.Version
	}
	if s.Targets != nil {
		id.TargetVersion = s.Targets.Version
		id.TargetCoverage = &s.Targets.Coverage
		id.TargetOmissions = s.Targets.Omissions
		id.TargetLimits = &s.Targets.Limits
	}
	if s.ManifestFacts != nil {
		id.ManifestFactsVersion = s.ManifestFacts.Version
		id.ManifestFactsTruncated = s.ManifestFacts.Truncated
	}
	s.identity = id
	return s, nil
}

func (c *ComparisonCoverage) limit(reason string) {
	if c.Coverage == "complete" {
		c.Coverage = "partial"
	}
	if !slices.Contains(c.Reasons, reason) {
		c.Reasons = append(c.Reasons, reason)
	}
}
func (c *ComparisonCoverage) unavailable(reason string) {
	c.Coverage = "unavailable"
	if c.Compatibility == "comparable" {
		c.Compatibility = "unavailable"
	}
	c.limit(reason)
	// Row-level explanations use the scope failure ahead of lesser limits.
	i := slices.Index(c.Reasons, reason)
	c.Reasons[0], c.Reasons[i] = c.Reasons[i], c.Reasons[0]
}
func (c *ComparisonCoverage) incompatible(reason string) {
	c.Compatibility = "incompatible"
	c.unavailable(reason)
}

func selectionCoverage(a, b *savedSnapshot) ComparisonCoverage {
	c := ComparisonCoverage{Compatibility: "comparable", Coverage: "complete", Reasons: []string{}}
	x, y := a.Selection, b.Selection
	switch {
	case x == nil || y == nil:
		c.unavailable("missing_selection")
	case a.Map.Source.Mode != b.Map.Source.Mode || x.ScopeSHA256 != y.ScopeSHA256:
		c.incompatible("selection_scope_changed")
	case x.TreeSize != y.TreeSize || x.FileBytes != y.FileBytes || x.ErrorPolicy != y.ErrorPolicy || x.SummarizeTrees != y.SummarizeTrees && a.Map.Source.Mode == "directory":
		c.limit("selection_limits_changed")
	}
	return c
}

func unitCoverage(a, b *savedSnapshot) ComparisonCoverage {
	c := selectionCoverage(a, b)
	x, y := a.Map.ResolutionUnits, b.Map.ResolutionUnits
	switch {
	case x == nil || y == nil:
		c.unavailable("missing_inventory")
	case x.Version != y.Version || x.Version != resolutionrules.Version || x.RuleSet != y.RuleSet || !slices.Contains([]string{resolutionrules.Current, resolutionrules.Previous, resolutionrules.Legacy}, x.RuleSet):
		c.incompatible("incompatible_rules")
	case !x.InventoryComplete || !y.InventoryComplete:
		c.limit("incomplete_inventory")
	}
	if l, r := a.Selection, b.Selection; l != nil && r != nil && (l.ResolutionFiles != r.ResolutionFiles || l.ResolutionWork != r.ResolutionWork || l.ResolutionBytes != r.ResolutionBytes || l.ResolutionLockfileBytes != r.ResolutionLockfileBytes) {
		c.limit("resolution_limits_changed")
	}
	return c
}

func declarationCoverage(a, b *savedSnapshot) ComparisonCoverage {
	c := unitCoverage(a, b)
	x, y := a.Profile.Declarations, b.Profile.Declarations
	switch {
	case x.Provider != "dircue" || x.Provider != y.Provider || x.ProviderVersion != y.ProviderVersion || x.ProviderVersion != declarations.ProviderVersion || x.Selection != y.Selection:
		c.incompatible("incompatible_declarations")
	case x.Status == "skipped" || y.Status == "skipped":
		c.unavailable("missing_declaration_observation")
	case a.ManifestFacts == nil || b.ManifestFacts == nil:
		c.unavailable("missing_manifest_facts")
	case a.ManifestFacts.Version != manifestfacts.Version || a.ManifestFacts.Version != b.ManifestFacts.Version:
		c.incompatible("incompatible_manifest_facts")
	case a.ManifestFacts.Truncated || b.ManifestFacts.Truncated:
		c.limit("missing_or_truncated_input")
	}
	if a.identity.RegistryVersion != b.identity.RegistryVersion || !reflect.DeepEqual(a.identity.RegistryScope, b.identity.RegistryScope) {
		c.limit("registry_observer_changed")
	}
	if x.EcosystemBudgets != y.EcosystemBudgets || !reflect.DeepEqual(x.Limits, y.Limits) {
		c.limit("declaration_limits_changed")
	}
	return c
}

// Limit each independent population so one noisy inventory cannot consume
// the entire response. Charge encoded JSON, including escaping and delimiters.
type diffBudget struct{ rows, bytes int }

func (b *diffBudget) take(row any, rows int) bool {
	if rows > b.rows || b.bytes <= 0 {
		return false
	}
	data, err := json.Marshal(row)
	if err != nil || len(data)+1 > b.bytes {
		return false
	}
	b.rows -= rows
	b.bytes -= len(data) + 1
	return true
}

func unionIDs[V any](a, b map[string]V) []string {
	ids := slices.Collect(maps.Keys(a))
	for id := range b {
		if _, ok := a[id]; !ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func unitIndex(r *mapdoc.ResolutionReport) map[string]*mapdoc.ResolutionUnit {
	m := map[string]*mapdoc.ResolutionUnit{}
	if r != nil {
		for i := range r.Units {
			u := &r.Units[i]
			m[u.ID] = u
		}
	}
	return m
}

func ancestorGap(old, next *mapdoc.ResolutionUnit) string {
	for _, reason := range []string{uninspectedAncestors, outsideParent, missingCentralInput, msbuildVersionExpression, "outside_selected_inventory"} {
		if old != nil && slices.Contains(old.ReasonCodes, reason) || next != nil && slices.Contains(next.ReasonCodes, reason) {
			return reason
		}
	}
	return ""
}

func compareResolution(a, b *savedSnapshot, budget diffBudget) UnitChanges {
	out := UnitChanges{ComparisonCoverage: unitCoverage(a, b), Units: []UnitChange{}}
	r := mapdiff.CompareUnits(a.Map.ResolutionUnits, b.Map.ResolutionUnits)
	if r == nil {
		return out
	}
	x, y := unitIndex(a.Map.ResolutionUnits), unitIndex(b.Map.ResolutionUnits)
	dscope := declarationCoverage(a, b)
	left := dependencydelta.NewIndex(a.Profile.Declarations, a.ManifestFacts)
	right := dependencydelta.NewIndex(b.Profile.Declarations, b.ManifestFacts)
	if len(r.Unmappable) > 0 {
		out.limit("unassigned_manifests")
	}
	// Preserve changed evidence ahead of unchanged rows under output pressure.
	slices.SortStableFunc(r.Units, func(x, y mapdiff.UnitChange) int { return cmp.Compare(priority(x.Status), priority(y.Status)) })
	for _, u := range r.Units {
		if budget.rows < 1 || budget.bytes < 128 || len(u.ID) > reportdiff.MaxFieldValueBytes {
			out.Omitted++
			continue
		}
		old, next := x[u.ID], y[u.ID]
		row := UnitChange{ID: u.ID, Status: u.Status, Reason: u.Reason, Inputs: u.Inputs}
		if old != nil {
			row.Ecosystem = old.Ecosystem
			row.BaseFingerprint = old.Fingerprint.Digest
			row.BaseAdapter = old.AdapterVersion
		}
		if next != nil {
			row.Ecosystem = next.Ecosystem
			row.HeadFingerprint = next.Fingerprint.Digest
			row.HeadAdapter = next.AdapterVersion
		}
		reasons := dscope.Reasons
		if out.Compatibility != "comparable" {
			row.Status = "unmappable"
			row.Reason = out.Reasons[0]
			row.Inputs = []InputChange{}
		} else if row.Reason == "incomplete_inputs" {
			if gap := ancestorGap(old, next); gap != "" {
				row.Reason = gap
				out.limit(gap)
				reasons = append(reasons, gap)
			}
		}
		if row.Status == "unmappable" {
			out.limit("unmappable_unit")
		}
		switch {
		case dscope.Compatibility != "comparable":
			row.DependencyDelta = dependencydelta.Unavailable(dscope.Reasons[0])
		case row.Reason == "incompatible_rules" || row.Reason == "incompatible_fingerprints" || row.Status == "unmappable" && (old == nil || next == nil):
			row.DependencyDelta = dependencydelta.Unavailable(row.Reason)
		default:
			row.DependencyDelta = dependencydelta.Compare(old, next, left, right, dependencydelta.Limits{
				Rows:        max(1, budget.rows-1),
				OutputBytes: max(256, budget.bytes-512),
				ValueBytes:  reportdiff.MaxFieldValueBytes,
			}, reasons...)
		}
		d := &row.DependencyDelta
		if d.Coverage != "complete" {
			out.limit("limited_declarations")
		}
		if slices.Contains(d.Reasons, "delta_limit_reached") {
			out.limit("delta_limit_reached")
		}
		if !retainUnit(&row, &budget, &out.ComparisonCoverage) {
			out.Omitted++
			continue
		}
		out.Units = append(out.Units, row)
	}
	if out.Omitted > 0 {
		out.limit("delta_limit_reached")
	}
	return out
}

func (u UnitChange) rows() int {
	d := u.DependencyDelta
	return 1 + len(u.Inputs) + len(d.Added) + len(d.Removed) + len(d.Changed) + len(d.StructuralChanges)
}

// Keep the independently bounded declaration delta even if a large list of
// input paths would exceed the shared row or byte limit.
func retainUnit(row *UnitChange, budget *diffBudget, coverage *ComparisonCoverage) bool {
	if !slices.ContainsFunc(row.Inputs, func(i InputChange) bool { return len(i.Path) > reportdiff.MaxFieldValueBytes }) && budget.take(row, row.rows()) {
		return true
	}
	if len(row.Inputs) > 0 {
		row.OmittedInputs = len(row.Inputs)
		row.Inputs = []InputChange{}
		coverage.limit("input_limit_reached")
		if budget.take(row, row.rows()) {
			return true
		}
	}
	coverage.limit("delta_limit_reached")
	d := dependencydelta.Unavailable("delta_limit_reached")
	d.Coverage = "partial"
	d.StructuralChanges = []StructuralChange{{Code: "delta_limit_reached"}}
	row.DependencyDelta = d
	return budget.take(row, row.rows())
}

func priority(status string) int {
	switch status {
	case "unchanged", "equal":
		return 2
	case "unverified", "unmappable", "unavailable", "incompatible":
		return 1
	}
	return 0
}

// Compare caller assertions only within the same subject rules. A change
// of owner or adapter cannot make a member's old context apply to a new unit.
func compareContexts(a, b *savedSnapshot, budget diffBudget) ContextChanges {
	out := ContextChanges{ComparisonCoverage: selectionCoverage(a, b), Entries: []ContextChange{}}
	x, y := a.Contexts, b.Contexts
	paired, compatible := 0, 0
	for len(x) > 0 || len(y) > 0 {
		var l, r GenerationContext
		switch {
		case len(y) == 0 || len(x) > 0 && compareContext(x[0], y[0]) < 0:
			l, x = x[0], x[1:]
		case len(x) == 0 || compareContext(x[0], y[0]) > 0:
			r, y = y[0], y[1:]
		default:
			l, r, x, y = x[0], y[0], x[1:], y[1:]
		}
		c := l
		if c.ID == "" {
			c = r
		}
		subject := contextSubject{c.Kind, c.ID}
		row := ContextChange{Kind: c.Kind, ID: c.ID, Scope: c.Scope, BaseSHA256: l.SHA256, HeadSHA256: r.SHA256}
		if l.ID != "" && r.ID != "" {
			paired++
		}
		switch {
		case l.ID == "" || r.ID == "":
			row.Status, row.Reason = "unavailable", "missing_context"
		case out.Compatibility != "comparable":
			row.Status, row.Reason = out.Compatibility, out.Reasons[0]
		case c.Kind == "target" && a.Targets.Version != b.Targets.Version:
			row.Status, row.Reason = "incompatible", "incompatible_target_rules"
		case c.Kind != "target" && !sameContextUnit(a.Map.ResolutionUnits, b.Map.ResolutionUnits, a.owners[subject], b.owners[subject]):
			row.Status, row.Reason = "incompatible", "incompatible_context_unit"
		default:
			compatible++
			row.Status = "equal"
			if l.SHA256 != r.SHA256 {
				row.Status = "different"
			}
		}
		if row.Reason != "" {
			out.limit(row.Reason)
		}
		out.Entries = append(out.Entries, row)
	}
	if paired == 0 {
		out.unavailable("missing_context")
	} else if compatible == 0 && out.Compatibility == "comparable" {
		out.incompatible("incompatible_context_subjects")
	}
	out.Entries = retainEvidence(out.Entries, func(c ContextChange) string { return c.Status }, budget, &out.ComparisonCoverage, "context_limit_reached")
	return out
}

func sameContextUnit(a, b *mapdoc.ResolutionReport, l, r *mapdoc.ResolutionUnit) bool {
	return a.Version == b.Version && a.RuleSet == b.RuleSet && l.ID == r.ID && l.Ecosystem == r.Ecosystem && l.AdapterVersion == r.AdapterVersion && resolutionrules.Supported(a.Version, a.RuleSet, l.Ecosystem, l.AdapterVersion)
}

// Prefer observed changes under pressure, then gaps, then equal observations.
// Keep the original canonical order among retained entries.
func retainEvidence[T any](rows []T, status func(T) string, budget diffBudget, c *ComparisonCoverage, reason string) []T {
	keep := make([]bool, len(rows))
	for rank := 0; rank <= 2; rank++ {
		for i, row := range rows {
			if priority(status(row)) == rank {
				keep[i] = budget.take(row, 1)
			}
		}
	}
	n := 0
	for i, row := range rows {
		if keep[i] {
			rows[n] = row
			n++
		}
	}
	if n < len(rows) {
		c.Omitted += len(rows) - n
		c.limit(reason)
		clear(rows[n:])
	}
	return rows[:n]
}

// CompareSnapshots compares two exact saved snapshot documents offline.
// Neither the source nor any path in either input is accessed.
func CompareSnapshots(base, head []byte) (*SnapshotComparison, error) {
	a, err := loadSnapshot(base, "base")
	if err != nil {
		return nil, err
	}
	b, err := loadSnapshot(head, "head")
	if err != nil {
		return nil, err
	}
	result := &SnapshotComparison{SchemaVersion: SnapshotSchemaVersion, Kind: "snapshot-comparison", Base: a.identity, Head: b.identity}
	result.Contexts = compareContexts(a, b, diffBudget{512, 512 << 10})
	result.Unassigned = compareUnassigned(a, b, diffBudget{512, 512 << 10})
	rows := reportdiff.MaxChanges - len(result.Contexts.Entries) - len(result.Unassigned.Entries)
	result.ResolutionUnits = compareResolution(a, b, diffBudget{rows - min(1024, targetCount(a)+targetCount(b)), 3 << 20})
	used := 0
	for _, u := range result.ResolutionUnits.Units {
		used += u.rows()
	}
	result.Targets = compareTargets(a, b, diffBudget{rows - used, (4 << 20) - (64 << 10)})
	if data, e := json.Marshal(result); e != nil || len(data) > reportdiff.MaxOutputBytes {
		return nil, reportdiff.ErrLimit
	}
	return result, nil
}
