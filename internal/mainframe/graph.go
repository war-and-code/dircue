package mainframe

import (
	"fmt"
	"strings"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func evidence(p string, line int) []mapdoc.Evidence {
	return []mapdoc.Evidence{{Basis: mapdoc.BasisCodeSyntax, Path: p, SourceKind: mapdoc.SourceCode, Span: &mapdoc.Span{StartLine: line, EndLine: line}, Rule: &mapdoc.Producer{ID: "dircue/mainframe-static", Version: "1"}}}
}
func partial() mapdoc.Coverage {
	return mapdoc.Coverage{Status: mapdoc.CoveragePartial, Reasons: []string{"static_declarations_only"}}
}
func graph(ds []declaration, incomplete bool) ([]mapdoc.Node, []mapdoc.Edge) {
	nodes := []mapdoc.Node{}
	edges := []mapdoc.Edge{}
	indexes := map[string][]int{}
	nodeIDs := map[string]int{}
	declNode := make([]int, len(ds))
	for i := range declNode {
		declNode[i] = -1
	}
	for i, d := range ds {
		if d.kind == "limit" {
			continue
		}
		kind := mapdoc.NodeComponent
		if d.kind == "copybook" {
			kind = mapdoc.NodeContent
		}
		discr := "mainframe:" + d.kind + ":" + d.name
		n := mapdoc.NewNode(kind, []string{d.path}, discr)
		n.Name = d.name
		n.Properties = map[string]string{"role": "mainframe_" + d.kind}
		n.Coverage = partial()
		n.Evidence = evidence(d.path, d.line)
		if j, ok := nodeIDs[n.ID]; ok {
			nodes[j].Coverage.Reasons = append(nodes[j].Coverage.Reasons, "duplicate_declaration")
			if d.kind == "program" || d.kind == "copybook" {
				key := d.kind + ":" + strings.ToUpper(d.name)
				indexes[key] = append(indexes[key], j)
			}
			continue
		}
		nodeIDs[n.ID] = len(nodes)
		declNode[i] = len(nodes)
		nodes = append(nodes, n)
		if d.kind == "program" || d.kind == "copybook" {
			key := d.kind + ":" + strings.ToUpper(d.name)
			indexes[key] = append(indexes[key], len(nodes)-1)
		}
		if d.kind == "job" {
			key := "job:" + d.path + ":" + d.name
			indexes[key] = append(indexes[key], len(nodes)-1)
		}
	}
	for i, d := range ds {
		source := declNode[i]
		if source < 0 {
			continue
		}
		for _, r := range d.refs {
			if r.kind == "dd" {
				name, value, _ := strings.Cut(r.name, ":")
				state := "declared"
				if r.dynamic {
					state = "unresolved"
					value = ""
				}
				ev := evidence(d.path, r.line)
				if r.endLine > r.line {
					ev[0].Span.EndLine = r.endLine
				}
				nodes[source].Facts = append(nodes[source].Facts, mapdoc.Fact{Kind: "jcl_dd", Name: name, Value: value, State: state, Properties: map[string]string{"direction": "unknown"}, Coverage: partial(), Evidence: ev})
				continue
			}

			if r.kind == "continuation" || r.kind == "parse_limit" {
				nodes[source].Facts = append(nodes[source].Facts, mapdoc.Fact{Kind: "unsupported_continuation", State: "unresolved", Coverage: partial(), Evidence: evidence(d.path, r.line)})
				continue
			}
			key := ""
			edgeType := mapdoc.EdgeDependsOnLocal
			switch r.kind {
			case "call", "pgm":
				key = "program:" + r.name
			case "copy":
				key = "copybook:" + r.name
			case "job":
				key = "job:" + d.path + ":" + r.name
				edgeType = mapdoc.EdgeContains
			}
			targets := indexes[key]
			if !r.dynamic && len(targets) == 1 && !incomplete {
				from, to := source, targets[0]
				if r.kind == "job" {
					from, to = to, from
				}
				edge := mapdoc.NewEdge(edgeType, nodes[from].ID, nodes[to].ID, fmt.Sprintf("mainframe:%s:%s:%d", r.kind, d.path, r.line))
				edge.Properties = map[string]string{"resolution": "unique_selected_inventory_name"}
				edge.Coverage = partial()
				edge.Evidence = evidence(d.path, r.line)
				edges = append(edges, edge)
			} else {
				value := r.name
				if r.dynamic {
					value = ""
				}
				reason := "ambiguous_or_unobserved_target"
				if incomplete {
					reason = "inventory_incomplete"
				}
				if r.dynamic {
					reason = "dynamic_or_external_target"
				}
				nodes[source].Facts = append(nodes[source].Facts, mapdoc.Fact{Kind: "mainframe_" + r.kind, Value: value, State: "unresolved", Coverage: mapdoc.Coverage{Status: mapdoc.CoveragePartial, Reasons: []string{reason}}, Evidence: evidence(d.path, r.line)})
			}
		}
	}
	return nodes, edges
}
