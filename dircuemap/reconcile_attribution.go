package dircuemap

import (
	"slices"

	"github.com/war-and-code/dircue/v2/internal/offlinebom"
)

type packageKey struct{ ecosystem, key string }
type componentLinks struct {
	owners          []Attribution
	ambiguous, root bool
	depth           int
}
type rootScope struct {
	subject
	binding string
}
type rootState struct {
	index               int
	complete, ambiguous bool
}

type analysis struct {
	input           *reportInput
	absenceBlocked  bool
	inventoryGap    bool // The report lost components, so no comparison is safe.
	graphGap        bool // The graph is ambiguous or has no usable root.
	report          *ReconciledReport
	links           []componentLinks
	components      []ComponentEvidence
	packages        map[packageKey][]int
	claimed         map[string]bool
	roots, complete int
	rootStates      map[rootScope]rootState
	memberClaims    map[string]int
	subjects        map[subject]bool
}

func (run *reconciliationRun) keep(r *ReconciledReport, v any) bool {
	if run.output.take(v, 1) {
		return true
	}
	r.OmittedRows++
	return false
}

func (run *reconciliationRun) step(r *ReconciledReport) bool {
	return run.charge(r, 1)
}

func (run *reconciliationRun) charge(r *ReconciledReport, cost int) bool {
	if cost > run.work {
		run.work = 0
		r.limit("join_work_limit")
		r.AttributionCoverage = "partial"
		return false
	}
	run.work -= cost
	return true
}

func (a *analysis) observe(s subject) {
	if !s.empty() {
		a.subjects[s] = true
	}
	if s.unit != "" {
		a.claimed[s.unit] = true
	}
}

func (a *analysis) link(index int, s subject, basis, id string, root *int, depth int) {
	a.observe(s)
	l := &a.links[index]
	l.owners = append(l.owners, Attribution{Component: index, UnitID: s.unit, MemberID: s.member, TargetID: s.target, Basis: basis, BindingID: id, Root: root, Depth: depth})
	if depth > 0 && (l.depth == 0 || depth < l.depth) {
		l.depth = depth
	}
}

