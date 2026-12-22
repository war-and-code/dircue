package resolution

import "path"

// A partial workspace can own any descendant not already established as a
// member. Walk ancestors instead of comparing every pair of manifests.
func (a *adapterInventory) qualifyUncertainAncestor(p *adapterPlan, roots map[string]bool) {
	if len(roots) == 0 {
		return
	}
	dir := path.Dir(p.unit.Root)
	if p.unit.Root == "." {
		return
	}
	for {
		if !a.charge() {
			return
		}
		if roots[dir] {
			p.unit.Coverage.LocalMembership = "partial"
			a.partial(p, "ancestor_workspace_uninspected")
			return
		}
		if dir == "." {
			return
		}
		dir = path.Dir(dir)
	}
}
