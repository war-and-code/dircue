package resolution

import (
	"strings"

	"github.com/war-and-code/dircue/v2/internal/gradlelexer"
)

func gradleNames(names ...string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, name := range names {
		out[name] = true
	}
	return out
}

var (
	// Any use of these names can replace, add, lock or reject a module after
	// it has been declared.
	gradleResolutionRules = gradleNames("belongsTo", "capabilitiesResolution", "componentSelection", "defaultDependencies",
		"dependencyLocking", "dependencySubstitution", "eachDependency", "replacedBy", "setExtendsFrom", "useTarget", "useVersion", "withDependencies", "withModule")
	// These strategy settings control caching and failure, not selection.
	gradleStrategySettings = gradleNames("cacheChangingModulesFor", "cacheDynamicVersionsFor", "failOnChangingVersions",
		"failOnDynamicVersions", "failOnNonReproducibleResolution", "failOnVersionConflict")
	// These members read a configuration or filter the container. Any later
	// member of the same expression is still checked.
	gradleConfigurationReads = gradleNames("any", "asFileTree", "asPath", "collect", "contains", "elements", "every",
		"files", "filter", "find", "findAll", "findByName", "first", "flatMap", "isEmpty", "join", "map", "matching",
		"names", "resolve", "singleFile", "size", "sort", "toList")
	// These calls create, select or join configurations, or set properties
	// that leave every declared dependency in place.
	gradleConfigurationCalls = gradleNames("canBeConsumed", "canBeResolved", "create", "creating", "description",
		"existing", "extendsFrom", "get", "getAt", "getByName", "getting", "isCanBeConsumed", "isCanBeResolved",
		"isVisible", "maybeCreate", "named", "register", "registering", "visible")
	// These members reach a configuration's rules or its dependency set.
	gradleConfigurationRules = gradleNames("attributes", "clear", "dependencies", "dependencyConstraints", "exclude", "incoming",
		"remove", "removeAll", "removeIf", "retainAll")
	gradleDeclarationWords = gradleNames("as", "by", "def", "in", "instanceof", "is", "val", "var")
)

// gradleRules finds code that can change what a script's own dependency
// declarations resolve to. Lookups and rescans share one work budget.
type gradleRules struct {
	tokens []gradlelexer.ScriptToken
	ends   []int // Index after the group opened by each token.
	work   int
}

// gradleChangesResolution treats an unknown call on a configuration as a
// change. Code that only reads a configuration, such as an archive task that
// bundles the runtime classpath, does not count.
func gradleChangesResolution(tokens []gradlelexer.ScriptToken) bool {
	g := gradleRules{tokens: tokens, ends: make([]int, len(tokens)), work: 8*len(tokens) + 1024}
	var open []int
	for i := range tokens {
		switch {
		case g.is(i, "{"), g.is(i, "("), g.is(i, "["):
			open = append(open, i)
		case g.is(i, "}"), g.is(i, ")"), g.is(i, "]"):
			if len(open) == 0 {
				return true
			}
			g.ends[open[len(open)-1]] = i + 1
			open = open[:len(open)-1]
		}
	}
	if len(open) != 0 {
		return true
	}
	depth, declarations := 0, 0
	for i, t := range tokens {
		if t.Literal {
			continue
		}
		switch t.Value {
		case "{", "(", "[":
			depth++
			if depth == 1 && g.is(i, "{") && g.is(i-1, "dependencies") {
				declarations = g.ends[i]
			}
		case "}", ")", "]":
			depth--
		case "resolutionStrategy":
			if _, ok := g.strategy(i); !ok {
				return true
			}
		case "exclude":
			// An exclusion on one dependency removes only that dependency's
			// transitives. A task's file filter names no group or module, and
			// its patterns seldom come as two names without a wildcard or path.
			if i >= declarations && g.namesModule(i+1) {
				return true
			}
		case "extendsFrom":
			// Assigning the parents can detach every declared dependency.
			if g.is(i+1, "=") || g.is(i+1, "-") || g.is(i+1, "+") {
				return true
			}
		case "configurations":
			if g.container(i + 1) {
				return true
			}
		case "getConfigurations":
			if g.is(i+1, "(") && g.container(g.ends[i+1]) {
				return true
			}
		default:
			if gradleResolutionRules[t.Value] {
				return true
			}
		}
	}
	return false
}

func (g *gradleRules) is(i int, value string) bool {
	return i >= 0 && i < len(g.tokens) && !g.tokens[i].Literal && g.tokens[i].Value == value
}