func (run *reconciliationRun) attribute(in *reportInput) *analysis {
	b := in.bom
	r := &ReconciledReport{
		AttributionFacts: newFacts(), SHA256: in.digest, Kind: in.attachment.Kind, Copies: in.copies,
		SourceStatus: "unverified", SpecVersion: b.SpecVersion, Generator: b.Generator,
		GeneratorVersion: b.GeneratorVersion, CompositionAggregates: b.CompositionAggregates, Coverage: "complete", Reasons: []string{},
		Bindings: []BindingEvidence{}, Components: []ComponentEvidence{}, Attributions: []Attribution{},
		Comparisons: []PackageComparison{},
	}
	a := &analysis{
		input: in, report: r, links: make([]componentLinks, len(b.Components)), packages: map[packageKey][]int{},
		claimed: map[string]bool{}, rootStates: map[rootScope]rootState{}, memberClaims: map[string]int{},
		subjects: map[subject]bool{},
	}
	r.ComponentCount = len(b.Components)
	r.Edges, r.UnresolvedRefs, r.DuplicateRefs = b.Edges, b.UnresolvedRefs, b.DuplicateRefs
	r.OpaqueNodes, r.OmittedEdges, r.OmittedComponents = b.OpaqueNodes, b.OmittedEdges, b.OmittedComponents
	r.HasDependenciesGraph, r.HasOccurrences = b.HasGraph, b.HasOccurrences
	if b.HasGraph {
		r.GraphCoverage = "complete"
	}
	if slices.Contains(run.result.Reasons, "inherited_declarations_unreconciled") {
		r.limit("inherited_declarations_unreconciled")
	}
	a.absenceBlocked = b.UntestedRevision
	for _, reason := range b.Reasons {
		r.limit(reason)
		switch reason {
		case "unsupported_component_type":
			a.absenceBlocked = true
		case "composition_incomplete":
			// Listed components remain valid evidence of presence.
			a.absenceBlocked = true
			r.InventoryCoverage = "partial"
		case "inventory_missing", "report_schema_unavailable":
			a.inventoryGap = true
			r.InventoryCoverage = "partial"
		}
	}
	if b.OmittedComponents > 0 {
		a.inventoryGap = true
		r.InventoryCoverage = "partial"
		r.AttributionCoverage = "partial"
	}
	if b.HasGraph && (b.OmittedComponents+b.OmittedEdges+b.UnresolvedRefs+b.DuplicateRefs > 0) {
		a.graphGap = true
		r.GraphCoverage = "partial"
	}
	refs := map[string][]int{}
	purls := map[string]bool{}
	metadata := -1
	for i, c := range b.Components {
		if c.Root {
			metadata = i
		}
		if c.Key != "" {
			k := packageKey{c.Ecosystem, c.Key}
			a.packages[k] = append(a.packages[k], i)
		}
		if c.RefSHA256 != "" {
			refs[c.RefSHA256] = append(refs[c.RefSHA256], i)
		}
		if c.PURL == "" {
			r.ComponentsMissingPURL++
			if !c.Root && !nonPackage(c.Kind) {
				a.absenceBlocked = true
			}
		} else if purls[c.PURL] {
			r.DuplicatePURLCount++
		} else {
			purls[c.PURL] = true
		}
		if c.Conflict {
			r.ConflictingIdentities++
		}
		if b.HasGraph && c.Adjacency == "ambiguous" {
			a.graphGap = true
			r.GraphCoverage = "partial"
		} else if b.HasGraph && c.Adjacency == "missing" && !nonPackage(c.Kind) {
			// Its dependencies are unknown, but a listed component can't hide
			// another one that the inventory leaves out.
			r.GraphCoverage = "partial"
		}
		l := &a.links[i]
		l.ambiguous = c.InvalidLocation
		seen := map[subject]bool{}
	locations:
		for _, p := range c.Locations {
			choices := run.subjects.paths[p]
			if len(choices) > 1 {
				l.ambiguous = true
			}
			for _, s := range choices {
				if !run.step(r) {
					l.ambiguous = true
					break locations
				}
				if !seen[s] {
					seen[s] = true
					a.link(i, s, "occurrence", "", nil, 0)
				}
			}
		}
	}
	run.resolveRoots(a, refs, metadata)
	run.describe(a)
	return a
}

func (run *reconciliationRun) resolveRoots(a *analysis, refs map[string][]int, metadata int) {
	in, r := a.input, a.report
	b := in.bom
	// Resolve explicit roots first. Only a single subject can inherit a
	// document root or unlocated flat inventory without a local reference.
	var sole *claim
	claims := 0
	for i := range in.claims {
		c := &in.claims[i]
		if !c.empty() {
			claims++
			a.memberClaims[c.member]++
			sole = c
			a.observe(c.subject)
		}
		if i == 0 || c.SourceStatus == "mismatch" {
			r.SourceStatus = c.SourceStatus
		} else if r.SourceStatus != "mismatch" && r.SourceStatus != c.SourceStatus {
			r.SourceStatus = "unverified"
		}
	}
	if claims != 1 {
		sole = nil
	}
	for i := range in.claims {
		c := &in.claims[i]
		root := -1
		if h := c.Assertion.RootRefSHA256; h != "" {
			switch len(refs[h]) {
			case 0:
				c.RootStatus = "missing"
			case 1:
				root = refs[h][0]
			default:
				c.RootStatus = "ambiguous"
			}
		} else if c == sole {
			root = metadata
		}
		if root >= 0 {
			l := &a.links[root]
			c.RootStatus = "matched"
			if b.Components[root].Conflict || l.ambiguous {
				c.RootStatus = "ambiguous"
			}
			for _, o := range l.owners {
				if !run.step(r) {
					c.RootStatus = "ambiguous"
					break
				}
				if o.Basis == "occurrence" && !c.acceptsOccurrence(o) {
					c.RootStatus = "conflict"
					l.ambiguous = true
				}
			}
			a.link(root, c.subject, "caller", c.ID, nil, 0)
			if c.RootStatus == "matched" {
				run.traverse(a, root, c.subject, "caller", c.ID)
			}
		}
		if c.RootStatus != "unspecified" && c.RootStatus != "matched" {
			r.limit("root_binding_unresolved")
			r.AttributionCoverage = "partial"
		}
		if run.keep(r, c.BindingEvidence) {
			r.Bindings = append(r.Bindings, c.BindingEvidence)
		}
	}
	for i, c := range b.Components {
		l := &a.links[i]
		if !l.root && !l.ambiguous && !c.Conflict && (c.Root || c.Kind == "application") {
			var observed subject
			count := 0
			for _, o := range l.owners {
				if o.Basis == "occurrence" {
					observed = subject{o.UnitID, o.MemberID, o.TargetID}
					count++
				}
			}
			if count == 1 {
				run.traverse(a, i, observed, "occurrence", "")
			}
		}
		if sole != nil && !a.requiresEdge(c.Ecosystem) && !l.ambiguous && !l.root && (sole.RootStatus == "matched" || sole.RootStatus == "unspecified") &&
			(len(c.Locations) == 0 || len(l.owners) == 1 && sole.acceptsOccurrence(l.owners[0])) {
			a.link(i, sole.subject, "caller", sole.ID, nil, 0)
		}
	}
}

