package resolution

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/internal/declarations"
	"github.com/war-and-code/dircue/internal/registries"
	"github.com/war-and-code/dircue/internal/resolutionrules"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

var groupPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*$`)

type Rule struct {
	ID, Group   string
	Descendants bool
}
type NamespaceRules struct {
	rules  []Rule
	digest string
}

// ParseNamespaces accepts repeatable maven:org.example.* expressions. Only
// the final whole segment can be a wildcard, which excludes the bare prefix.
func ParseNamespaces(values []string) (NamespaceRules, error) {
	if len(values) == 0 {
		return NamespaceRules{}, nil
	}
	if len(values) > 64 {
		return NamespaceRules{}, fmt.Errorf("at most 64 namespace rules are supported")
	}
	for _, v := range values {
		if len(v) > 256 {
			return NamespaceRules{}, fmt.Errorf("namespace patterns may contain at most 256 bytes")
		}
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	var out NamespaceRules
	for _, v := range sorted {
		prefix, ok := strings.CutPrefix(v, "maven:")
		group, wild := strings.CutSuffix(prefix, ".*")
		if !ok || !groupPattern.MatchString(group) {
			return NamespaceRules{}, fmt.Errorf("expected a Maven namespace such as maven:org.example.*")
		}
		id := sha256.Sum256([]byte(v))
		out.rules = append(out.rules, Rule{ID: hex.EncodeToString(id[:16]), Group: group, Descendants: wild})
	}
	sum := sha256.Sum256([]byte("namespace-v1\x00" + strings.Join(sorted, "\x00")))
	out.digest = hex.EncodeToString(sum[:])
	return out, nil
}

func (rules NamespaceRules) Apply(r *mapdoc.ResolutionReport, decl *declarations.Report) {
	if r == nil || len(rules.rules) == 0 {
		return
	}
	byID := map[string][]declarations.Requirement{}
	if decl != nil {
		for _, p := range decl.Projects {
			if p.Kind == "maven" {
				byID[p.ID] = p.Requirements
			}
		}
	}
	budget, textBudget := 100000, declarations.MaxOutputBytes
	for i := range r.Units {
		u := &r.Units[i]
		ns := &mapdoc.NamespaceEvidence{RulesSHA256: rules.digest, Status: "complete", Matches: []mapdoc.NamespaceMatch{}}
		u.NamespaceEvidence = ns
		if u.Ecosystem != "maven" {
			ns.Status = "unsupported"
			continue
		}
		// Current adapters qualify affected units when their own inventory
		// is truncated. A different family's limit cannot hide Maven inputs.
		isolated := r.RuleSet == RuleSet && resolutionrules.Supported(r.Version, r.RuleSet, u.Ecosystem, u.AdapterVersion)
		if !r.InventoryComplete && !isolated || u.Coverage.LocalInputs != "complete" || u.Coverage.LocalMembership != "complete" {
			ns.Status = "partial"
		}
		seen := make(map[mapdoc.NamespaceMatch]bool)
		for _, input := range u.Inputs {
			manifest := input.Path
			if _, ok := byID[manifest]; !ok || input.Status != "complete" {
				ns.Status = "partial"
				continue
			}
			for _, d := range byID[manifest] {
				if budget <= 0 {
					ns.Status = "partial"
					break
				}
				budget--
				switch d.Kind {
				case "maven-parent", "maven-dependency", "maven-managed-dependency", "maven-bom-import":
				default:
					continue
				}
				group, rest, found := strings.Cut(d.Value, ":")
				if !found || d.MavenGroupUncertain || strings.Count(rest, ":") > 1 || !groupPattern.MatchString(group) {
					ns.Status = "partial"
					continue
				}
				for _, rule := range rules.rules {
					matches := group == rule.Group
					if rule.Descendants {
						matches = strings.HasPrefix(group, rule.Group+".")
					}
					if !matches {
						continue
					}
					match := mapdoc.NamespaceMatch{RuleID: rule.ID, Manifest: manifest, Kind: d.Kind, Coordinate: d.Value}
					if seen[match] {
						continue
					}
					cost := len(rule.ID) + len(manifest) + len(d.Kind) + len(d.Value)
					if len(ns.Matches) >= 1024 || budget <= 0 || cost > textBudget {
						ns.Status = "partial"
						break
					}
					seen[match] = true
					ns.Matches = append(ns.Matches, match)
					textBudget -= cost
					budget--
				}
			}
		}
	}
}

// markerScope associates selected files with a directory, without inspecting
// wrapper distributions, command arguments or host configuration.
func markerScope(name string) (string, string) {
	base := path.Base(name)
	switch base {
	case "mvnw", "mvnw.cmd":
		return path.Dir(name), "maven_wrapper"
	case "maven-wrapper.properties":
		dir := path.Dir(name)
		if path.Base(dir) == "wrapper" && path.Base(path.Dir(dir)) == ".mvn" {
			return path.Dir(path.Dir(dir)), "maven_wrapper_properties"
		}
	case "settings.xml":
		dir := path.Dir(name)
		if path.Base(dir) == ".mvn" {
			dir = path.Dir(dir)
		}
		return dir, "maven_settings"
	case "maven.config", "jvm.config", "extensions.xml":
		dir := path.Dir(name)
		if path.Base(dir) == ".mvn" {
			code := "maven_config"
			if base == "jvm.config" {
				code = "maven_jvm_config"
			} else if base == "extensions.xml" {
				code = "maven_extensions"
			}
			return path.Dir(dir), code
		}
	}
	return "", ""
}

func Marker(name string) bool {
	_, code := markerScope(name)
	return code != "" && !declarations.InstalledNPM(name)
}

func condition(name, code string) mapdoc.ResolutionCondition {
	state := "observed"
	switch {
	case code == "maven_unresolved_property", code == "maven_plugin_extensions_unresolved",
		code == "gradle_dependency_unresolved", code == "gradle_catalog_alias_unresolved", code == "gradle_build_syntax_unsupported":
		state = "unresolved"
	case strings.HasPrefix(code, "maven_activation_"), code == "maven_profile", code == "maven_version_range",
		code == "gradle_build_logic_unresolved":
		state = "unevaluated"
	}
	return mapdoc.ResolutionCondition{Path: name, Code: code, State: state}
}

// Annotate attaches selected evidence to every consumer, including those using
// a shared parent or BOM. Markers in unrelated sibling trees remain separate.
func Annotate(r *mapdoc.ResolutionReport, codes map[string][]string, markerLimit bool, decl *declarations.Report, registry *registries.Report) {
	if r == nil {
		return
	}
	sources := map[string][]mapdoc.PackageSource{}
	registryComplete := map[string]bool{}
	if registry != nil {
		for _, c := range registry.Configurations {
			registryComplete[c.Path] = c.SyntaxStatus == "complete" && c.DeclarationCountComplete && c.OmittedDeclarations == 0
			for _, d := range c.Declarations {
				if d.Endpoint != nil {
					sources[c.Path] = append(sources[c.Path], mapdoc.PackageSource{Path: c.Path, Section: d.Section, Origin: d.Endpoint.Origin, Status: d.Endpoint.Status})
				}
			}
		}
	}
	markers := make(map[string][]mapdoc.ResolutionCondition)
	for name := range codes {
		if dir, code := markerScope(name); code != "" {
			markers[dir] = append(markers[dir], condition(name, code))
		}
	}
	for _, group := range markers {
		slices.SortFunc(group, func(a, b mapdoc.ResolutionCondition) int { return strings.Compare(a.Path, b.Path) })
	}
	if codes == nil {
		codes = make(map[string][]string)
	}
	if decl != nil {
		for _, p := range decl.Projects {
			if len(p.MavenConditions) > 0 {
				codes[p.ID] = p.MavenConditions
			}
		}
	}
	budget, textBudget := 65536, declarations.MaxOutputBytes
	for i := range r.Units {
		u := &r.Units[i]
		limited := u.Ecosystem == "maven" && markerLimit
		take := func(cost int) bool {
			if budget == 0 || cost > textBudget {
				limited = true
				return false
			}
			budget--
			textBudget -= cost
			return true
		}
		addSources := func(name string) {
			if registry != nil && u.Ecosystem == "maven" && (!registry.Coverage.EnumerationComplete || !registryComplete[name]) {
				if take(len(name) + len("registry_evidence_incomplete")) {
					u.Conditions = append(u.Conditions, mapdoc.ResolutionCondition{Path: name, Code: "registry_evidence_incomplete", State: "unresolved"})
				}
			}
			for _, source := range sources[name] {
				if !take(len(source.Path) + len(source.Section) + len(source.Origin) + len(source.Status)) {
					break
				}
				u.PackageSources = append(u.PackageSources, source)
			}
		}
		visited := make(map[string]bool)
		for _, input := range u.Inputs {
			for _, code := range codes[input.Path] {
				if !take(len(input.Path) + len(code)) {
					break
				}
				u.Conditions = append(u.Conditions, condition(input.Path, code))
			}
			if u.Ecosystem != "maven" || path.Base(input.Path) == "pom.xml" {
				addSources(input.Path)
			}
			if u.Ecosystem != "maven" || len(markers) == 0 {
				continue
			}
			for dir := path.Dir(input.Path); !visited[dir]; dir = path.Dir(dir) {
				visited[dir] = true
				for _, marker := range markers[dir] {
					if !take(len(marker.Path) + len(marker.Code)) {
						break
					}
					u.Conditions = append(u.Conditions, marker)
					if marker.Code == "maven_settings" {
						addSources(marker.Path)
					}
				}
			}
		}
		if limited {
			u.ReasonCodes = unique(append(u.ReasonCodes, "context_limit"))
			u.Coverage.LocalInputs = "partial"
			u.Fingerprint.Status = "partial"
			u.Fingerprint.Digest = ""
		}
		slices.SortFunc(u.Conditions, func(a, b mapdoc.ResolutionCondition) int {
			if a.Path != b.Path {
				return strings.Compare(a.Path, b.Path)
			}
			return strings.Compare(a.Code, b.Code)
		})
		u.Conditions = slices.Compact(u.Conditions)
	}
}
