package offlinebom

import "sort"

func (r *Report) buildGraph(refs []string, deps []dependency, budget *Budget) {
	r.adj = make([][]int, len(r.Components))
	indexes := map[string][]int{}
	for i, ref := range refs {
		if ref != "" {
			indexes[ref] = append(indexes[ref], i)
		}
	}
	for _, candidates := range indexes {
		if len(candidates) < 2 {
			continue
		}
		r.DuplicateRefs += len(candidates) - 1
		r.graphIncomplete = true
		r.reason("duplicate_component_reference")
		for _, i := range candidates {
			r.Components[i].Conflict = true
			r.Components[i].Adjacency = "ambiguous"
		}
	}
	seenEntries := map[string]int{}
	for _, entry := range deps {
		seenEntries[entry.Ref]++
		// A child can participate without having an entry of its own. Mark
		// known endpoints once even for ambiguous or budget-truncated edges.
		for _, ref := range entry.DependsOn {
			if _, seen := seenEntries[ref]; !seen && len(indexes[ref]) != 0 {
				seenEntries[ref] = 0
			}
		}
	}
	r.GraphEcosystems = map[string]bool{}
	for ref, count := range seenEntries {
		for _, i := range indexes[ref] {
			if eco := r.Components[i].Ecosystem; eco != "" {
				r.GraphEcosystems[eco] = true
			}
		}
		if count > 1 {
			r.graphIncomplete = true
			r.reason("graph_entry_ambiguous")
			for _, i := range indexes[ref] {
				r.Components[i].Adjacency = "ambiguous"
			}
		}
	}
	for _, entry := range deps {
		parents := indexes[entry.Ref]
		if len(parents) != 1 {
			r.UnresolvedRefs++
			r.graphIncomplete = true
			r.reason("unresolved_graph_reference")
		}
		parent := -1
		if len(parents) == 1 && seenEntries[entry.Ref] == 1 && !r.Components[parents[0]].Conflict {
			parent = parents[0]
			// In CycloneDX a ref without dependsOn is also a recorded leaf.
			r.Components[parent].Adjacency = "empty"
			if len(entry.DependsOn) > 0 {
				r.Components[parent].Adjacency = "present"
			}
		}
		for _, ref := range entry.DependsOn {
			if budget.Edges <= 0 {
				if parent >= 0 {
					r.Components[parent].IncompleteEdges = true
				}
				r.OmittedEdges++
				r.graphIncomplete = true
				r.reason("edge_limit_reached")
				continue
			}
			budget.Edges--
			children := indexes[ref]
			if len(children) != 1 || r.Components[children[0]].Conflict {
				if parent >= 0 {
					r.Components[parent].IncompleteEdges = true
				}
				r.UnresolvedRefs++
				r.graphIncomplete = true
				r.reason("unresolved_graph_reference")
				continue
			}
			if parent < 0 {
				continue
			}
			r.adj[parent] = append(r.adj[parent], children[0])
		}
	}
	for i := range r.adj {
		sort.Ints(r.adj[i])
		out := r.adj[i][:0]
		for _, child := range r.adj[i] {
			if len(out) == 0 || out[len(out)-1] != child {
				out = append(out, child)
			}
		}
		r.adj[i] = out
		r.Edges += len(out)
	}
}

func (r *Report) checkIdentities() {
	// A PURL collision is not itself a conflict. Incompatible known hashes of
	// the same normalized identity qualify every involved record.
	groups := map[string][]int{}
	for i, c := range r.Components {
		if c.PURL != "" {
			groups[c.PURL] = append(groups[c.PURL], i)
		}
	}
	for _, indexes := range groups {
		known := map[string]string{}
		conflict := false
		for _, i := range indexes {
			for alg, value := range r.Components[i].Hashes {
				if previous, ok := known[alg]; ok && previous != value {
					conflict = true
				}
				known[alg] = value
			}
		}
		if conflict {
			for _, i := range indexes {
				r.Components[i].Conflict = true
			}
			r.reason("conflicting_component_identity")
		}
	}
}
