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
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	var out NamespaceRules
	for _, v := range sorted {
		prefix, ok := strings.CutPrefix(v, "maven:")
		group, wild := strings.CutSuffix(prefix, ".*")
		if !ok || len(v) > 256 || !groupPattern.MatchString(group) {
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
	budget := 100000
	for i := range r.Units {
		u := &r.Units[i]
		ns := &mapdoc.NamespaceEvidence{RulesSHA256: rules.digest, Status: "complete", Matches: []mapdoc.NamespaceMatch{}}
		u.NamespaceEvidence = ns
		if u.Ecosystem != "maven" {
			ns.Status = "unsupported"
			continue
		}
		if u.Coverage.LocalInputs != "complete" {
			ns.Status = "partial"
		}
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
				group, _, found := strings.Cut(d.Value, ":")
				if !found || !groupPattern.MatchString(group) {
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
					if len(ns.Matches) >= 1024 || budget <= 0 {
						ns.Status = "partial"
						break
					}
					ns.Matches = append(ns.Matches, mapdoc.NamespaceMatch{RuleID: rule.ID, Manifest: manifest, Kind: d.Kind, Coordinate: d.Value})
					budget--
				}
			}
		}
	}
}

var markerNames = map[string]string{"mvnw": "maven_wrapper", "mvnw.cmd": "maven_wrapper", ".mvn/maven.config": "maven_config", ".mvn/extensions.xml": "maven_extensions", ".mvn/wrapper/maven-wrapper.properties": "maven_wrapper_properties"}

func Marker(name string) bool {
	for rel := range markerNames {
		if name == rel || strings.HasSuffix(name, "/"+rel) {
			return true
		}
	}
	return false
}

// Annotate associates only observed paths. Marker files describe presence,
// without interpreting wrapper URLs, command arguments or host settings.
func Annotate(r *mapdoc.ResolutionReport, codes map[string][]string, decl *declarations.Report, registry *registries.Report) {
	if r == nil {
		return
	}
	sources := map[string][]mapdoc.PackageSource{}
	if registry != nil {
		for _, c := range registry.Configurations {
			for _, d := range c.Declarations {
				if d.Endpoint == nil {
					continue
				}
				sources[c.Path] = append(sources[c.Path], mapdoc.PackageSource{Path: c.Path, Section: d.Section, Origin: d.Endpoint.Origin, Status: d.Endpoint.Status})
			}
		}
	}
	if codes == nil {
		codes = map[string][]string{}
	}
	if decl != nil {
		for _, p := range decl.Projects {
			if p.Kind == "maven" {
				for _, d := range p.Requirements {
					if d.State == "unresolved" && strings.Contains(d.Value, "${") {
						codes[p.ID] = append(codes[p.ID], "maven_unresolved_property")
						break
					}
				}
			}
		}
	}
	budget := 65536
	for i := range r.Units {
		u := &r.Units[i]
		add := func(name, code string) {
			if budget == 0 {
				return
			}
			budget--
			u.Conditions = append(u.Conditions, mapdoc.ResolutionCondition{Path: name, Code: code})
		}
		for _, input := range u.Inputs {
			for _, code := range codes[input.Path] {
				add(input.Path, code)
			}
			for _, source := range sources[input.Path] {
				if budget == 0 {
					break
				}
				budget--
				u.PackageSources = append(u.PackageSources, source)
			}
		}
		if u.Ecosystem == "maven" {
			for _, rel := range []string{"mvnw", "mvnw.cmd", ".mvn/maven.config", ".mvn/extensions.xml", ".mvn/wrapper/maven-wrapper.properties"} {
				code := markerNames[rel]
				name := path.Join(u.Root, rel)
				if _, ok := codes[name]; ok {
					add(name, code)
				}
			}
		}
		if budget == 0 {
			u.ReasonCodes = unique(append(u.ReasonCodes, "context_limit"))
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
