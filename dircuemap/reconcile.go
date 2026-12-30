package dircuemap

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/offlinebom"
	"github.com/war-and-code/dircue/v2/internal/reconcilerules"
	"github.com/war-and-code/dircue/v2/internal/reportdiff"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

var (
	// ErrReportTooLarge identifies a hard reconciliation input or output limit.
	ErrReportTooLarge = errors.New("reconciliation input or output exceeds limits")
	// ErrUnsupportedReportVersion identifies a report outside the supported schema versions.
	ErrUnsupportedReportVersion = offlinebom.ErrUnsupported
	// ErrInvalidReportFormat identifies malformed snapshots and attachments.
	ErrInvalidReportFormat = offlinebom.ErrInvalid
)

// Index follows the caller's original attachment order, even though decoding
// proceeds in digest order. Never echo paths, version strings or producer data.
func attachmentError(index int, digest string, err error) error {
	if errors.Is(err, offlinebom.ErrLimit) {
		err = ErrReportTooLarge
	}
	if errors.Is(err, ErrUnsupportedReportVersion) {
		err = fmt.Errorf("%w (supported: CycloneDX 1.5, 1.6, 1.7 and Syft 16.x)", err)
	}
	return fmt.Errorf("attachment[%d] sha256=%s: %w", index, digest, err)
}

// Validate checks configured limits without changing zero-valued defaults.
// Whether the output envelope fits also depends on the supplied evidence.
func (l ReconcileLimits) Validate() error {
	return l.defaults()
}

func (l *ReconcileLimits) defaults() error {
	for _, v := range []struct {
		name              string
		value             *int
		standard, maximum int
	}{
		{"components", &l.Components, 25000, 100000},
		{"edges", &l.Edges, 100000, 250000},
		{"visits", &l.Visits, 250000, 1000000},
		{"rows", &l.Rows, 8192, 65536},
		{"output bytes", &l.OutputBytes, 8 << 20, 8 << 20},
	} {
		if *v.value < 0 || *v.value > v.maximum {
			return fmt.Errorf("reconciliation %s must be between 0 and %d", v.name, v.maximum)
		}
		if *v.value == 0 {
			*v.value = v.standard
		}
	}
	return nil
}

type reportInput struct {
	attachment                     ReportAttachment
	digest                         string
	index, copies                  int
	claims                         []claim
	bom                            *offlinebom.Report
	assertedTree, assertedSnapshot string
}

func prepareReports(attachments []ReportAttachment, bindings []ReportBinding, s *savedSnapshot, x *subjectIndex, budget *offlinebom.Budget) ([]*reportInput, error) {
	if len(attachments) == 0 {
		return nil, fmt.Errorf("at least one attachment required: %w", ErrInvalidReportFormat)
	}
	if len(attachments) > MaxReportAttachments {
		return nil, ErrReportTooLarge
	}
	byHash := map[string]*reportInput{}
	total := 0
	for i, a := range attachments {
		if len(a.Data) > MaxAttachmentBytes {
			return nil, fmt.Errorf("attachment[%d] exceeds %d bytes: %w", i, MaxAttachmentBytes, ErrReportTooLarge)
		}
		total += len(a.Data)
		if total > MaxAttachmentsBytes {
			return nil, fmt.Errorf("attachment[%d] exceeds %d total bytes: %w", i, MaxAttachmentsBytes, ErrReportTooLarge)
		}
		h := evidenceDigest(a.Data)
		if byHash[h] == nil {
			byHash[h] = &reportInput{attachment: a, digest: h, index: i}
		}
		if byHash[h].attachment.Kind != a.Kind || (a.Kind != "cyclonedx-json" && a.Kind != "syft-json") {
			return nil, attachmentError(i, h, ErrInvalidReportFormat)
		}
		byHash[h].copies++
	}
	rows, err := canonicalBindings(bindings)
	if err != nil {
		return nil, err
	}
	seen := map[ReportBinding]bool{}
	// A root identifies one restore target. A shared report can name several
	// targets with separate roots, or leave the mapping unspecified.
	type localRef struct{ report, ref string }
	type rootSubject struct {
		subject
		framework, runtime string
	}
	roots := map[localRef]rootSubject{}
	for _, b := range rows {
		in := byHash[b.ReportSHA256]
		if in == nil {
			return nil, ErrInvalidReportBinding
		}
		c, err := x.resolve(s, b)
		if err != nil {
			return nil, attachmentError(in.index, in.digest, err)
		}
		k := bindingKey(b)
		k.UnitID = c.unit
		if seen[k] {
			return nil, attachmentError(in.index, in.digest, ErrInvalidReportBinding)
		}
		seen[k] = true
		if b.RootRefSHA256 != "" {
			ref := localRef{b.ReportSHA256, b.RootRefSHA256}
			owner := rootSubject{c.subject, b.Framework, b.Runtime}
			if prior, ok := roots[ref]; ok && prior != owner {
				return nil, attachmentError(in.index, in.digest, ErrInvalidReportBinding)
			}
			roots[ref] = owner
		}
		if b.SourceTree != "" {
			if in.assertedTree != "" && in.assertedTree != b.SourceTree {
				return nil, attachmentError(in.index, in.digest, ErrInvalidReportBinding)
			}
			in.assertedTree = b.SourceTree
		}
		if b.SnapshotSHA256 != "" {
			if in.assertedSnapshot != "" && in.assertedSnapshot != b.SnapshotSHA256 {
				return nil, attachmentError(in.index, in.digest, ErrInvalidReportBinding)
			}
			in.assertedSnapshot = b.SnapshotSHA256
		}
		in.claims = append(in.claims, c)
	}
	inputs := make([]*reportInput, 0, len(byHash))
	for _, digest := range slices.Sorted(maps.Keys(byHash)) {
		in := byHash[digest]
		in.bom, err = offlinebom.Decode(in.attachment.Kind, in.attachment.Data, budget)
		if err != nil {
			return nil, attachmentError(in.index, in.digest, err)
		}
		inputs = append(inputs, in)
	}
	return inputs, nil
}

