package resolution

import (
	"path"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// cargoPlans uses the same bounded manifest reader and ownership linker as
// declaration collection. It never invokes Cargo or reads outside the input.
func (a *adapterInventory) cargoPlans() []*adapterPlan {
	docs := map[string]*declarations.Document{}
	selected := map[string]bool{}
	ids := []string{}
	hasConfig := false
	list := []*declarations.Document{}
	for _, name := range a.paths {
		selected[name] = true
		if base := path.Base(name); base == "config" || base == "config.toml" {
			hasConfig = true
		}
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
		a.cargoManifest(p, root, docs, "manifest")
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
			a.cargoManifest(p, ref.Target, docs, "manifest")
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
		a.cargoManifest(p, name, docs, "manifest")
		a.optional(p, path.Join(path.Dir(name), "Cargo.lock"), "lockfile")
		plans = append(plans, p)
	}
	for _, p := range plans {
		a.qualifyUncertainAncestor(p, uncertain)
		if hasConfig {
			a.cargoConfigs(p)
		}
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

// Cargo searches from the invocation directory. Keep candidate configuration
// for root and member invocations without assuming a particular working directory.
func (a *adapterInventory) cargoConfigs(p *adapterPlan) {
	seen := map[string]bool{}
	for _, member := range p.unit.Members {
		for dir := path.Dir(member); !seen[dir]; dir = path.Dir(dir) {
			if !a.charge() {
				return
			}
			seen[dir] = true
			for _, base := range []string{"config", "config.toml"} {
				file := path.Join(dir, ".cargo", base)
				if _, ok := a.files[file]; !ok {
					continue
				}
				a.partial(p, "cargo_configuration_unevaluated")
				if a.add(p, file, "cargo-config") && a.retain(len(file)+128) {
					p.unit.Conditions = append(p.unit.Conditions, mapdoc.ResolutionCondition{Path: file, Code: "cargo_configuration_unevaluated", State: "unevaluated"})
				}
			}
		}
	}
}

func (a *adapterInventory) cargoManifest(p *adapterPlan, name string, docs map[string]*declarations.Document, role string) {
	if p.visited[name] {
		if !p.inputs[name][role] {
			a.add(p, name, role)
		}
		return
	}
	if !a.charge() {
		a.partial(p, "adapter_limit")
		p.unit.Coverage.LocalMembership = "partial"
		return
	}
	if !a.add(p, name, role) {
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
		case "cargo-target-unavailable", "cargo-build-script-unavailable": // Source files are outside this manifest and lock inventory.
		default:
			a.partial(p, "cargo_declaration_incomplete")
			if strings.Contains(diag.Code, "workspace") || strings.Contains(diag.Code, "member") || strings.Contains(diag.Code, "resolution-limit") || strings.HasPrefix(diag.Code, "invalid-cargo") || diag.Code == "cargo-unlisted-nested-package" {
				p.unit.Coverage.LocalMembership = "partial"
			}
		}
	}
	// The declaration reader emits requirements for every dependency source,
	// including local paths. Record each condition once per declaring manifest.
	var optional, target, features bool
	for _, req := range d.Project.Requirements {
		if req.Kind != "cargo-dependency" && req.Kind != "cargo-workspace-dependency" {
			continue
		}
		if !a.charge() {
			return
		}
		optional = optional || strings.Contains(req.Condition, "; optional=true")
		target = target || strings.Contains(req.Condition, "; target=")
		features = features || strings.Contains(req.Condition, "; features=")
	}
	for _, c := range []struct {
		present bool
		code    string
	}{{optional, "cargo_dependency_optional"}, {target, "cargo_dependency_target"}, {features, "cargo_dependency_features"}} {
		if c.present && a.retain(len(name)+len(c.code)+96) {
			p.unit.Conditions = append(p.unit.Conditions, mapdoc.ResolutionCondition{Path: name, Code: c.code, State: "unevaluated"})
		}
	}
	for _, ref := range d.Project.References {
		if !a.charge() {
			return
		}
		switch ref.Kind {
		case "cargo-path-dependency", "cargo-workspace-path-dependency":
			if ref.Target == "" || ref.TargetStatus != "present" || docs[ref.Target] == nil {
				a.external(p, name, ref.Kind, "local_dependency_uninspected")
				continue
			}
			a.relation(p, name, ref.Target, "local-path-dependency")
			a.cargoManifest(p, ref.Target, docs, "dependency-input")
		case "cargo-workspace-root":
			if ref.Target == "" || ref.TargetStatus != "present" || docs[ref.Target] == nil {
				a.external(p, name, ref.Kind, "workspace_root_uninspected")
				p.unit.Coverage.LocalMembership = "partial"
			} else if ref.Target != name {
				a.relation(p, name, ref.Target, "workspace-root")
				a.cargoManifest(p, ref.Target, docs, "workspace-root")
			}
		}
	}
}
