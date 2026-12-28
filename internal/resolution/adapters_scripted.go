package resolution

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

var swiftLiteralPath = regexp.MustCompile(`^\s*\.package\(\s*path:\s*"([^"\\]+)"\s*\),?\s*$`)
var mixLiteralPath = regexp.MustCompile(`^\s*\{:[a-z][a-z0-9_]*,\s*path:\s*"([^"\\]+)"\s*\},?\s*$`)
var sbtLiteralPath = regexp.MustCompile(`^\s*lazy\s+val\s+[A-Za-z_][A-Za-z0-9_]*\s*=\s*RootProject\(file\("([^"\\]+)"\)\)\s*$`)

// These manifests are executable programs. Record the conventional adjacent
// inputs, but never claim a complete input set without evaluating the program.
func (a *adapterInventory) scriptedPlans(ecosystem string) []*adapterPlan {
	manifest, lock, reason := "", "", ""
	switch ecosystem {
	case "swift":
		manifest, lock, reason = "Package.swift", "Package.resolved", "swift_manifest_unevaluated"
	case "mix":
		manifest, lock, reason = "mix.exs", "mix.lock", "mix_manifest_unevaluated"
	case "sbt":
		manifest, reason = "build.sbt", "sbt_build_unevaluated"
	}
	var plans []*adapterPlan
	for _, name := range a.paths {
		if a.limited {
			break
		}
		if path.Base(name) != manifest {
			continue
		}
		// project/build.sbt belongs to the immediately enclosing sbt build.
		if ecosystem == "sbt" && path.Base(path.Dir(name)) == "project" {
			if _, ok := a.files[path.Join(path.Dir(path.Dir(name)), "build.sbt")]; ok {
				continue
			}
		}
		p := a.newPlan(ecosystem, name)
		a.add(p, name, "manifest")
		a.partial(p, reason)
		p.unit.Coverage.LocalMembership = "partial"
		a.scriptedLiteralPaths(p, name, ecosystem, manifest)
		dir := path.Dir(name)
		if lock != "" {
			a.optional(p, path.Join(dir, lock), "lockfile")
		}
		if ecosystem == "sbt" {
			prefix := path.Join(dir, "project") + "/"
			start, _ := slices.BinarySearch(a.paths, prefix)
			for _, candidate := range a.paths[start:] {
				if !strings.HasPrefix(candidate, prefix) || !a.charge() {
					break
				}
				if path.Base(candidate) == "build.properties" || strings.HasSuffix(candidate, ".sbt") || strings.HasSuffix(candidate, ".scala") {
					a.optional(p, candidate, "build-input")
				}
			}
		}
		plans = append(plans, p)
	}
	return plans
}

// Only anchored complete lines without multiline comments or string syntax are
// candidates. Evaluation remains unknown even when a literal is observed.
func (a *adapterInventory) scriptedLiteralPaths(p *adapterPlan, name, ecosystem, manifest string) {
	f := a.files[name]
	if f.Status != "complete" {
		return
	}
	text := string(f.Data)
	if strings.Contains(text, "/*") || strings.Contains(text, "*/") || strings.Contains(text, `"""`) || strings.Contains(text, "'''") || strings.Contains(text, "~S") || strings.Contains(text, "~s") {
		return
	}
	pattern := swiftLiteralPath
	if ecosystem == "mix" {
		pattern = mixLiteralPath
	}
	if ecosystem == "sbt" {
		pattern = sbtLiteralPath
	}
	for _, line := range strings.Split(text, "\n") {
		if !a.charge() {
			return
		}
		m := pattern.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		target, ok := localTarget(name, m[1], manifest)
		if !ok {
			a.external(p, name, ecosystem+"-path-dependency", "unsupported_literal_path")
			continue
		}
		a.relation(p, name, target, ecosystem+"-path-dependency")
		a.add(p, target, "dependency-input")
	}
}
