package resolution

import (
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
)

// composerPlans models literal local path repositories, never Composer plugins,
// scripts, environment selection or a solved dependency graph.
func (a *adapterInventory) composerPlans() []*adapterPlan {
	var plans []*adapterPlan
	for _, name := range a.paths {
		if a.limited {
			break
		}
		if path.Base(name) != "composer.json" {
			continue
		}
		p := a.newPlan("composer", name)
		a.composerInputs(p, name)
		if a.files[name].Status != "complete" || slices.Contains(p.unit.ReasonCodes, "unsupported_composer_json") {
			a.unreadRoots[path.Dir(name)] = true
		}
		a.optional(p, path.Join(path.Dir(name), "composer.lock"), "lockfile")
		plans = append(plans, p)
	}
	return plans
}
func (a *adapterInventory) composerInputs(p *adapterPlan, name string) {
	if !a.add(p, name, "manifest") {
		return
	}
	raw, err := declarations.ValidateJSON(a.files[name].Data)
	if err != nil {
		a.partial(p, "unsupported_composer_json")
		return
	}
	if _, ok := raw["scripts"]; ok {
		a.partial(p, "composer_scripts_unevaluated")
	}
	if typ, _ := raw["type"].(string); typ == "composer-plugin" {
		a.partial(p, "composer_plugin_unevaluated")
	}
	if cfg, ok := raw["config"].(map[string]any); ok {
		if _, ok := cfg["allow-plugins"]; ok {
			a.partial(p, "composer_plugin_unevaluated")
		}
	}
	repositories, exists := raw["repositories"]
	if !exists {
		return
	}
	var entries []any
	switch x := repositories.(type) {
	case []any:
		entries = x
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			entries = append(entries, x[k])
		}
	default:
		a.partial(p, "unsupported_composer_repositories")
		return
	}
	for _, item := range entries {
		if !a.charge() {
			return
		}
		m, ok := item.(map[string]any)
		if !ok {
			a.partial(p, "unsupported_composer_repositories")
			continue
		}
		typ, ok := m["type"].(string)
		if !ok {
			a.partial(p, "unsupported_composer_repositories")
			continue
		}
		if typ != "path" {
			continue
		}
		raw, ok := m["url"].(string)
		if !ok || strings.TrimSpace(raw) != raw {
			a.external(p, name, "composer-path-repository", "unsupported_composer_path")
			continue
		}
		target, ok := localTarget(name, raw, "composer.json")
		if !ok {
			a.external(p, name, "composer-path-repository", "unsupported_composer_path")
			continue
		}
		a.relation(p, name, target, "composer-path-repository")
		a.add(p, target, "dependency-input")
	}
}
