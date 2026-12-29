package cli

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// Group by selected top-level build root. Count only observed target nodes,
// independently of the number of source paths or declarations per target.
func writeNativeSummary(out *strings.Builder, nodes []mapdoc.Node) {
	type subsystem struct {
		prefix        string
		targets, dirs int
	}
	groups := map[string]*subsystem{}
	for _, n := range nodes {
		if n.Kind != mapdoc.NodeComponent || n.Properties["ecosystem"] != "native-build" {
			continue
		}
		key, _, _ := strings.Cut(n.Properties["root"], "/")
		g := groups[key]
		if g == nil {
			g = &subsystem{prefix: key}
			groups[key] = g
		}
		if n.Properties["project_kind"] == "build-directory" {
			g.dirs++
		} else {
			g.targets++
		}
	}
	if len(groups) == 0 {
		return
	}
	ranked := make([]subsystem, 0, len(groups))
	for _, g := range groups {
		ranked = append(ranked, *g)
	}
	slices.SortFunc(ranked, func(a, b subsystem) int {
		return cmp.Or(cmp.Compare(b.targets, a.targets), cmp.Compare(b.dirs, a.dirs), strings.Compare(a.prefix, b.prefix))
	})
	fmt.Fprintln(out, "Native build declarations by prefix (up to five)")
	for _, g := range ranked[:min(5, len(ranked))] {
		fmt.Fprintf(out, "  %q  %d targets, %d build directories\n", g.prefix, g.targets, g.dirs)
	}
}
