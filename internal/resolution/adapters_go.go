package resolution

import (
	"path"

	"github.com/war-and-code/dircue/v2/internal/declarations"
)

func (a *adapterInventory) goPlans() []*adapterPlan {
	docs := map[string]*declarations.Document{}
	ids := []string{}
	for _, name := range a.paths {
		if b := path.Base(name); b != "go.mod" && b != "go.work" {
			continue
		}
		ids = append(ids, name)
		f := a.files[name]
		if f.Status == "complete" {
			docs[name] = declarations.ParseGo(name, f.Data)
		}
	}
	plans := []*adapterPlan{}
	claimed := map[string]bool{}
	uncertain := map[string]bool{}
	for _, root := range ids {
		if path.Base(root) != "go.work" {
			continue
		}
		p := a.newPlan("go", root)
		if !a.goInputs(p, root, docs) {
			p.unit.Coverage.LocalMembership = "partial"
		}
		if doc := docs[root]; doc != nil && len(doc.Diagnostics) > 0 {
			p.unit.Coverage.LocalMembership = "partial"
		}
		if doc := docs[root]; doc != nil && doc.Project != nil {
			moduleNames := map[string]bool{}
			for _, r := range doc.Project.References {
				if r.Kind != "go-workspace-member" {
					continue
				}
				target := r.Target
				if target == "" {
					a.external(p, root, r.Kind, "outside_selected_inventory")
					p.unit.Coverage.LocalMembership = "partial"
					continue
				}
				a.relation(p, root, target, "workspace-member")
				if !a.goInputs(p, target, docs) {
					p.unit.Coverage.LocalMembership = "partial"
					continue
				}
				if member := docs[target]; member != nil && member.Project != nil {
					name := member.Project.Name
					if moduleNames[name] {
						a.partial(p, "duplicate_go_workspace_module")
						p.unit.Coverage.LocalMembership = "partial"
					}
					moduleNames[name] = true
				}
				p.unit.Members = append(p.unit.Members, target)
				claimed[target] = true
			}
		}
		if p.unit.Coverage.LocalMembership == "partial" {
			uncertain[path.Dir(root)] = true
		}
		plans = append(plans, p)
	}
	for _, name := range ids {
		if path.Base(name) != "go.mod" || claimed[name] {
			continue
		}
		p := a.newPlan("go", name)
		a.goInputs(p, name, docs)
		plans = append(plans, p)
	}
	for _, p := range plans {
		a.qualifyUncertainAncestor(p, uncertain)
	}
	return plans
}
func (a *adapterInventory) goInputs(p *adapterPlan, name string, docs map[string]*declarations.Document) bool {
	if !a.add(p, name, "manifest") || !a.parsed(p, docs[name]) {
		return false
	}
	if p.visited[name] {
		return true
	}
	p.visited[name] = true
	// Only main modules and the workspace supply checksums and replacements.
	// A replacement module contributes its go.mod, not its own build context.
	sum := "go.sum"
	if path.Base(name) == "go.work" {
		sum = "go.work.sum"
	}
	a.optional(p, path.Join(path.Dir(name), sum), "checksum")
	a.optional(p, path.Join(path.Dir(name), "vendor/modules.txt"), "vendor-metadata")
	for _, r := range docs[name].Project.References {
		if r.Kind != "go-local-replacement" {
			continue
		}
		if r.Target == "" {
			a.external(p, name, r.Kind, "outside_selected_inventory")
			continue
		}
		a.relation(p, name, r.Target, "local-replacement")
		if a.add(p, r.Target, "manifest") {
			a.parsed(p, docs[r.Target])
		}
	}
	return true
}
