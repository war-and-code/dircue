package resolution

import (
	"path"
	"strings"

	"github.com/war-and-code/dircue/internal/declarations"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

// cargoPlans uses the same bounded manifest reader and ownership linker as
// declaration collection. It never invokes Cargo or reads outside the input.
func (a *adapterInventory) cargoPlans() []*adapterPlan {
	docs := map[string]*declarations.Document{}
	selected := map[string]bool{}
	ids := []string{}
	list := []*declarations.Document{}
	for _, name := range a.paths {
		selected[name] = true
		if path.Base(name) != "Cargo.toml" {
			continue
		}
		ids = append(ids, name)
		f := a.files[name]
		if f.Status == "complete" {
			d := declarations.ParseCargo(name, f.Data)
			if d != nil {
				docs[name] = d
				list = append(list, d)
			}
		}
	}
	a.limits.Work = declarations.ResolveCargoBounded(list, selected, a.limits.Work)
	if a.limits.Work <= 0 {
		a.limited = true
	}
	plans := []*adapterPlan{}
	claimed := map[string]bool{}
	uncertain := map[string]bool{}
	unknownBelow := map[string]bool{}
	for _, name := range ids {
		d := docs[name]
		if d != nil && d.Parsed {
			continue
		}
		dir := path.Dir(name)
		uncertain[dir] = true
		for {
			if !a.charge() {
				break
			}
			unknownBelow[dir] = true
			if dir == "." {
				break
			}
			dir = path.Dir(dir)
		}
	}

	for _, root := range ids {
		d := docs[root]
		if !cargoWorkspace(d) {
			continue
		}
		p := a.newPlan("cargo", root)
		p.unit.AdapterVersion = "cargo-local-inputs-v2"
		a.cargoManifest(p, root, docs)
		if unknownBelow[path.Dir(root)] {
			p.unit.Coverage.LocalMembership = "partial"
			a.partial(p, "cargo_inventory_uninspected")
		}
		a.optional(p, path.Join(path.Dir(root), "Cargo.lock"), "lockfile")
		for _, ref := range d.Project.References {
			if !a.charge() {
				p.unit.Coverage.LocalMembership = "partial"
				a.partial(p, "adapter_limit")
				break
			}
			if ref.Kind != "cargo-workspace-member" && ref.Kind != "cargo-workspace-path-member" {
				continue
			}
			if ref.Target == root {
				continue
			}
			if ref.State != "declared" || ref.Target == "" || ref.TargetStatus != "present" || docs[ref.Target] == nil {
				p.unit.Coverage.LocalMembership = "partial"
				a.partial(p, "cargo_membership_unresolved")
				continue
			}
			a.relation(p, root, ref.Target, "workspace-member")
			p.unit.Members = append(p.unit.Members, ref.Target)
			claimed[ref.Target] = true
			a.cargoManifest(p, ref.Target, docs)
		}
		if p.unit.Coverage.LocalMembership != "complete" {
			uncertain[path.Dir(root)] = true
		}
		plans = append(plans, p)
	}
	for _, name := range ids {
		if claimed[name] {
			continue
		}
		d := docs[name]
		if d != nil && cargoWorkspace(d) {
			continue
		}
		p := a.newPlan("cargo", name)
		p.unit.AdapterVersion = "cargo-local-inputs-v2"
		a.cargoManifest(p, name, docs)
		a.optional(p, path.Join(path.Dir(name), "Cargo.lock"), "lockfile")
		plans = append(plans, p)
	}
	for _, p := range plans {
		a.qualifyUncertainAncestor(p, uncertain)
	}
	return plans
}
func cargoWorkspace(d *declarations.Document) bool {
	if d == nil || d.Project == nil {
		return false
	}
	for _, r := range d.Project.Requirements {
		if r.Kind == "cargo-workspace-root" {
			return true
		}
	}
	return false
}

func (a *adapterInventory) cargoManifest(p *adapterPlan, name string, docs map[string]*declarations.Document) {
	if p.visited[name] {
		return
	}
	if !a.charge() {
		a.partial(p, "adapter_limit")
		p.unit.Coverage.LocalMembership = "partial"
		return
	}
	if !a.add(p, name, "manifest") {
		p.unit.Coverage.LocalMembership = "partial"
		return
	}
	p.visited[name] = true
	d := docs[name]
	if d == nil || !d.Parsed || d.Project == nil {
		a.partial(p, "unsupported_manifest_syntax")
		p.unit.Coverage.LocalMembership = "partial"
		return
	}
	for _, diag := range d.Diagnostics {
		switch diag.Code {
		case "cargo-target-unavailable": // Source targets do not determine dependency inputs.
		default:
			a.partial(p, "cargo_declaration_incomplete")
			if strings.Contains(diag.Code, "workspace") || strings.Contains(diag.Code, "member") || strings.Contains(diag.Code, "resolution-limit") || strings.HasPrefix(diag.Code, "invalid-cargo") || diag.Code == "cargo-unlisted-nested-package" {
				p.unit.Coverage.LocalMembership = "partial"
			}
		}
	}
	for _, ref := range d.Project.References {
		if !a.charge() {
			a.partial(p, "adapter_limit")
			p.unit.Coverage.LocalMembership = "partial"
			break
		}
		switch ref.Kind {
		case "cargo-path-dependency", "cargo-workspace-path-dependency":
			for _, c := range []struct{ marker, code string }{{"optional=true", "cargo_dependency_optional"}, {"target=", "cargo_dependency_target"}, {"features=", "cargo_dependency_features"}} {
				if strings.Contains(ref.Condition, "; "+c.marker) {
					if !a.retain(len(name) + len(c.code) + 96) {
						a.partial(p, "adapter_limit")
						break
					}
					p.unit.Conditions = append(p.unit.Conditions, mapdoc.ResolutionCondition{Path: name, Code: c.code, State: "unevaluated"})
				}
			}
			if ref.Target == "" || ref.TargetStatus != "present" || docs[ref.Target] == nil {
				a.external(p, name, ref.Kind, "local_dependency_uninspected")
				continue
			}
			a.relation(p, name, ref.Target, "local-path-dependency")
			a.cargoManifest(p, ref.Target, docs)
		case "cargo-workspace-root":
			if ref.Target == "" || ref.TargetStatus != "present" || docs[ref.Target] == nil {
				a.external(p, name, ref.Kind, "workspace_root_uninspected")
				p.unit.Coverage.LocalMembership = "partial"
			} else if ref.Target != name {
				a.relation(p, name, ref.Target, "workspace-root")
				a.cargoManifest(p, ref.Target, docs)
			}
		}
	}
}
