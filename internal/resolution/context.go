package resolution

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/registries"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
	"golang.org/x/mod/module"
)

var groupPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*$`)

type Rule struct {
	ID, Group, Ecosystem string
	Descendants          bool
}
type NamespaceRules struct {
	rules  []Rule
	digest string
}

// ParseNamespaces parses bounded caller-supplied literal namespace rules.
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
		eco, p, ok := strings.Cut(v, ":")
		if !ok {
			return NamespaceRules{}, fmt.Errorf("invalid namespace pattern %q", v)
		}
		suffix := ".*"
		if eco == "npm" || eco == "go" {
			suffix = "/*"
		} else if eco == "cargo" && strings.HasSuffix(p, "-*") {
			suffix = "-*"
		}
		name, wild := strings.CutSuffix(p, suffix)
		valid := false
		switch eco {
		case "maven", "gradle":
			valid = groupPattern.MatchString(name)
		case "cargo":
			valid = namespaceID.MatchString(name) && !strings.Contains(name, ".")
		case "nuget":
			valid = len(name) <= 100 && namespaceID.MatchString(name)
		case "pypi":
			valid = namespaceID.MatchString(name)
		case "npm":
			valid = npmName.MatchString(name)
			if wild {
				valid = npmScope.MatchString(name)
			}
		case "go":
			valid = module.CheckImportPath(name) == nil
		}
		if !valid {
			return NamespaceRules{}, fmt.Errorf("invalid %s namespace pattern %q", eco, v)
		}
		id := sha256.Sum256([]byte(v))
		out.rules = append(out.rules, Rule{ID: hex.EncodeToString(id[:16]), Group: normalizeNamespace(eco, name), Ecosystem: eco, Descendants: wild})
	}
	sum := sha256.Sum256([]byte("namespace-v1\x00" + strings.Join(sorted, "\x00")))
	out.digest = hex.EncodeToString(sum[:])
	return out, nil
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
			QualifyInputs(u, "context_limit")
		}
		slices.SortFunc(u.Conditions, func(a, b mapdoc.ResolutionCondition) int {
			if a.Path != b.Path {
				return strings.Compare(a.Path, b.Path)
			}
			if a.Code != b.Code {
				return strings.Compare(a.Code, b.Code)
			}
			return strings.Compare(a.Package, b.Package)
		})
		u.Conditions = slices.Compact(u.Conditions)
	}
}

// QualifyInputs withdraws the fingerprint and any dependent claims when a
// unit's local resolution inputs cannot be established completely.
func QualifyInputs(u *mapdoc.ResolutionUnit, reason string) {
	if ns := u.NamespaceEvidence; ns != nil && ns.Status == "complete" {
		ns.Status = "partial"
	}
	if m := u.MavenManagement; m != nil {
		m.Status = "partial"
		m.Reasons = unique(append(m.Reasons, "resolution_incomplete"))
	}
	u.ReasonCodes = unique(append(u.ReasonCodes, reason))
	qualifyLockfile(u, reason)
	u.Coverage.LocalInputs = "partial"
	u.Fingerprint.Status = "partial"
	u.Fingerprint.Digest = ""
}
