package resolution

import (
	"maps"
	"path"
	"slices"
	"strings"
)

// MigrationAnchorKind identifies the configuration that establishes a unit.
func MigrationAnchorKind(name string) string {
	b := path.Base(name)
	switch {
	case strings.EqualFold(b, "flyway.conf"):
		return "flyway"
	case strings.EqualFold(b, "liquibase.properties"):
		return "liquibase"
	}
	return ""
}

// MigrationInputKind identifies conventional inputs. Their bytes are only
// needed when a matching configuration is selected in an ancestor directory.
func MigrationInputKind(name string) string {
	b := path.Base(name)
	switch strings.ToLower(path.Ext(b)) {
	case ".sql":
		dir := "/" + strings.ToLower(path.Dir(name)) + "/"
		if strings.Contains(dir, "/db/migration/") || strings.Contains(dir, "/migrations/") {
			return "flyway"
		}
	case ".xml", ".yaml", ".yml", ".json":
		if strings.HasPrefix(strings.ToLower(b), "db.changelog") {
			return "liquibase"
		}
	}
	return ""
}

func (a *adapterInventory) migrationPlans() []*adapterPlan {
	// a.paths is sorted. Restrict each walk to the matching subtree so that
	// independent configurations do not consume one another's traversal budget.
	inputs := map[string][]string{}
	for _, name := range a.paths {
		if kind := MigrationInputKind(name); kind != "" {
			inputs[kind] = append(inputs[kind], name)
		}
	}
	omitted := map[string][]string{}
	for kind, dirs := range a.limits.MigrationOmitted {
		omitted[kind] = slices.Sorted(maps.Keys(dirs))
	}
	var plans []*adapterPlan
	for _, name := range a.paths {
		eco := MigrationAnchorKind(name)
		if eco == "" {
			continue
		}
		p := a.newPlan(eco, name)
		a.add(p, name, "manifest")
		p.unit.Coverage.LocalMembership = "partial"
		a.partial(p, "migration_configuration_unevaluated")
		root := path.Dir(name)
		prefix := ""
		if root != "." {
			prefix = root + "/"
		}
		dirs := a.limits.MigrationOmitted[eco]
		i, _ := slices.BinarySearch(omitted[eco], prefix)
		if dirs[""] || dirs[root] || i < len(omitted[eco]) && strings.HasPrefix(omitted[eco][i], prefix) {
			a.partial(p, "migration_input_limit")
		}
		paths := inputs[eco]
		start, _ := slices.BinarySearch(paths, prefix)
		for _, candidate := range paths[start:] {
			if !strings.HasPrefix(candidate, prefix) || !a.charge() {
				break
			}
			a.add(p, candidate, "migration-input")
		}
		plans = append(plans, p)
	}
	return plans
}