// A graph with no identifiable package ecosystem cannot establish that a
// candidate belongs to a separate flat inventory.
func (a *analysis) requiresEdge(ecosystem string) bool {
	b := a.input.bom
	return b.HasGraph && (len(b.GraphEcosystems) == 0 || b.GraphEcosystems[ecosystem])
}

func nonPackage(kind string) bool {
	switch kind {
	case "file", "device", "device-driver", "data", "machine-learning-model", "cryptographic-asset",
		"container", "firmware", "operating-system", "platform":
		return true
	}
	return false
}

func compatible(o Attribution, s subject) bool {
	if o.UnitID != "" && s.unit != "" && o.UnitID != s.unit || o.MemberID != "" && s.member != "" && o.MemberID != s.member || o.TargetID != "" && s.target != "" && o.TargetID != s.target {
		return false
	}
	return o.UnitID != "" && o.UnitID == s.unit || o.TargetID != "" && o.TargetID == s.target
}

func (run *reconciliationRun) traverse(a *analysis, i int, s subject, basis, id string) {
	b, r := a.input.bom, a.report
	a.links[i].root = true
	var reached []offlinebom.Reachable
	complete := false
	before := run.graph.OmittedTraversals
	if b.HasGraph {
		reached, complete = b.Reach(i, &run.graph)
	}
	key := rootScope{s, id}
	_, multiple := a.rootStates[key]
	a.rootStates[key] = rootState{index: i, complete: complete, ambiguous: multiple}
	if multiple {
		r.AttributionCoverage = "partial"
		r.limit("ambiguous_subject_roots")
	}
	a.roots++
	if complete {
		a.complete++
	}
	root := RootEvidence{ReportSHA256: r.SHA256, UnitID: s.unit, MemberID: s.member, TargetID: s.target, BindingID: id, Component: i, Basis: basis, Adjacency: b.Components[i].Adjacency, Complete: complete}
	if run.keep(r, root) {
		r.RootedUnits = append(r.RootedUnits, root)
	}
	if c := b.Components[i]; b.HasGraph && (c.Conflict || c.Adjacency == "missing" || c.Adjacency == "ambiguous") {
		a.graphGap = true
	}
	if !complete && b.HasGraph {
		r.GraphCoverage = "partial"
		if run.graph.OmittedTraversals > before {
			r.OmittedTraversals++
			r.limit("visit_limit_reached")
			r.AttributionCoverage = "partial"
		}
	}
	for _, node := range reached {
		a.link(node.Index, s, "graph", id, &i, node.Depth)
	}
}

// A unit's shared lockfile, a manifest and that manifest's target can
// describe the same subject. Only independent subjects establish breadth.
func subjectCount(subjects map[subject]bool) int {
	inherited := map[subject]bool{}
	for s := range subjects {
		if s.target != "" && s.unit != "" {
			inherited[subject{unit: s.unit, member: s.member}] = true
		}
		if s.member != "" {
			inherited[subject{unit: s.unit}] = true
		}
	}
	n := 0
	for s := range subjects {
		if !inherited[s] {
			n++
		}
	}
	return n
}

