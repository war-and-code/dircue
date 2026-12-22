package resolution

import (
	"path"
	"strings"
)

func migrationCandidate(name string) bool {
	b := strings.ToLower(path.Base(name))
	if b == "flyway.conf" || b == "liquibase.properties" {
		return true
	}
	p := "/" + strings.ToLower(name)
	return strings.HasSuffix(p, ".sql") && (strings.Contains(p, "/db/migration/") || strings.Contains(p, "/migrations/")) || strings.HasPrefix(b, "db.changelog") && (strings.HasSuffix(b, ".xml") || strings.HasSuffix(b, ".yaml") || strings.HasSuffix(b, ".yml") || strings.HasSuffix(b, ".json"))
}
func (a *adapterInventory) migrationPlans() []*adapterPlan {
	var plans []*adapterPlan
	for _, name := range a.paths {
		b := strings.ToLower(path.Base(name))
		eco := ""
		if b == "flyway.conf" {
			eco = "flyway"
		} else if b == "liquibase.properties" {
			eco = "liquibase"
		}
		if eco == "" {
			continue
		}
		p := a.newPlan(eco, name)
		a.add(p, name, "manifest")
		p.unit.Coverage.LocalMembership = "partial"
		a.partial(p, "migration_configuration_unevaluated")
		root := path.Dir(name)
		for _, candidate := range a.paths {
			if !a.charge() {
				break
			}
			if candidate == name || !migrationCandidate(candidate) {
				continue
			}
			rel, ok := relativeUnder(root, candidate)
			if !ok {
				continue
			}
			if strings.Contains("/"+strings.ToLower(rel), "/db/migration/") || strings.Contains("/"+strings.ToLower(rel), "/migrations/") || strings.HasPrefix(strings.ToLower(path.Base(rel)), "db.changelog") {
				a.add(p, candidate, "migration-input")
			}
		}
		plans = append(plans, p)
	}
	return plans
}