// Cross-report collisions qualify the summary without rewriting a report's
// own observations or transferring references between documents.
func collisions(inputs []*reportInput) (int, map[string]bool) {
	hashes := map[string]map[string]string{}
	conflicts := map[string]bool{}
	duplicates := 0
	for _, in := range inputs {
		for _, c := range in.bom.Components {
			if c.PURL == "" {
				continue
			}
			known := hashes[c.PURL]
			if known == nil {
				known = map[string]string{}
				hashes[c.PURL] = known
			} else {
				duplicates++
			}
			for alg, h := range c.Hashes {
				if prev := known[alg]; prev != "" && prev != h {
					conflicts[c.PURL] = true
				}
				known[alg] = h
			}
		}
	}
	return duplicates, conflicts
}

type observationKey struct {
	subject
	scope, framework, runtime, context, rules, key, version, declaredScope string
}
type observation struct {
	status, version    string
	matched, disagrees bool
}

type reconciliationRun struct {
	result       *Reconciliation
	subjects     *subjectIndex
	units        []string
	declarations map[string][]reconcilerules.Direct
	incomplete   map[string]bool
	graph        offlinebom.Budget
	work         int
	output       diffBudget
	totals       map[string]UnitAttribution
	observations map[observationKey]observation
	conflicts    map[string]bool
}

func newFacts() AttributionFacts {
	return AttributionFacts{
		Shape: "unknown", InventoryCoverage: "complete", AttributionCoverage: "complete", GraphCoverage: "absent",
		UnattributedSample: []string{}, Units: []UnitAttribution{}, RootedUnits: []RootEvidence{},
	}
}

func (r *Reconciliation) limit(reason string) {
	r.Coverage = "partial"
	if !slices.Contains(r.Reasons, reason) {
		r.Reasons = append(r.Reasons, reason)
	}
}

func (r *ReconciledReport) limit(reason string) {
	r.Coverage = "partial"
	if !slices.Contains(r.Reasons, reason) {
		r.Reasons = append(r.Reasons, reason)
	}
}

