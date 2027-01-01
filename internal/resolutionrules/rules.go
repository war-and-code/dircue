// Package resolutionrules identifies the inventory versions whose semantics
// the reader can use for comparisons and per-unit routes.
package resolutionrules

import "github.com/war-and-code/dircue/v2/internal/ecosystems"

const (
	Version  = "1"
	Legacy   = "maven-local-inputs-v1"
	Previous = "multi-ecosystem-local-inputs-v1"
	Current  = "multi-ecosystem-local-inputs-v2"
)

func Supported(version, ruleSet, ecosystem, adapterVersion string) bool {
	if version != Version {
		return false
	}
	if ruleSet == Legacy {
		return ecosystem == "maven" && adapterVersion == ""
	}
	if ruleSet != Current && ruleSet != Previous {
		return false
	}
	switch ecosystem {
	case "flyway", "liquibase", "terraform", "helm", "dbt", "bun", "swift", "mix", "sbt", "composer":
		return ruleSet == Current && adapterVersion == ecosystem+"-local-inputs-v1"
	}
	if ruleSet == Current {
		// Catalog entries share one reader. They never claim complete inputs.
		if m := ecosystems.ByID(ecosystem); m != nil && !m.Dedicated {
			return adapterVersion == ecosystem+"-local-inputs-v1"
		}
	}
	if ecosystem == "cargo" && ruleSet == Current {
		return adapterVersion == "cargo-local-inputs-v2"
	}
	if ecosystem == "gradle" && ruleSet == Current && adapterVersion == "gradle-local-inputs-v2" {
		// Version 2 counts committed lockfiles as inputs. Version 1 is still
		// readable, but the two cannot be compared.
		return true
	}
	if adapterVersion != ecosystem+"-local-inputs-v1" {
		return false
	}
	switch ecosystem {
	case "maven", "gradle", "npm", "pnpm", "yarn", "nuget", "go", "python", "ruby", "pub", "cargo":
		return true
	}
	return false
}