// Keep both forms of evidence. A location in one member and a graph
// rooted only in other members do not independently corroborate each other.
func conflictingMembers(owners []Attribution) bool {
	if len(owners) < 2 {
		return false
	}
	var locations map[string]bool
	for _, o := range owners {
		if o.Basis == "occurrence" && o.MemberID != "" {
			if locations == nil {
				locations = map[string]bool{}
			}
			locations[o.MemberID] = true
		}
	}
	if len(locations) == 0 {
		return false
	}
	hasMemberGraph := false
	for _, o := range owners {
		if o.Basis == "graph" && o.MemberID != "" {
			if locations[o.MemberID] {
				return false
			}
			hasMemberGraph = true
		}
	}
	return hasMemberGraph
}

func (run *reconciliationRun) describe(a *analysis) {
	r := a.report
	switch subjectCount(a.subjects) {
	case 0:
		r.Shape = "unknown"
	case 1:
		r.Shape = "per_target"
	default:
		r.Shape = "repo_wide"
	}
	allRootsComplete := a.roots > 0 && a.complete == a.roots
	counts := map[string]int{}
	if r.HasDependenciesGraph && a.roots == 0 {
		a.graphGap = true
		r.GraphCoverage = "partial"
		r.limit("graph_root_unknown")
	}
	if r.GraphCoverage == "partial" {
		r.limit("graph_incomplete")
	}
	for i, c := range a.input.bom.Components {
		l := &a.links[i]
		if conflictingMembers(l.owners) {
			l.ambiguous = true
			r.limit("occurrence_graph_disagreement")
		}
		e := ComponentEvidence{
			Index: i, Scope: c.Scope, RefSHA256: c.RefSHA256, PURL: c.PURL, Version: c.Version, Conflict: c.Conflict,
			HashConflict: run.conflicts[c.PURL], Adjacency: c.Adjacency, Reachability: "unknown",
			Attribution: "attributed",
		}
		switch {
		case l.root:
			e.Reachability = "root"
		case l.depth == 1:
			e.Reachability = "direct"
		case l.depth > 1:
			e.Reachability = "transitive"
		case allRootsComplete && a.requiresEdge(c.Ecosystem):
			e.Reachability = "unreachable"
			r.Unreachable++
		}
		units := map[string]bool{}
		owners := map[subject]bool{}
		for _, o := range l.owners {
			if o.UnitID != "" && !units[o.UnitID] {
				units[o.UnitID] = true
				counts[o.UnitID]++
			}
			owners[subject{o.UnitID, o.MemberID, o.TargetID}] = true
		}
		switch {
		case l.ambiguous:
			e.Attribution = "ambiguous"
			r.Ambiguous++
		case len(owners) == 0:
			e.Attribution = "unattributed"
			r.Unattributed++
			if len(r.UnattributedSample) < 8 && c.PURL != "" && !slices.Contains(r.UnattributedSample, c.PURL) && run.output.take(c.PURL, 1) {
				r.UnattributedSample = append(r.UnattributedSample, c.PURL)
			}
		case len(owners) > 1 && subjectCount(owners) > 1:
			e.Attribution = "shared"
			r.Shared++
		}
		a.components = append(a.components, e)
	}
	if r.Unreachable > 0 {
		r.limit("unreachable_components")
	}
	if r.Unattributed > 0 || r.Ambiguous > 0 {
		r.AttributionCoverage = "partial"
		r.limit("attribution_incomplete")
	}
	for _, id := range run.units {
		row := UnitAttribution{UnitID: id, Components: counts[id]}
		if a.claimed[id] {
			row.Reports = 1
		}
		total := run.totals[id]
		total.Components += row.Components
		total.Reports += row.Reports
		run.totals[id] = total
		if run.keep(r, row) {
			r.Units = append(r.Units, row)
		}
	}
}

func (run *reconciliationRun) retainGraph(a *analysis) {
	r := a.report
	for i, e := range a.components {
		if run.keep(r, e) {
			r.Components = append(r.Components, e)
		}
		for _, o := range a.links[i].owners {
			if run.keep(r, o) {
				r.Attributions = append(r.Attributions, o)
			}
		}
	}
}
