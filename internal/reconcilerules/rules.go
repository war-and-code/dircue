// Package reconcilerules interprets saved direct declarations without opening
// source paths, evaluating expressions, or inferring a restored dependency graph.
package reconcilerules

import (
	"cmp"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/manifestfacts"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// Direct is a source declaration. Reason qualifies its static interpretation;
// even an unqualified declaration establishes neither package presence nor a
// direct edge in a separately supplied report.
//
// AbsenceReason qualifies only a missing package. It records an unknown that
// observing the package makes irrelevant, such as an inherited scope.
type Direct struct {
	Member, RuleSet, Ecosystem, Key, Coordinate, Version, VersionSource, Scope, Reason string
	AbsenceReason                                                                      string
	Frameworks, Runtimes                                                               []string
	nuget                                                                              *nugetEvidence
}

type Index struct {
	projects             map[string]declarations.Project
	files                map[string]manifestfacts.File
	diagnostics          map[string]bool
	duplicates           map[string]bool
	units                []mapdoc.ResolutionUnit
	mavenLiteral         map[string]bool // Built once, when a unit first needs it.
	unavailable, partial bool
}

// New indexes bounded saved observations. Duplicate project/file identities are
// retained as uncertainty, never resolved by input order.
func New(r *declarations.Report, facts *manifestfacts.Report, units []mapdoc.ResolutionUnit) *Index {
	x := &Index{units: units, projects: map[string]declarations.Project{}, files: map[string]manifestfacts.File{}, diagnostics: map[string]bool{}, duplicates: map[string]bool{}}
	if r == nil || r.ProviderVersion != declarations.ProviderVersion || len(r.Projects) > declarations.MaxDocuments || len(r.Diagnostics) > declarations.MaxTotalObservations {
		x.unavailable = true
		return x
	}
	count := 0
	for _, p := range r.Projects {
		count += len(p.Requirements) + len(p.References)
		if count > declarations.MaxTotalObservations {
			x.unavailable = true
			return x
		}
	}
	x.partial = r.Coverage.OmittedFiles > 0 || r.Coverage.OmittedDiagnostics > 0
	for _, d := range r.Diagnostics {
		switch d.Code {
		case "unsupported-package-manager-semantics", "unsupported-npm-field":
			// Neither drops a declaration. The resolution unit records which
			// packages an override names.
		default:
			x.diagnostics[d.Path] = true
		}
	}
	for _, p := range r.Projects {
		if _, ok := x.projects[p.ID]; ok {
			x.duplicates[p.ID] = true
		}
		x.projects[p.ID] = p
	}
	if facts != nil && facts.Version == manifestfacts.Version && len(facts.Files) <= manifestfacts.MaxFiles {
		x.partial = x.partial || facts.Truncated
		for _, f := range facts.Files {
			if _, ok := x.files[f.Path]; ok {
				x.files[f.Path] = manifestfacts.File{Path: f.Path, Status: "ambiguous"}
			} else {
				x.files[f.Path] = f
			}
		}
	}
	return x
}

func charge(remaining *int) bool {
	if remaining == nil || *remaining <= 0 {
		return false
	}
	*remaining -= 1
	return true
}

// ForUnit returns literal and qualified declarations independently of any report.
// Every visited input, requirement, reference, link and catalog entry consumes
// shared work. Exhaustion is explicit and never represents an empty population.
func (x *Index) ForUnit(u *mapdoc.ResolutionUnit, remaining *int) ([]Direct, []string) {
	out, reasons := []Direct{}, []string{}
	if x == nil || x.unavailable {
		return out, []string{"missing_declaration_observation"}
	}
	if u == nil {
		return out, []string{"missing_unit_observation"}
	}
	if !supported(u.Ecosystem) {
		return out, []string{"unsupported_ecosystem"}
	}
	if x.partial {
		reasons = append(reasons, "declaration_retention_incomplete")
	}
	if x.diagnostics["."] || slices.ContainsFunc(u.ReasonCodes, unreadDeclarations) || slices.ContainsFunc(u.ExternalReferences, externalParent) {
		reasons = append(reasons, UnseenDeclarations)
	}
	inputs := map[string]mapdoc.ResolutionInput{}
	replacement := false
	var legacy, shared []string
	centralInput := false
	for _, in := range u.Inputs {
		if !charge(remaining) {
			return finish(out, append(reasons, "declaration_work_limit"))
		}
		if _, exists := inputs[in.Path]; exists {
			reasons = append(reasons, "ambiguous_unit_inputs")
		}
		inputs[in.Path] = in
		if x.diagnostics[in.Path] {
			// A dropped declaration leaves no row to carry its qualification.
			reasons = append(reasons, UnseenDeclarations)
		}
		if slices.Contains(in.Roles, "legacy-packages") {
			legacy = append(legacy, in.Path)
		}
		if u.Ecosystem == "nuget" && slices.Contains(in.Roles, "manifest-or-import") {
			if sharedBuildInput(in.Path) {
				shared = append(shared, in.Path)
			} else if _, read := x.projects[in.Path]; !read && !strings.EqualFold(path.Base(in.Path), "Directory.Packages.props") {
				// An imported file can add references, and none are read here.
				reasons = append(reasons, "inherited_declarations_unreconciled")
			}
			if strings.EqualFold(path.Base(in.Path), "Directory.Packages.props") {
				centralInput = true
			}
		}
		if u.Ecosystem == "go" {
			if p, ok := x.projects[in.Path]; ok {
				for _, r := range p.References {
					if !charge(remaining) {
						return finish(out, append(reasons, "declaration_work_limit"))
					}
					if r.Kind == "go-local-replacement" || r.Kind == "go-remote-replacement" {
						replacement = true
					}
				}
			}
		}
	}
	links := map[string]*nugetEvidence{}
	if u.Ecosystem == "nuget" && u.NuGetLinks != nil && u.NuGetLinks.RuleSet == mapdoc.NuGetLinksRuleSet {
		// The NuGet adapter marks shared PackageReference items in central
		// props as unmodeled, including when no member references exist.
		// Missing lock evidence alone does not imply shared declarations.
		uncertainCentral := len(u.NuGetLinks.Links) == 0
		for _, l := range u.NuGetLinks.Links {
			if !charge(remaining) {
				return finish(out, append(reasons, "declaration_work_limit"))
			}
			uncertainCentral = uncertainCentral || l.Reason == "unmodeled_input"
			key := l.Project + "\x00" + strings.ToLower(l.PackageID)
			e := links[key]
			if e == nil {
				e = &nugetEvidence{reference: l.ReferenceVersion, central: l.CentralVersion, source: l.CentralPath}
				links[key] = e
			}
			e.observe(l)
		}
		if centralInput && uncertainCentral && u.NuGetLinks.Status == "partial" {
			reasons = append(reasons, "inherited_declarations_unreconciled")
		}
	}
	conditions, ok := x.versionConditions(u, remaining)
	if !ok {
		return finish(out, append(reasons, "declaration_work_limit"))
	}
	add := func(d Direct, p declarations.Project) {
		if d.Ecosystem == "" {
			return
		}
		if len(d.Member) > 4096 || len(d.VersionSource) > 4096 {
			reasons = append(reasons, "declaration_value_limit")
			return
		}
		for _, field := range []*string{&d.Key, &d.Coordinate, &d.Version, &d.Scope} {
			if !safe(*field) {
				*field = ""
				d.Reason = first(d.Reason, "unresolved_declaration_identity")
			}
		}
		if x.duplicates[p.ID] {
			d.Reason = "ambiguous_manifest_declarations"
		}
		if in, ok := inputs[p.ID]; !ok || in.Status != "complete" {
			d.Reason = "incomplete_manifest_input"
		}
		d.Reason = first(d.Reason, conditions.reason(p.ID, d.Key, u.Root))
		if x.diagnostics[p.ID] || x.diagnostics["."] {
			d.Reason = first(d.Reason, "incomplete_static_declarations")
		}
		if d.Ecosystem == "golang" && replacement {
			d.Reason = first(d.Reason, "go_replacement_unevaluated")
		}
		out = append(out, d)
	}
	var inheritance mavenInheritance
	if u.Ecosystem == "maven" {
		if conditions.mavenProperties && x.mavenLiteral == nil {
			literal, ok := literalMaven(x.units, remaining)
			if !ok {
				return finish(out, append(reasons, "declaration_work_limit"))
			}
			x.mavenLiteral = literal
		}
		inheritance, ok = inheritanceIndex(u, remaining)
		if !ok {
			return finish(out, append(reasons, "declaration_work_limit"))
		}
	}
	members := slices.Clone(u.Members)
	slices.Sort(members)
	for _, member := range members {
		if !charge(remaining) {
			reasons = append(reasons, "declaration_work_limit")
			break
		}
		p, exists := x.projects[member]
		if !exists && u.Ecosystem != "gradle" {
			reasons = append(reasons, "missing_manifest_declarations")
			continue
		}
		if u.Ecosystem == "gradle" {
			continue
		}
		fs, rs, contextReason := []string{}, []string{}, ""
		contextLimited := false
		contextRequirements := p.Requirements
		if u.Ecosystem != "nuget" {
			contextRequirements = nil
		}
		for _, req := range contextRequirements {
			if !charge(remaining) {
				return finish(out, append(reasons, "declaration_work_limit"))
			}
			if req.Kind == "target-framework" || req.Kind == "runtime-identifier" {
				if req.State != "declared" || req.Condition != "" || !atom(req.Value) || len(req.Value) > 128 {
					contextReason = "unresolved_target_context"
					continue
				}
				if contextLimited {
					continue
				}
				if req.Kind == "target-framework" {
					if len(fs) >= 1024 {
						contextLimited = true
					} else {
						fs = append(fs, req.Value)
					}
				} else {
					if len(rs) >= 1024 {
						contextLimited = true
					} else {
						rs = append(rs, req.Value)
					}
				}
				if contextLimited {
					fs, rs = nil, nil
					contextReason = "target_context_limit"
				}
			}
		}
		slices.Sort(fs)
		fs = slices.Compact(fs)
		slices.Sort(rs)
		rs = slices.Compact(rs)
		var reqs []declarations.Requirement
		var scopes mavenScopes
		if u.Ecosystem == "maven" {
			var ok bool
			reqs, scopes, ok = x.mavenRequirements(member, inheritance, inputs, remaining)
			if !ok {
				return finish(out, append(reasons, "declaration_work_limit"))
			}
		} else {
			reqs = slices.Clone(p.Requirements)
		}
		for _, ref := range p.References {
			if !charge(remaining) {
				return finish(out, append(reasons, "declaration_work_limit"))
			}
			reqs = append(reqs, declarations.Requirement{Kind: ref.Kind, Value: ref.Value, State: ref.State, Condition: ref.Condition, Evidence: ref.Evidence})
		}
		optional := map[string]string{}
		for _, req := range reqs {
			if !charge(remaining) {
				return finish(out, append(reasons, "declaration_work_limit"))
			}
			switch {
			case req.Kind == "npm-dependency" && req.Condition == "optionalDependencies":
				if d, _ := parse(member, req); d.Key != "" {
					optional[d.Key] = req.Value
				}
			case req.Kind == "python-tool-dependencies",
				req.Kind == "python-dynamic-field" && (req.Value == "dependencies" || req.Value == "optional-dependencies"):
				// Another tool supplies these. No row can represent them.
				reasons = append(reasons, UnseenDeclarations)
			}
		}
		for _, req := range reqs {
			if !charge(remaining) {
				return finish(out, append(reasons, "declaration_work_limit"))
			}
			if len(out) >= declarations.MaxTotalObservations {
				return finish(out, append(reasons, "declaration_retention_incomplete"))
			}
			d, relevant := parse(member, req)
			if !relevant {
				continue
			}
			if d.Ecosystem != packageEcosystem(u.Ecosystem) {
				reasons = append(reasons, "incompatible_declaration_ecosystem")
				continue
			}
			d.RuleSet = ruleSet(u.Ecosystem)
			if value, ok := optional[d.Key]; ok && d.Scope == "dependencies" {
				// npm lets an optional entry replace a regular one.
				if value == req.Value {
					d.AbsenceReason = "optional_or_peer_dependency"
				} else {
					d.Reason = first(d.Reason, "optional_or_peer_dependency")
				}
			}
			if u.Ecosystem == "maven" {
				scopes.apply(&d, req)
				if conditions.mavenProperties && !x.mavenLiteral[req.Evidence+"\x00"+d.Key] {
					d.Reason = first(d.Reason, "maven_config_uninspected")
				}
				if req.Evidence != member {
					// A value expanded in the parent can be overridden by the
					// child. The saved display value alone cannot prove a pin.
					f := x.files[req.Evidence]
					if f.Unmodeled || f.Status != "complete" || f.SHA256 != inputs[req.Evidence].SHA256 || f.RemainderSHA256 == "" || x.diagnostics[req.Evidence] || x.duplicates[req.Evidence] {
						d.Reason = first(d.Reason, "inherited_declarations_unreconciled")
						reasons = append(reasons, "inherited_declarations_unreconciled")
					}
				}
			}
			if u.Ecosystem == "nuget" {
				referenceVersion := d.Version
				observed := links[member+"\x00"+d.Key]
				if d.Version == "" {
					if version := observed.centralVersion(inputs); version != "" {
						copyReq := req
						copyReq.Value = d.Coordinate + "@" + version
						d, _ = parse(member, copyReq)
						d.RuleSet = ruleSet(u.Ecosystem)
						d.VersionSource = observed.source
					}
				}
				d.nuget = observed
				d.Frameworks, d.Runtimes = fs, rs
				d.Reason = first(d.Reason, contextReason)
				in, f := inputs[member], x.files[member]
				if f.Status != "complete" || f.SHA256 != in.SHA256 || f.RemainderSHA256 == "" || f.Unmodeled || observed == nil || observed.uncertain || observed.reference != referenceVersion {
					d.Reason = first(d.Reason, "nuget_metadata_or_static_semantics_unavailable")
				}
			}
			add(d, p)
		}
	}
	if u.Ecosystem == "gradle" {
		catalog := path.Join(u.Root, "gradle/libs.versions.toml")
		f, in := x.files[catalog], inputs[catalog]
		entries, ambiguous := map[string]manifestfacts.CatalogEntry{}, map[string]bool{}
		if len(f.CatalogEntries) <= manifestfacts.MaxCatalogEntries && f.Status == "complete" && in.Status == "complete" && f.SHA256 == in.SHA256 {
			for _, e := range f.CatalogEntries {
				if !charge(remaining) {
					return finish(out, append(reasons, "declaration_work_limit"))
				}
				if !manifestfacts.ValidCatalogEntry(e) {
					continue
				}
				if _, ok := entries[e.Alias]; ok {
					ambiguous[e.Alias] = true
				}
				entries[e.Alias] = e
			}
		}
		for _, g := range u.GradleDependencies {
			if !charge(remaining) {
				return finish(out, append(reasons, "declaration_work_limit"))
			}
			d := Direct{Member: g.Evidence, RuleSet: ruleSet("gradle"), Ecosystem: "maven", Scope: g.Configuration, VersionSource: g.Evidence}
			value := g.Value
			if strings.HasPrefix(value, "libs.") {
				e, ok := entries[strings.TrimPrefix(value, "libs.")]
				if ok && !ambiguous[e.Alias] && f.CatalogStatus == "complete" {
					value = e.Module + ":" + e.Version
					d.VersionSource = catalog
				} else {
					d.Reason = "missing_or_ambiguous_default_catalog"
					value = ""
				}
			}
			parts := strings.Split(value, ":")
			if len(parts) == 3 && atom(parts[0]) && atom(parts[1]) {
				d.Key = parts[0] + ":" + parts[1]
				d.Coordinate = d.Key
				d.Version = parts[2]
			} else {
				d.Reason = first(d.Reason, "unresolved_declaration_identity")
			}
			if !exact(d.Version) {
				d.Reason = first(d.Reason, "unresolved_declaration_version")
			}
			if g.Kind != "dependency" {
				d.Reason = "gradle_platform_or_constraint_not_direct"
			}
			if g.State != "declared" {
				d.Reason = first(d.Reason, "conditional_or_unresolved_declaration")
			}
			if _, found := slices.BinarySearch(members, g.Evidence); !found {
				d.Reason = first(d.Reason, "declaration_member_unobserved")
			}
			if !gradleScope(g.Configuration) {
				d.Reason = first(d.Reason, "unsupported_gradle_configuration")
			}
			add(d, declarations.Project{ID: g.Evidence})
		}
	}
	if u.Ecosystem == "nuget" {
		project, named := strings.CutPrefix(u.ID, "nuget:")
		_, observed := slices.BinarySearch(members, project)
		if len(legacy) > 0 && (!named || !observed) {
			return finish(out, append(reasons, "legacy_member_unobserved"))
		}
		// The declaration observer records both PackageVersion and PackageReference
		// as package-reference. Keep shared build evidence qualified rather than
		// asserting that MSBuild will add these items unconditionally.
		for _, name := range shared {
			p := x.projects[name]
			for _, req := range p.Requirements {
				if !charge(remaining) {
					return finish(out, append(reasons, "declaration_work_limit"))
				}
				if req.Kind != "package-reference" {
					continue
				}
				reasons = append(reasons, "inherited_declarations_unreconciled")
				if !named || !observed {
					continue
				}
				d, relevant := parse(project, req)
				if relevant {
					d.RuleSet = ruleSet("nuget")
					d.Reason = "inherited_declarations_unreconciled"
					add(d, p)
				}
			}
		}
		for _, name := range legacy {
			p, ok := x.projects[name]
			if !ok {
				reasons = append(reasons, "missing_legacy_packages_declarations")
				continue
			}
			for _, req := range p.Requirements {
				if !charge(remaining) {
					return finish(out, append(reasons, "declaration_work_limit"))
				}
				d, relevant := parse(name, req)
				if relevant && d.Ecosystem == "nuget" {
					d.Member = project
					d.RuleSet = ruleSet("nuget")
					d.Reason = "legacy_packages_config_directness_unknown"
					add(d, p)
				}
			}
		}
	}
	return finish(out, reasons)
}

func finish(out []Direct, reasons []string) ([]Direct, []string) {
	slices.SortFunc(out, func(a, b Direct) int {
		return cmp.Or(strings.Compare(a.Member, b.Member),
			strings.Compare(a.Ecosystem, b.Ecosystem),
			strings.Compare(a.Key, b.Key),
			strings.Compare(a.Scope, b.Scope),
			strings.Compare(a.Version, b.Version),
			strings.Compare(a.Coordinate, b.Coordinate),
			strings.Compare(a.Reason, b.Reason),
			strings.Compare(a.VersionSource, b.VersionSource))
	})
	// Distinct normalized spellings cannot silently establish a unique declaration.
	for i := 0; i < len(out); {
		j := i + 1
		for j < len(out) && out[j].Member == out[i].Member && out[j].Ecosystem == out[i].Ecosystem && out[j].Key == out[i].Key && out[j].Scope == out[i].Scope {
			j++
		}
		if out[i].Key != "" && j-i > 1 {
			for k := i; k < j; k++ {
				out[k].Reason = "duplicate_or_colliding_declarations"
			}
		}
		i = j
	}
	slices.Sort(reasons)
	return out, slices.Compact(reasons)
}

// UnseenDeclarations qualifies coverage when a unit can declare packages that
// have no row. It says nothing about the declarations that do have one, so it
// does not prevent their absence from being established.
const UnseenDeclarations = "incomplete_static_declarations"

// These units include an input or script whose declarations were not read.
func unreadDeclarations(reason string) bool {
	switch reason {
	case "input_missing", "input_uninspected", "gradle_build_logic_unresolved", "gradle_buildsrc_uninspected", "gradle_build_syntax_unsupported", "gradle_declaration_unread":
		return true
	}
	return false
}

// Unlike an imported BOM, a parent can add direct dependencies.
func externalParent(r mapdoc.ResolutionExternalReference) bool { return r.Kind == "parent" }

func supported(s string) bool {
	return slices.Contains([]string{"maven", "nuget", "gradle", "npm", "pnpm", "yarn", "bun", "go", "python", "cargo"}, s)
}
func ruleSet(s string) string { return s + "-direct-package-comparison-v1" }

// A nonliteral version alone does not preclude an absence observation.
// Preserve the first qualification that also affects identity or scope.
func first(a, b string) string {
	if a != "" && (a != "unresolved_declaration_version" || b == "") {
		return a
	}
	return b
}

func packageEcosystem(s string) string {
	switch s {
	case "gradle", "maven":
		return "maven"
	case "npm", "pnpm", "yarn", "bun":
		return "npm"
	case "go":
		return "golang"
	case "python":
		return "pypi"
	default:
		return s
	}
}