func (g *gradleRules) name(i int) bool {
	return i >= 0 && i < len(g.tokens) && !g.tokens[i].Literal && gradleConfigName.MatchString(g.tokens[i].Value)
}

func (g *gradleRules) sameLine(i int) bool {
	return i > 0 && i < len(g.tokens) && g.tokens[i].Line == g.tokens[i-1].Line
}

func (g *gradleRules) charge() bool {
	g.work--
	return g.work >= 0
}

// strategy accepts settings that cannot select another module. It returns the
// index after the setting or block.
func (g *gradleRules) strategy(i int) (int, bool) {
	if g.is(i+1, ".") {
		return i + 3, g.name(i+2) && gradleStrategySettings[g.tokens[i+2].Value]
	}
	if !g.is(i+1, "{") {
		return i, false
	}
	end := g.ends[i+1]
	for j := i + 2; j < end-1; j++ {
		if !g.charge() {
			return end, false
		}
		start := j == i+2 || g.is(j-1, ";") || !g.sameLine(j)
		if start && (g.tokens[j].Literal || !gradleStrategySettings[g.tokens[j].Value]) || g.is(j, "{") {
			return end, false
		}
	}
	return end, true
}

func (g *gradleRules) namesModule(i int) bool {
	for g.is(i, "(") || g.is(i, "[") || g.is(i, "mapOf") {
		i++
	}
	if i+3 < len(g.tokens) && g.tokens[i].Literal && g.is(i+1, ",") && g.tokens[i+2].Literal && g.is(i+3, ")") {
		return !strings.ContainsAny(g.tokens[i].Value+g.tokens[i+2].Value, "*/")
	}
	if i >= len(g.tokens) || g.tokens[i].Value != "group" && g.tokens[i].Value != "module" {
		return false
	}
	return g.is(i+1, ":") || g.is(i+1, "=") || g.is(i+1, "to")
}

// container follows one expression that starts at the configuration container.
func (g *gradleRules) container(i int) bool {
	if g.is(i, "{") {
		return g.block(i+1, g.ends[i]-1)
	}
	for {
		if !g.charge() {
			return true
		}
		if g.is(i, "[") {
			i = g.ends[i]
			continue
		}
		// Spread, safe and non-null access still reach the next member.
		for g.is(i, "*") || g.is(i, "?") || g.is(i, "!") {
			i++
		}
		if !g.is(i, ".") {
			return false
		}
		i++
		if i >= len(g.tokens) {
			return false
		}
		if g.tokens[i].Literal {
			i++ // A quoted name selects a configuration.
			continue
		}
		name := g.tokens[i].Value
		i++
		switch {
		case gradleConfigurationReads[name]:
			for g.is(i, "(") || g.is(i, "{") {
				i = g.ends[i]
			}
			continue
		case name == "resolutionStrategy":
			next, ok := g.strategy(i - 1)
			if !ok {
				return true
			}
			i = next
			continue
		case gradleConfigurationRules[name], gradleResolutionRules[name]:
			return true
		}
		if g.is(i, "(") {
			if !gradleConfigurationCalls[name] {
				return true
			}
			i = g.ends[i]
		}
		if g.is(i, "{") {
			if g.block(i+1, g.ends[i]-1) {
				return true
			}
			i = g.ends[i]
			continue
		}
		// Groovy accepts arguments without parentheses.
		if g.sameLine(i) && (g.tokens[i].Literal || g.name(i)) && !gradleConfigurationCalls[name] && !gradleDeclarationWords[g.tokens[i].Value] {
			return true
		}
	}
}

// block checks a closure whose receiver is the container or a configuration.
// A bare name there declares or selects a configuration.
func (g *gradleRules) block(i, end int) bool {
	for ; i < end; i++ {
		if !g.charge() || g.is(i, "<dynamic>") {
			return true
		}
		if !g.name(i) {
			continue
		}
		name := g.tokens[i].Value
		if name == "resolutionStrategy" {
			next, ok := g.strategy(i)
			if !ok {
				return true
			}
			i = next - 1
			continue
		}
		if gradleConfigurationRules[name] || gradleResolutionRules[name] {
			return true
		}
		if gradleConfigurationCalls[name] || gradleDeclarationWords[name] || g.is(i+1, "by") {
			continue
		}
		// No other call is understood, with or without parentheses.
		if i+1 < end && (g.is(i+1, "(") || g.sameLine(i+1) && (g.tokens[i+1].Literal || g.name(i+1))) {
			return true
		}
	}
	return false
}
