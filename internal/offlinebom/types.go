// Package offlinebom decodes bounded, caller-supplied package inventories.
// It does not open report locations, authenticate producers, or execute tools.
package offlinebom

import "errors"

var (
	ErrInvalid     = errors.New("invalid offline report")
	ErrUnsupported = errors.New("unsupported offline report version")
	ErrLimit       = errors.New("offline report input limit reached")
)

// Budget counters are shared across all reports and traversals in one call.
// Components, Edges and Visits are soft limits; Nodes is a hard JSON limit.
type Budget struct {
	Components, Edges, Visits, Nodes int
	// OmittedTraversals counts actual early exits caused by an exhausted visit allowance.
	OmittedTraversals int
}

type Component struct {
	RefSHA256                     string
	Root                          bool
	Kind, Scope                   string
	PURL, Ecosystem, Key, Version string
	Hashes                        map[string]string
	Locations                     []string
	InvalidLocation, Conflict     bool
	// Adjacency distinguishes a recorded leaf from absent graph evidence.
	Adjacency string
	// Some outgoing edges could not be retained or their targets were ambiguous.
	IncompleteEdges bool
}

type Report struct {
	// GraphEcosystems records endpoints even when an edge cannot be retained.
	GraphEcosystems       map[string]bool
	CompositionAggregates []string

	SpecVersion, Generator, GeneratorVersion                                           string
	Components                                                                         []Component
	HasGraph, HasOccurrences                                                           bool
	UntestedRevision                                                                   bool
	Edges, UnresolvedRefs, DuplicateRefs, OpaqueNodes, OmittedComponents, OmittedEdges int
	Reasons                                                                            []string
	adj                                                                                [][]int
	graphIncomplete                                                                    bool
}

type Reachable struct{ Index, Depth int }

// Reach returns descendants in deterministic breadth-first order, visiting each
// parent's children by component index. Depth is the shortest observed distance. A false
// result qualifies even the absence of a component: omitted or opaque graph
// evidence cannot establish that a component is unreachable.
func (r *Report) Reach(root int, budget *Budget) ([]Reachable, bool) {
	if root < 0 || root >= len(r.Components) || budget == nil {
		return nil, false
	}
	seen := map[int]bool{}
	seen[root] = true
	queue := []Reachable{{Index: root}}
	complete := !r.graphIncomplete && r.OmittedComponents == 0
	for pos := 0; pos < len(queue); pos++ {
		if budget.Visits <= 0 {
			budget.OmittedTraversals++
			return queue[1:], false
		}
		budget.Visits--
		cur := queue[pos]
		c := r.Components[cur.Index]
		if c.Conflict || c.Adjacency == "missing" || c.Adjacency == "ambiguous" {
			complete = false
			continue
		}
		for _, next := range r.adj[cur.Index] {
			if budget.Visits <= 0 {
				budget.OmittedTraversals++
				return queue[1:], false
			}
			budget.Visits--
			if seen[next] {
				continue
			}
			seen[next] = true
			v := Reachable{Index: next, Depth: cur.Depth + 1}
			queue = append(queue, v)
		}
	}
	return queue[1:], complete
}