// Reconcile compares explicit report bytes against a validated saved
// snapshot. It does not read the checkout, resolve dependencies, access the
// network or authenticate assertions made by a caller or a report.
func Reconcile(snapshot []byte, attachments []ReportAttachment, options ReconcileOptions) (*Reconciliation, error) {
	l := options.Limits
	if err := l.defaults(); err != nil {
		return nil, err
	}
	s, err := loadSnapshot(snapshot, "snapshot")
	if err != nil {
		if errors.Is(err, reportdiff.ErrLimit) {
			return nil, fmt.Errorf("%w: %w", ErrReportTooLarge, err)
		}
		return nil, fmt.Errorf("%w: %w", ErrInvalidReportFormat, err)
	}
	out := &Reconciliation{
		SchemaVersion: ReconciliationSchemaVersion, Kind: "reconciliation", Snapshot: s.identity, Limits: l, Coverage: "complete",
		Reasons: []string{}, Summary: ReconciliationSummary{AttributionFacts: newFacts()},
	}
	run := &reconciliationRun{
		result: out, subjects: indexSubjects(s), graph: offlinebom.Budget{Components: l.Components,
			Edges: l.Edges, Visits: l.Visits, Nodes: 2000000}, work: 1000000,
		declarations: map[string][]reconcilerules.Direct{}, incomplete: map[string]bool{},
		totals: map[string]UnitAttribution{}, observations: map[observationKey]observation{},
	}
	if run.subjects == nil {
		return nil, ErrReportTooLarge
	}
	inputs, err := prepareReports(attachments, options.Bindings, s, run.subjects, &run.graph)
	if err != nil {
		return nil, err
	}
	out.Summary.DuplicatePURLCount, run.conflicts = collisions(inputs)
	if len(run.conflicts) > 0 {
		out.limit("conflicting_package_hashes")
	}
	run.indexDeclarations(s)
	// Reserve the fixed envelopes and bounded diagnostics separately from
	// variable evidence rows. Never return an invalid or clipped JSON value.
	header, _ := json.Marshal(out)
	run.output = diffBudget{rows: l.Rows, bytes: l.OutputBytes - len(header) - 3072 - 3072*len(inputs)}
	// Keep comparisons and unit summaries ahead of verbose graph detail
	// across the entire set, including when the first report is very large.
	analyses := make([]*analysis, 0, len(inputs))
	for _, in := range inputs {
		a := run.attribute(in)
		run.compare(a)
		analyses = append(analyses, a)
	}
	for _, id := range run.units {
		row := run.totals[id]
		if run.output.take(row, 1) {
			out.Summary.Units = append(out.Summary.Units, row)
		} else {
			out.OmittedRows++
			out.limit("output_limit_reached")
		}
	}
	for _, a := range analyses {
		run.retainGraph(a)
		run.aggregate(a)
	}
	for _, state := range run.observations {
		if state.matched {
			out.Summary.UniqueMatches++
		}
		if state.disagrees {
			out.Summary.Disagreements++
		}
	}
	slices.Sort(out.Reasons)
	data, err := json.Marshal(out)
	if err != nil || len(data)+1 > l.OutputBytes {
		return nil, ErrReportTooLarge
	}
	return out, nil
}

func (run *reconciliationRun) indexDeclarations(s *savedSnapshot) {
	r := s.Map.ResolutionUnits
	if r == nil {
		run.result.limit("resolution_units_unavailable")
		return
	}
	if !r.InventoryComplete || r.OmittedManifests > 0 {
		run.result.limit("resolution_inventory_incomplete")
	}
	for _, p := range s.Profile.Declarations.Projects {
		if strings.EqualFold(path.Base(p.ID), "packages.config") {
			run.result.limit("legacy_packages_directness_unknown")
		}
	}
	// Apply the same observer availability checks as saved comparison.
	// There is only one source population in a reconciliation.
	coverage := declarationCoverage(s, s)
	for _, reason := range coverage.Reasons {
		run.result.limit(reason)
	}
	rules := reconcilerules.New(s.Profile.Declarations, s.ManifestFacts, r.Units)
	run.units = slices.Sorted(maps.Keys(run.subjects.units))
	for _, id := range run.units {
		u := run.subjects.units[id]
		run.totals[id] = UnitAttribution{UnitID: id}
		if !resolutionrules.Supported(r.Version, r.RuleSet, u.Ecosystem, u.AdapterVersion) {
			run.result.limit("incompatible_resolution_adapter")
			continue
		}
		rows, reasons := rules.ForUnit(u, &run.work)
		run.declarations[id] = rows
		run.incomplete[id] = coverage.Coverage != "complete" || coverage.Compatibility != "comparable" ||
			r.OmittedManifests > 0 || slices.ContainsFunc(reasons, func(r string) bool { return r != reconcilerules.UnseenDeclarations }) ||
			u.Fingerprint.RuleSet != mapdoc.ResolutionFingerprintRuleSet || u.Coverage.LocalMembership != "complete" ||
			(u.Fingerprint.Status != "complete" || u.Coverage.LocalInputs != "complete") && !onlyMavenContext(u)
		for _, reason := range reasons {
			run.result.limit(reason)
		}
	}
}

