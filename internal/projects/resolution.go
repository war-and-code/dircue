package projects

import (
	"slices"
	"strings"
)

// MavenConditions inspects only the already bounded POM bytes. Never return
// property text, plugin configuration, activation values or command lines.
func MavenConditions(data []byte) []string {
	root, ok := jvmXML(data)
	if !ok || root.name.Local != "project" || !jvmKnownMavenNamespace(root.name.Space) {
		return []string{"maven_pom_uninterpreted"}
	}
	seen := map[string]bool{}
	section := func(n *jvmNode) {
		for _, plugins := range []*jvmNode{n.child("build").child("plugins"), n.child("build").child("pluginManagement").child("plugins")} {
			for _, plugin := range plugins.list("plugin") {
				if strings.EqualFold(plugin.value("extensions"), "true") {
					seen["maven_plugin_extensions"] = true
				}
			}
		}
		for _, deps := range []*jvmNode{n.child("dependencies"), n.child("dependencyManagement").child("dependencies")} {
			for _, dep := range deps.list("dependency") {
				if v := dep.value("version"); strings.HasPrefix(v, "[") || strings.HasPrefix(v, "(") {
					seen["maven_version_range"] = true
				}
			}
		}
	}
	section(root)
	for _, p := range root.child("profiles").list("profile") {
		seen["maven_profile"] = true
		section(p)
		a := p.child("activation")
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
		if strings.Contains(s, "${env.") {
			seen["maven_environment_reference"] = true
		}
		for _, token := range []string{"${revision}", "${sha1}", "${changelist}"} {
			if strings.Contains(s, token) {
				seen["maven_ci_property"] = true
			}
		}
		for _, c := range n.children {
			walk(c)
		}
	}
	walk(root)
	codes := make([]string, 0, len(seen))
	for code := range seen {
		codes = append(codes, code)
	}
	slices.Sort(codes)
	return codes
}
