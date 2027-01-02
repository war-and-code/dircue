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
		case "git_subtree_ancestor_inputs_uninspected", "maven_extension_uninspected",
			"manager_hook_unevaluated", "manager_plugins_unevaluated", "cargo_configuration_unevaluated":
			v.unit = first(v.unit, reason)
		case "gradle_build_logic_unresolved", "gradle_buildsrc_uninspected", "gradle_build_syntax_unsupported":
			v.unit = first(v.unit, "unevaluated_resolution_conditions")
		}
	}
	var profiles []string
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
			// Other conditions, such as an unrelated plugin version range,
			// qualify only declarations in the POM where they were observed.
			if c.Code == "maven_profile" || strings.HasPrefix(c.Code, "maven_activation_") {
				profiles = append(profiles, c.Path)
			}
		}
	}
	if overrides && len(v.packages) == 0 {
		v.unit = first(v.unit, "node_overrides_unevaluated")
	}
	if v.mavenProperties && (extensions || limited) {
		// An extension runs code, and a dropped marker could have named one.
		v.unit = first(v.unit, "maven_config_uninspected")
	} else if limited {
		// Truncated context can also hide a POM profile or activation.
		v.unit = first(v.unit, "unevaluated_resolution_conditions")
	}
	if packageEcosystem(u.Ecosystem) == "npm" && v.paths[path.Join(u.Root, "package.json")] {
		// Lifecycle scripts in a workspace root can affect every member.
		v.unit = first(v.unit, "unevaluated_resolution_conditions")
	}
	if u.Ecosystem == "maven" && v.unit == "" && len(profiles) > 0 {
		return v, v.qualifyMavenConsumers(u, profiles, remaining)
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

// A profile can affect a reactor's modules as well as consumers of a
// parent or imported BOM. Follow these relationships only in the direction
// of influence, so a sibling's own profile does not qualify the reactor.
func (v versionConditions) qualifyMavenConsumers(u *mapdoc.ResolutionUnit, queue []string, remaining *int) bool {
	consumers := make(map[string][]string)
	for _, e := range u.Relationships {
		if !charge(remaining) {
			return false
		}
		switch e.Kind {
		case "module":
			consumers[e.From] = append(consumers[e.From], e.To)
		case "parent", "bom-import":
			consumers[e.To] = append(consumers[e.To], e.From)
		}
	}
	for i := 0; i < len(queue); i++ {
		// Expand each input just once even if it has multiple activations
		// or is reached through both the reactor and inheritance.
		source := queue[i]
		for _, p := range consumers[source] {
			if !charge(remaining) {
				return false
			}
			v.paths[p] = true
			queue = append(queue, p)
		}
		delete(consumers, source)
	}
	return true
}

func (v versionConditions) reason(member, key string) string {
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
	if v.paths[member] {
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
