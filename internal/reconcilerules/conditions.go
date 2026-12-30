package reconcilerules

import (
	"path"

	"github.com/war-and-code/dircue/v2/internal/manifestfacts"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// A configuration can govern every member even when its own path isn't
// a member. A partial fingerprint by itself says nothing about versions.
type versionConditions struct {
	unit   string
	paths  map[string]bool
	uv     map[string]map[string]string
	uvRoot string
}

func (x *Index) versionConditions(u *mapdoc.ResolutionUnit, remaining *int) (versionConditions, bool) {
	v := versionConditions{paths: map[string]bool{}}
	for _, reason := range u.ReasonCodes {
		if !charge(remaining) {
			return v, false
		}
		switch reason {
		case "maven_config_uninspected", "maven_extension_uninspected", "node_overrides_unevaluated",
			"manager_hook_unevaluated", "manager_plugins_unevaluated", "cargo_configuration_unevaluated":
			v.unit = first(v.unit, reason)
		case "gradle_build_logic_unresolved", "gradle_buildsrc_uninspected", "gradle_build_syntax_unsupported":
			v.unit = first(v.unit, "unevaluated_resolution_conditions")
		}
	}
	for _, c := range u.Conditions {
		if !charge(remaining) {
			return v, false
		}
		switch c.Code {
		case "unsupported_python_environment_syntax":
			v.unit = first(v.unit, c.Code)
		case "registry_evidence_incomplete":
			// A missing origin alone cannot change a direct version.
		case "uv_override_dependencies_unevaluated", "uv_sources_unevaluated", "uv_constraint_dependencies_unevaluated", "uv_exclude_dependencies_unevaluated":
			// Package-specific conditions are indexed below.
		default:
			v.paths[c.Path] = true
		}
	}
	if u.Ecosystem != "python" {
		return v, true
	}
	v.uvRoot = path.Join(u.Root, "pyproject.toml")
	// A workspace root can supply overrides and sources for every member.
	// A member's own rules never affect an unrelated sibling.
	v.uv = map[string]map[string]string{}
	for _, member := range u.Members {
		if !charge(remaining) {
			return v, false
		}
		if path.Base(member) != "pyproject.toml" {
			continue
		}
		for _, req := range x.projects[member].Requirements {
			if !charge(remaining) {
				return v, false
			}
			var reason string
			switch req.Kind {
			case "uv-source-declaration":
				reason = "uv_sources_unevaluated"
			case "uv-constraint-dependency":
				reason = "uv_constraint_dependencies_unevaluated"
			case "uv-exclude-dependency":
				reason = "uv_exclude_dependencies_unevaluated"
			case "uv-override-dependency":
				reason = "uv_override_dependencies_unevaluated"
			default:
				continue
			}
			if v.uv[member] == nil {
				v.uv[member] = map[string]string{}
			}
			key := manifestfacts.PythonKey(req.Value)
			v.uv[member][key] = first(v.uv[member][key], reason)
		}
	}
	return v, true
}

func (v versionConditions) reason(member, key, root string) string {
	if v.unit != "" {
		return v.unit
	}
	if v.uv != nil {
		if reason := first(v.uv[member][key], v.uv[v.uvRoot][key]); reason != "" {
			return reason
		}
	}
	if v.paths[member] || v.paths[root] || v.paths["."] {
		return "unevaluated_resolution_conditions"
	}
	return ""
}
