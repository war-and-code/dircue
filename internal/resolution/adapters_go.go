package resolution

import (
	"path"

	"github.com/war-and-code/dircue/internal/declarations"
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
	for _, root := range ids {
		if path.Base(root) != "go.work" {
			continue
		}
		p := a.newPlan("go", root)
		a.goInputs(p, root, docs, map[string]bool{}, 0)
		if doc := docs[root]; doc != nil && doc.Project != nil {
			for _, r := range doc.Project.References {
				if r.Kind != "go-workspace-member" {
					continue
				}
				target := r.Target
				if target == "" {
					a.external(p, root, r.Kind, "outside_selected_inventory")
					continue
				}
				if !a.parsed(p, target, docs[target]) {
					p.unit.Coverage.LocalMembership = "partial"
					continue
				}
				p.unit.Members = append(p.unit.Members, target)
				claimed[target] = true
				a.relation(p, root, target, "workspace-member")
				a.goInputs(p, target, docs, map[string]bool{}, 0)
			}
		}
		plans = append(plans, p)
	}
	for _, name := range ids {
		if path.Base(name) != "go.mod" || claimed[name] {
			continue
		}
		p := a.newPlan("go", name)
		a.goInputs(p, name, docs, map[string]bool{}, 0)
		plans = append(plans, p)
	}
	return plans
}
func (a *adapterInventory) goInputs(p *adapterPlan, name string, docs map[string]*declarations.Document, active map[string]bool, depth int) {
	if depth > 64 {
		a.partial(p, "input_depth_limit")
		return
	}
	if active[name] {
		a.partial(p, "input_cycle")
		return
	}
	if !a.add(p, name, "manifest") {
		return
	}
	if p.visited[name] {
		return
	}
	p.visited[name] = true
	active[name] = true
	defer delete(active, name)
	doc := docs[name]
	if !a.parsed(p, name, doc) {
		return
	}
	sum := "go.sum"
	if path.Base(name) == "go.work" {
		sum = "go.work.sum"
	}
	a.optional(p, path.Join(path.Dir(name), sum), "checksum")
	for _, r := range doc.Project.References {
		if r.Kind != "go-local-replacement" {
			continue
		}
		if r.Target == "" {
			a.external(p, name, r.Kind, "outside_selected_inventory")
			continue
		}
		a.relation(p, name, r.Target, "local-replacement")
		a.goInputs(p, r.Target, docs, active, depth+1)
	}
}
