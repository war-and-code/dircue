package projects

import (
	"slices"
	"strings"
)

// Reuse the declaration parser's tree. Only fixed condition codes leave the
// reader, never activation values, command lines or configuration contents.
func mavenConditions(root *jvmNode, p Project) []string {
	seen := make(map[string]bool)
	for _, code := range p.MavenConditions {
		seen[code] = true
	}
	for _, r := range p.Requirements {
		if r.unresolvedProperty {
			seen["maven_unresolved_property"] = true
		}
		switch r.Kind {
		case "maven-parent", "maven-plugin", "maven-managed-plugin", "maven-dependency", "maven-managed-dependency", "maven-bom-import":
			_, rest, _ := strings.Cut(r.Value, ":")
			_, v, _ := strings.Cut(rest, ":")
			if strings.HasPrefix(v, "[") || strings.HasPrefix(v, "(") {
				seen["maven_version_range"] = true
			}
		}
	}
	for _, ref := range p.References {
		if ref.State == "unresolved" && strings.Contains(ref.Value, "${") {
			seen["maven_unresolved_property"] = true
		}
	}
	for _, profile := range root.child("profiles").list("profile") {
		seen["maven_profile"] = true
		a := profile.child("activation")
		for _, kind := range []string{"property", "jdk", "os", "file"} {
			if a.child(kind) != nil {
				seen["maven_activation_"+kind] = true
			}
		}
		if strings.EqualFold(a.value("activeByDefault"), "true") {
			seen["maven_activation_default"] = true
		}
	}
	var walk func(*jvmNode)
	walk = func(n *jvmNode) {
		s := n.text.String()
		if strings.Contains(s, "${") {
			if strings.Contains(s, "${env.") {
				seen["maven_environment_reference"] = true
			}
			if strings.Contains(s, "${revision}") || strings.Contains(s, "${sha1}") || strings.Contains(s, "${changelist}") {
				seen["maven_ci_property"] = true
			}
		}
		for _, c := range n.children {
			if c.name.Space == root.name.Space {
				walk(c)
			}
		}
	}
	walk(root)
	var codes []string
	for code := range seen {
		codes = append(codes, code)
	}
	slices.Sort(codes)
	return codes
}
