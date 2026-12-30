package mapbuild

import (
	"iter"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/pathrole"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// nativeBuildFacts converts already selected, bounded literal observations.
// A target is evidence of a declaration, never proof of an evaluated build.
func nativeBuildFacts(report *declarations.Report, hasNativeLanguage bool) ([]mapdoc.Node, []mapdoc.Edge, bool) {
	if report == nil {
		return nil, nil, false
	}
	nodes := []mapdoc.Node{}
	edges := []mapdoc.Edge{}
	edgeIDs := map[string]bool{}
	addEdge := func(e mapdoc.Edge) {
		if !edgeIDs[e.ID] {
			edgeIDs[e.ID] = true
			edges = append(edges, e)
		}
	}
	byDir := map[string][]string{}
	dirs := map[string]int{}
	dirRoots := map[string]int{}
	targetIndex := map[string]int{}
	duplicate := map[string]bool{}
	bazelTargets := map[string]int{}
	unresolved := false
	var ignoredMake map[string]bool
	if !hasNativeLanguage {
		ignoredMake = taskMakefiles(report.Projects)
	}
	for _, diag := range report.Diagnostics {
		if diag.Code == "native-build-unresolved" && !ignoredMake[diag.Path] {
			unresolved = true
		}
	}
	ev := func(p string) mapdoc.Evidence {
		return mapdoc.Evidence{Basis: mapdoc.BasisDeclaredConfig, Path: p, SourceKind: mapdoc.SourceConfiguration, Rule: &mapdoc.Producer{ID: "dircue/native-build-static", Version: "1.0.0"}}
	}
	cov := mapdoc.Coverage{Status: mapdoc.CoveragePartial, Reasons: []string{"build_logic_not_evaluated"}}
	projects := slices.Clone(report.Projects)
	slices.SortFunc(projects, func(a, b declarations.Project) int { return strings.Compare(a.ID, b.ID) })
	ensureDir := func(p declarations.Project) int {
		if i, ok := dirs[p.ID]; ok {
			return i
		}
		if i, ok := dirRoots[p.Root]; ok {
			dirs[p.ID] = i
			nodes[i].Evidence = append(nodes[i].Evidence, ev(p.ID))
			return i
		}
		n := mapdoc.NewNode(mapdoc.NodeComponent, []string{p.ID}, "native-build-directory")
		n.Name = path.Base(p.Root)
		if p.Root == "." {
			n.Name = "(root)"
		}
		n.Coverage = cov
		n.Evidence = []mapdoc.Evidence{ev(p.ID)}
		n.Properties = map[string]string{"root": p.Root, "ecosystem": "native-build", "project_kind": "build-directory", "role": pathrole.Of(p.ID), "role_basis": "path-convention"}
		i := len(nodes)
		nodes = append(nodes, n)
		dirs[p.ID] = i
		dirRoots[p.Root] = i
		byDir[p.Root] = append(byDir[p.Root], n.ID)
		return i
	}
	for _, p := range projects {
		if ignoredMake[p.ID] {
			continue
		}
		hasNative := false
		hasTarget := false
		for _, q := range p.Requirements {
			if !strings.HasPrefix(q.Kind, "buildsys-") {
				continue
			}
			hasNative = true
			if len(nodes) >= 8192 {
				unresolved = true
				break
			}
			ensureDir(p)
			kind := strings.TrimPrefix(q.Kind, "buildsys-")
			if kind == "build-link" {
				continue
			}
			if len(nodes) >= 8192 {
				unresolved = true
				break
			}
			if kind == "kbuild-subdir" || kind == "build-subdir" || kind == "kconfig-symbol" || kind == "unresolved" || kind == "project" || kind == "external-dependency" {
				i := ensureDir(p)
				nodes[i].Facts = append(nodes[i].Facts, mapdoc.Fact{Kind: "declared_build_" + strings.ReplaceAll(kind, "-", "_"), Name: q.Value, State: q.State, Condition: q.Condition, Coverage: cov, Evidence: []mapdoc.Evidence{ev(p.ID)}})
				continue
			}
			hasTarget = true
			k := p.ID + "\x00" + q.Value
			if i, ok := targetIndex[k]; ok {
				duplicate[k] = true
				if !slices.Contains(nodes[i].Coverage.Reasons, "duplicate_target") {
					nodes[i].Coverage.Reasons = append(nodes[i].Coverage.Reasons, "duplicate_target")
				}
				unresolved = true
				continue
			}
			n := mapdoc.NewNode(mapdoc.NodeComponent, []string{p.ID}, "native-build-target:"+kind+":"+q.Value)
			n.Name = q.Value
			n.Coverage = cov
			n.Evidence = []mapdoc.Evidence{ev(p.ID)}
			n.Properties = map[string]string{"root": p.Root, "ecosystem": "native-build", "project_kind": kind, "role": pathrole.Of(p.ID), "role_basis": "path-convention"}
			if q.Condition != "" {
				n.Properties["condition"] = q.Condition
			}
			targetIndex[k] = len(nodes)
			if strings.HasPrefix(kind, "bazel-") {
				label := "//" + p.Root + ":" + q.Value
				if p.Root == "." {
					label = "//:" + q.Value
				}
				if _, exists := bazelTargets[label]; exists {
					duplicate[label] = true
					unresolved = true
				}
				bazelTargets[label] = len(nodes)
			}
			nodes = append(nodes, n)
			dir := dirs[p.ID]
			e := mapdoc.NewEdge(mapdoc.EdgeContains, nodes[dir].ID, n.ID, p.ID+"\x00"+kind+"\x00"+q.Value)
			e.Coverage = cov
			e.Evidence = []mapdoc.Evidence{ev(p.ID)}
			e.Properties = map[string]string{"state": q.State, "condition": q.Condition, "declaration_kind": "native-target"}
			addEdge(e)
		}
		if (hasNative || p.Kind == "native-build") && !hasTarget {
			unresolved = true
		}
	}
	// Descent joins only selected directory evidence; missing or ambiguous targets remain unresolved.
	for _, p := range projects {
		for _, q := range p.Requirements {
			if q.Kind != "buildsys-kbuild-subdir" && q.Kind != "buildsys-build-subdir" {
				continue
			}
			from, ok := dirs[p.ID]
			if !ok {
				continue
			}
			target := path.Clean(path.Join(p.Root, q.Value))
			ids := byDir[target]
			if target == ".." || strings.HasPrefix(target, "../") || len(ids) != 1 || ids[0] == nodes[from].ID {
				unresolved = true
				continue
			}
			e := mapdoc.NewEdge(mapdoc.EdgeContains, nodes[from].ID, ids[0], p.ID+"\x00"+q.Kind+"\x00"+q.Value+"\x00"+q.State+"\x00"+q.Condition)
			e.Coverage = cov
			e.Evidence = []mapdoc.Evidence{ev(p.ID)}
			e.Properties = map[string]string{"state": q.State, "condition": q.Condition, "declaration_kind": q.Kind}
			addEdge(e)
		}
		for _, ref := range p.References {
			if ref.Kind != "buildsys-build-link" {
				continue
			}
			from, ok := targetIndex[p.ID+"\x00"+ref.Value]
			to, found := targetIndex[p.ID+"\x00"+ref.Target]
			if strings.HasPrefix(ref.Target, "//") {
				to, found = bazelTargets[ref.Target]
				if found {
					found = !duplicate[ref.Target] && !duplicate[nodes[to].Paths[0]+"\x00"+nodes[to].Name]
				}
			}
			if !ok || !found || duplicate[p.ID+"\x00"+ref.Value] || duplicate[p.ID+"\x00"+ref.Target] {
				unresolved = true
				continue
			}
			e := mapdoc.NewEdge(mapdoc.EdgeDependsOnLocal, nodes[from].ID, nodes[to].ID, p.ID+"\x00"+ref.Value+"\x00"+ref.Target+"\x00"+ref.State+"\x00"+ref.Condition)
			e.Coverage = cov
			e.Evidence = []mapdoc.Evidence{ev(p.ID)}
			e.Properties = map[string]string{"state": ref.State, "condition": ref.Condition, "declaration_kind": "literal-target-link"}
			addEdge(e)
		}
	}
	return nodes, edges, unresolved
}

// In the absence of native sources, a Makefile with only common automation
// targets in a package project is weak evidence of a native component.
func taskMakefiles(projects []declarations.Project) map[string]bool {
	otherEcosystem := false
	for _, p := range projects {
		if p.Kind != "native-build" && p.Kind != "kbuild-kconfig" && p.Kind != "cmake" && p.Kind != "meson" && p.Kind != "autoconf" {
			otherEcosystem = true
			break
		}
	}
	plainMake := func(name string) bool {
		switch path.Base(name) {
		case "Makefile", "GNUmakefile", "makefile":
			return true
		}
		return false
	}
	isTaskName := func(name string) bool {
		switch strings.ToLower(name) {
		case "all", "build", "test", "check", "lint", "fmt", "format", "clean", "install", "uninstall", "help", "run", "dev", "release":
			return true
		}
		return false
	}

	ignored := map[string]bool{}
	for _, p := range projects {
		if !plainMake(p.ID) {
			continue
		}
		ignored[p.ID] = true
		for _, q := range p.Requirements {
			if !strings.HasPrefix(q.Kind, "buildsys-") || q.Kind == "buildsys-unresolved" {
				continue
			}
			if otherEcosystem && q.Kind == "buildsys-make-target" && isTaskName(q.Value) {
				continue
			}
			delete(ignored, p.ID)
			break
		}
	}
	return ignored
}

// rootComponents yields directory owners, retaining every co-located
// project. Native targets describe what a build can produce. Only their
// directory can own files, and only in the absence of a project manifest.
func rootComponents(nodes []mapdoc.Node) iter.Seq[mapdoc.Node] {
	return func(yield func(mapdoc.Node) bool) {
		var native map[string]int
		for i, n := range nodes {
			if n.Kind == mapdoc.NodeComponent && n.Properties["ecosystem"] == "native-build" && n.Properties["project_kind"] == "build-directory" {
				if native == nil {
					native = make(map[string]int)
				}
				native[n.Properties["root"]] = i
			}
		}
		for _, n := range nodes {
			if n.Kind != mapdoc.NodeComponent || n.Properties["ecosystem"] == "native-build" {
				continue
			}
			delete(native, n.Properties["root"])
			if !yield(n) {
				return
			}
		}
		for _, i := range native {
			if !yield(nodes[i]) {
				return
			}
		}
	}
}
