package reconcilerules

import (
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/manifestfacts"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// A configuration can govern every member even when its own path isn't
// a member. A partial fingerprint by itself says nothing about versions.
type versionConditions struct {
	unit  string
	paths map[string]bool
	// packages holds qualifications that name a single declared package.
	packages map[string]string
	uv       map[string]map[string]string
	uvRoot   string
	// Maven arguments and settings can supply property values. They cannot
	// replace a version, scope or identity that a POM states literally.
	mavenProperties bool
}

func (x *Index) versionConditions(u *mapdoc.ResolutionUnit, remaining *int) (versionConditions, bool) {
	v := versionConditions{paths: map[string]bool{}}
	limited, extensions, overrides := false, false, false
	for _, reason := range u.ReasonCodes {
		if !charge(remaining) {
			return v, false
		}
		switch reason {
		case "maven_config_uninspected":
			v.mavenProperties = true
		case "context_limit":
			limited = true
		case "node_overrides_unevaluated":
			overrides = true
		case "maven_extension_uninspected",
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
		case "maven_extensions":
			extensions = true
		case "node_overrides_unevaluated":
			if c.Package == "" {
				v.unit = first(v.unit, c.Code)
				continue
			}
			if v.packages == nil {
				v.packages = map[string]string{}
			}
			v.packages[c.Package] = c.Code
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
	if overrides && len(v.packages) == 0 {
		v.unit = first(v.unit, "node_overrides_unevaluated")
	}
	if v.mavenProperties && (extensions || limited) {
		// An extension runs code, and a dropped marker could have named one.
		v.unit = first(v.unit, "maven_config_uninspected")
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
	if reason := v.packages[key]; reason != "" {
		return reason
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

// literalMaven finds declarations whose identity and version contain no
// property. The management facts keep the text that was written in the POM.
// Every unit is read, because a child inherits what its parent's unit records.
func literalMaven(units []mapdoc.ResolutionUnit, remaining *int) (map[string]bool, bool) {
	literal := map[string]bool{}
	for _, u := range units {
		if !charge(remaining) {
			return literal, false
		}
		// A shortened list can omit a property-based duplicate.
		if u.MavenManagement == nil || slices.Contains(u.MavenManagement.Reasons, "management_limit") {
			continue
		}
		for _, m := range u.MavenManagement.Declarations {
			if !charge(remaining) {
				return literal, false
			}
			key := m.Path + "\x00" + m.Group + ":" + m.Artifact
			plain := !strings.Contains(m.Version, "$") && m.Version != "[value-withheld]" && !slices.Contains(m.Reasons, "property_identity")
			if previous, ok := literal[key]; ok {
				plain = plain && previous
			}
			literal[key] = plain
		}
	}
	return literal, true
}
