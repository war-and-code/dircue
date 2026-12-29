package resolution

import (
	"path"
	"strings"
)

func terraformManifest(p string) bool {
	return strings.HasSuffix(p, ".tf") || strings.HasSuffix(p, ".tf.json")
}
func (a *adapterInventory) infrastructurePlans(group string) []*adapterPlan {
	byDir := map[string][]string{}
	for _, name := range a.paths {
		if !a.charge() {
			break
		}
		base := path.Base(name)
		if group == "terraform" && terraformManifest(name) || group == "helm" && base == "Chart.yaml" || group == "dbt" && base == "dbt_project.yml" {
			dir := path.Dir(name)
			byDir[dir] = append(byDir[dir], name)
		}
	}
	// a.paths is lexical, so roots are visited deterministically without relying on map order.
	var plans []*adapterPlan
	for _, root := range a.paths {
		if a.limited {
			break
		}
		dir := path.Dir(root)
		members := byDir[dir]
		if len(members) == 0 || members[0] != root {
			continue
		}
		p := a.newPlan(group, root)
		p.unit.Coverage.LocalMembership = "partial"
		a.partial(p, group+"_evaluation_unevaluated")
		for i, name := range members {
			if i > 0 {
				p.unit.Members = append(p.unit.Members, name)
			}
			a.add(p, name, "manifest")
		}
		switch group {
		case "terraform":
			a.optional(p, path.Join(dir, ".terraform.lock.hcl"), "lockfile")
		case "helm":
			a.optional(p, path.Join(dir, "Chart.lock"), "lockfile")
		case "dbt":
			for _, base := range []string{"packages.yml", "dependencies.yml"} {
				a.optional(p, path.Join(dir, base), "dependency-input")
			}
			a.optional(p, path.Join(dir, "package-lock.yml"), "lockfile")
		}
		plans = append(plans, p)
	}
	return plans
}
