package resolution

import (
	"path"
	"regexp"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

var namespaceID = regexp.MustCompile(`^[A-Za-z0-9]+(?:[A-Za-z0-9_.-]*[A-Za-z0-9])?$`)
var npmName = regexp.MustCompile(`^(?:@[A-Za-z0-9][A-Za-z0-9._~-]*/)?[A-Za-z0-9][A-Za-z0-9._~-]*$`)
var npmScope = regexp.MustCompile(`^@[A-Za-z0-9][A-Za-z0-9._~-]*$`)
var pythonSep = regexp.MustCompile(`[-_.]+`)
var pythonName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*`)

func normalizeNamespace(eco, name string) string {
	switch eco {
	case "nuget":
		return strings.ToLower(name)
	case "cargo":
		return strings.ReplaceAll(name, "_", "-")
	case "pypi":
		return pythonSep.ReplaceAllString(strings.ToLower(name), "-")
	}
	return name
}
func namespaceFamily(eco string) string {
	switch eco {
	case "npm", "pnpm", "yarn", "bun":
		return "npm"
	case "python":
		return "pypi"
	}
	return eco
}
func (r Rule) matchesNormalized(name string) bool {
	if !r.Descendants {
		return name == r.Group
	}
	switch r.Ecosystem {
	case "maven", "gradle", "nuget":
		return strings.HasPrefix(name, r.Group+".")
	case "npm", "go":
		return strings.HasPrefix(name, r.Group+"/")
	default:
		return strings.HasPrefix(name, r.Group+"-")
	}
}

// applyDeclarations initializes every unit before shared input inspection.
func (rules NamespaceRules) applyDeclarations(report *mapdoc.ResolutionReport, decl *declarations.Report) {
	if report == nil || len(rules.rules) == 0 {
		return
	}
	projects := map[string]declarations.Project{}
	diagnostics := map[string]bool{}
	if decl != nil {
		for _, p := range decl.Projects {
			projects[p.ID] = p
		}
		for _, d := range decl.Diagnostics {
			diagnostics[d.Path] = true
		}
	}
	budget, textBudget := 100000, declarations.MaxOutputBytes
	for i := range report.Units {
		u := &report.Units[i]
		family := namespaceFamily(u.Ecosystem)
		ns := &mapdoc.NamespaceEvidence{RulesSHA256: rules.digest, Status: "complete", Matches: []mapdoc.NamespaceMatch{}}
		u.NamespaceEvidence = ns
		if !rules.Has(family) {
			ns.Status = "unsupported"
			continue
		}
		isolated := report.RuleSet == RuleSet && resolutionrules.Supported(report.Version, report.RuleSet, u.Ecosystem, u.AdapterVersion)
		if (!report.InventoryComplete && !isolated) || u.Coverage.LocalInputs != "complete" || u.Coverage.LocalMembership != "complete" || decl != nil && decl.Coverage.OmittedDiagnostics > 0 {
			ns.Status = "partial"
		}
		// The declaration projection combines PackageReference and PackageVersion.
		// Read NuGet items from their selected XML in ApplyFiles to retain each role.
		if family == "nuget" {
			continue
		}
		seen := map[mapdoc.NamespaceMatch]bool{}
		add := func(manifest, kind, value, name string, uncertain bool) {
			if budget <= 0 {
				ns.Status = "partial"
				return
			}
			budget--
			if uncertain || name == "" {
				ns.Status = "partial"
				return
			}
			name = normalizeNamespace(family, name)
			for _, rule := range rules.rules {
				if rule.Ecosystem != family || !rule.matchesNormalized(name) {
					continue
				}
				m := mapdoc.NamespaceMatch{RuleID: rule.ID, Manifest: manifest, Kind: kind, Coordinate: value}
				if seen[m] {
					continue
				}
				cost := len(m.RuleID) + len(m.Manifest) + len(m.Kind) + len(m.Coordinate)
				if len(ns.Matches) >= 1024 || budget <= 0 || cost > textBudget {
					ns.Status = "partial"
					return
				}
				seen[m] = true
				ns.Matches = append(ns.Matches, m)
				budget--
				textBudget -= cost
			}
		}
		inputs := make(map[string]bool, len(u.Inputs))
		for _, in := range u.Inputs {
			inputs[in.Path] = true
		}
		for _, in := range u.Inputs {
			if family == "pypi" {
				// Requirements and constraints share an input role. The file pass
				// follows only dependency includes and keeps their source paths.
				if text, _ := resolutionrules.RequirementsPath(in.Path); text {
					continue
				}
				if path.Base(in.Path) == "setup.cfg" || path.Base(in.Path) == "setup.py" {
					ns.Status = "partial"
				}
			}
			if budget <= 0 {
				ns.Status = "partial"
				break
			}
			p, ok := projects[in.Path]
			if !ok {
				if namespaceDeclarationInput(family, in.Path) {
					ns.Status = "partial"
				}
				continue
			}
			if diagnostics[in.Path] {
				ns.Status = "partial"
			}
			if in.Status != "complete" {
				ns.Status = "partial"
				continue
			}
			for _, d := range p.Requirements {
				if budget <= 0 {
					ns.Status = "partial"
					break
				}
				budget--
				name := ""
				selected := true
				uncertain := false
				switch family {
				case "maven":
					switch d.Kind {
					case "maven-parent", "maven-dependency", "maven-managed-dependency", "maven-bom-import":
						var rest string
						var found bool
						name, rest, found = strings.Cut(d.Value, ":")
						uncertain = !found || d.MavenGroupUncertain || strings.Count(rest, ":") > 1 || !groupPattern.MatchString(name)
					default:
						selected = false
					}
				case "pypi":
					if d.Kind == "python-dynamic-field" && (d.Value == "dependencies" || d.Value == "optional-dependencies") {
						ns.Status = "partial"
					}
					if d.Kind == "python-dependency" || d.Kind == "python-build-requirement" {
						name = pythonName.FindString(d.Value)
						uncertain = name == ""
					} else {
						selected = false
					}
				case "cargo":
					if d.Kind == "cargo-dependency" || d.Kind == "cargo-workspace-dependency" {
						name, _, _ = strings.Cut(d.Value, " ")
						if _, renamed, ok := strings.Cut(d.Value, " (package="); ok {
							name, _, _ = strings.Cut(renamed, ")")
						}
						uncertain = d.State == "unresolved" || !namespaceID.MatchString(name)
					} else {
						selected = false
					}
				default:
					selected = false
				}
				if selected {
					manifest := in.Path
					if d.Evidence != "" && !inputs[d.Evidence] {
						ns.Status = "partial"
						continue
					}
					if inputs[d.Evidence] {
						manifest = d.Evidence
					}
					add(manifest, d.Kind, d.Value, name, uncertain)
				}
			}
			for _, d := range p.References {
				if budget <= 0 {
					ns.Status = "partial"
					break
				}
				budget--
				name := ""
				selected := false
				switch family {
				case "npm":
					if d.Kind == "npm-dependency" || d.Kind == "npm-local-dependency" || d.Kind == "npm-workspace-dependency" {
						// Unknown resolution does not erase a literal dependency key.
						if d.State == "unresolved" {
							ns.Status = "partial"
						}
						if d.NPMAlias {
							ns.Status = "partial"
							continue
						}
						selected = true
						name, _, _ = strings.Cut(d.Value, " ")
						if strings.HasPrefix(name, "@") {
							if j := strings.Index(name[1:], "@"); j >= 0 {
								name = name[:j+1]
							}
						} else if j := strings.IndexAny(name, "@ "); j >= 0 {
							name = name[:j]
						}
					}
				case "go":
					switch d.Kind {
					case "go-require":
						selected = true
						name, _, _ = strings.Cut(d.Value, "@")
					case "go-remote-replacement":
						selected = true
						_, target, _ := strings.Cut(d.Value, " => ")
						name, _, _ = strings.Cut(target, "@")
					}
				}
				if selected {
					add(in.Path, d.Kind, d.Value, name, name == "")
				}
			}
			if family == "go" {
				for _, tool := range p.Interfaces {
					if budget <= 0 {
						ns.Status = "partial"
						break
					}
					budget--
					if tool.Kind == "tool" {
						add(in.Path, tool.Kind, tool.Name, tool.Name, tool.State != "declared")
					}
				}
			}
		}
		if family == "gradle" {
			for _, d := range u.GradleDependencies {
				if strings.HasPrefix(d.Value, "libs.") && d.State == "declared" {
					continue
				}
				group, _, ok := strings.Cut(d.Value, ":")
				add(d.Evidence, "gradle-"+d.Kind, d.Value, group, !ok || !groupPattern.MatchString(group))
			}
			for _, c := range u.Conditions {
				if strings.HasPrefix(c.Code, "gradle_") && c.State != "observed" {
					ns.Status = "partial"
				}
			}
		}
	}
}

func namespaceDeclarationInput(family, name string) bool {
	b := path.Base(name)
	switch family {
	case "maven":
		return true
	case "npm":
		return b == "package.json"
	case "go":
		return b == "go.mod" || b == "go.work"
	case "pypi":
		return b == "pyproject.toml" || b == "Pipfile" || b == "setup.cfg" || b == "setup.py"
	case "cargo":
		return b == "Cargo.toml"
	}
	return false
}