// An unavailable parent prevents fingerprint reuse, but does not erase a
// child's explicitly scoped dependency. The Maven rule separately qualifies
// dependencies that need inherited scope. Maven arguments and settings are
// waived too, because they qualify each property-based declaration instead.
// An extension can run code. No other input gap is waived.
func onlyMavenContext(u *mapdoc.ResolutionUnit) bool {
	if u.Ecosystem != "maven" || len(u.ReasonCodes) == 0 {
		return false
	}
	for _, in := range u.Inputs {
		if in.Status != "complete" {
			return false
		}
	}
	observed := map[string]bool{}
	for _, ref := range u.ExternalReferences {
		switch ref.Reason {
		case "conditional_or_unresolved_reference", "local_target_uninspected", "parent_coordinates_unconfirmed", "parent_outside_inventory":
			if ref.Kind != "parent" {
				return false
			}
			observed[ref.Reason] = true
		}
	}
	extension := slices.ContainsFunc(u.Conditions, func(c mapdoc.ResolutionCondition) bool { return c.Code == "maven_extensions" })
	for _, code := range u.ReasonCodes {
		if !observed[code] && (code != "maven_config_uninspected" || extension) {
			return false
		}
	}
	return true
}

func (run *reconciliationRun) aggregate(a *analysis) {
	out := run.result
	r := a.report
	f := &out.Summary.AttributionFacts
	if len(out.Reports) == 0 {
		f.Shape = r.Shape
		f.GraphCoverage = r.GraphCoverage
	} else {
		if r.Shape == "repo_wide" || f.Shape == "repo_wide" {
			f.Shape = "repo_wide"
		} else if f.Shape != r.Shape {
			f.Shape = "unknown"
		}
		if f.GraphCoverage != r.GraphCoverage {
			f.GraphCoverage = "partial"
		}
	}
	if r.InventoryCoverage != "complete" {
		f.InventoryCoverage = "partial"
	}
	if r.AttributionCoverage != "complete" {
		f.AttributionCoverage = "partial"
	}
	f.HasDependenciesGraph = f.HasDependenciesGraph || r.HasDependenciesGraph
	f.HasOccurrences = f.HasOccurrences || r.HasOccurrences
	f.ComponentCount += r.ComponentCount
	f.ComponentsMissingPURL += r.ComponentsMissingPURL
	for _, pkg := range a.input.bom.Components {
		if pkg.Conflict || run.conflicts[pkg.PURL] {
			f.ConflictingIdentities++
		}
	}
	f.Unattributed += r.Unattributed
	f.Ambiguous += r.Ambiguous
	f.OpaqueNodes += r.OpaqueNodes
	f.Edges += r.Edges
	f.UnresolvedRefs += r.UnresolvedRefs
	f.DuplicateRefs += r.DuplicateRefs
	f.Unreachable += r.Unreachable
	f.Shared += r.Shared
	f.OmittedComponents += r.OmittedComponents
	f.OmittedEdges += r.OmittedEdges
	f.OmittedTraversals += r.OmittedTraversals
	for _, p := range r.UnattributedSample {
		if len(f.UnattributedSample) < 8 && !slices.Contains(f.UnattributedSample, p) && run.output.take(p, 1) {
			f.UnattributedSample = append(f.UnattributedSample, p)
		}
	}
	for _, root := range r.RootedUnits {
		if run.output.take(root, 1) {
			f.RootedUnits = append(f.RootedUnits, root)
		} else {
			out.OmittedRows++
			out.limit("output_limit_reached")
		}
	}
	if r.OmittedRows > 0 {
		r.limit("output_limit_reached")
		out.OmittedRows += r.OmittedRows
		out.limit("output_limit_reached")
	}
	if r.Coverage != "complete" {
		out.limit("partial_report")
	}
	slices.Sort(r.Reasons)
	out.Reports = append(out.Reports, *r)
}
