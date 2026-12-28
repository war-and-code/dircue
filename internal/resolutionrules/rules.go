// Package resolutionrules identifies the inventory versions whose semantics
// the reader can use for comparisons and per-unit routes.
package resolutionrules

const (
	Version = "1"
	Legacy  = "maven-local-inputs-v1"
	Current = "multi-ecosystem-local-inputs-v1"
)

func Supported(version, ruleSet, ecosystem, adapterVersion string) bool {
	if version != Version {
		return false
	}
	if ruleSet == Legacy {
		return ecosystem == "maven" && adapterVersion == ""
	}
	if ruleSet != Current || adapterVersion != ecosystem+"-local-inputs-v1" {
		return false
	}
	switch ecosystem {
	case "maven", "gradle", "npm", "pnpm", "yarn", "nuget", "go", "python", "ruby", "pub", "cargo":
		return true
	}
	return false
}
