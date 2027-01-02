package resolution

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/ecosystems"
	"github.com/war-and-code/dircue/v2/internal/lockfiles"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

const adapterMaxInputs = 4096
const gradleOutputBytes = 16 << 20

// ambiguousGroup holds manifest names that other tools use too. Their own
// allowance keeps them from displacing distinctive names. They are evaluated
// together with the catalog group.
const ambiguousGroup = "ambiguous"

type adapterInventory struct {
	files map[string]AdapterFile
	paths []string

	// shared holds every selected file, including those of other groups.
	shared map[string]AdapterFile
	// ignored names an ambiguous manifest whose content rules it out.
	ignored map[string]bool

	// projects marks each directory that holds a catalog manifest, and catalog
	// keeps what each one shows. Both start with the manager ID.
	projects map[string]bool
	catalog  map[string]catalogManifest
	// lockUsers counts the catalog units that share one lockfile.
	lockUsers map[string]int
	enclosed  map[string]map[string]bool
	rush      map[string]rushConfig
	angular   map[string]map[string]bool // Project roots by angular.json path; nil when unreadable.
	// Lockfile observations have allowances of their own.
	lockWork, lockText int

	// unreadRoots marks the directories of Composer and Pub manifests that could
	// not be read. Each could own the projects below it.
	unreadRoots map[string]bool
	// local names the projects that another project uses by path.
	local      map[string]bool
	yarn       map[string]yarnConfig
	pyprojects map[string]pythonProject
	nuget      map[string]lockfiles.NuGetProject
	// nugetReason explains a project that has no entry in nuget.
	nugetReason string

	node          map[string]nodePackage
	python        map[string]pythonManifest
	pylocks       map[string][]string
	limits        AdapterLimits
	textRemaining int
	limited       bool
}
type adapterPlan struct {
	unit    mapdoc.ResolutionUnit
	inputs  map[string]map[string]bool
	visited map[string]bool
}

// AdapterGroup identifies inputs that can affect one another's ownership.
// npm, Yarn, Bun and pnpm share manifests and must compete within the same budget.
func AdapterGroup(p string) string {
	if strings.Contains(p, "node_modules") && declarations.InstalledNPM(p) {
		return ""
	}
	b := path.Base(p)
	if MigrationAnchorKind(p) != "" || MigrationInputKind(p) != "" {
		return "migration"
	}
	switch b {
	case "package.json", "package-lock.json", "npm-shrinkwrap.json", "pnpm-workspace.yaml", "pnpm-lock.yaml", "yarn.lock", ".yarnrc.yml", ".yarnrc", ".npmrc", ".pnpmfile.cjs", "pnpmfile.cjs", "bun.lock", "bun.lockb", "rush.json", "lerna.json", "turbo.json", "nx.json", "project.json", "angular.json", "bunfig.toml":
		return "node"
	case "subspaces.json":
		if strings.HasSuffix(path.Dir(p), "common/config/rush") {
			return "node"
		}
	case ".terraform.lock.hcl":
		return "terraform"
	case "Chart.yaml", "Chart.lock", "requirements.yaml":
		return "helm"
	case "dbt_project.yml", "packages.yml", "dependencies.yml", "package-lock.yml":
		return "dbt"
	case "Package.swift", "Package.resolved":
		return "swift"
	case "mix.exs", "mix.lock":
		return "mix"
	case "build.sbt":
		return "sbt"
	case "composer.json", "composer.lock":
		return "composer"
	case "config", "config.toml":
		if path.Base(path.Dir(p)) == ".cargo" {
			return "cargo"
		}
	case "Cargo.toml", "Cargo.lock":
		return "cargo"
	case "go.mod", "go.sum", "go.work", "go.work.sum":
		return "go"
	case "modules.txt":
		if path.Base(path.Dir(p)) == "vendor" {
			return "go"
		}
	case "pyproject.toml", "uv.toml", "uv.lock", "poetry.lock", "pdm.lock", "requirements.lock", "requirements-dev.lock", "Pipfile", "Pipfile.lock", "setup.cfg", "setup.py":
		return "python"
	case "Gemfile", "Gemfile.lock", "gems.rb", "gems.locked":
		return "ruby"
	case "pubspec.yaml", "pubspec.lock", "pubspec_overrides.yaml":
		return "pub"
	}
	if terraformManifest(p) {
		return "terraform"
	}
	if path.Base(path.Dir(p)) == "project" && (b == "build.properties" || strings.HasSuffix(b, ".sbt") || strings.HasSuffix(b, ".scala")) {
		return "sbt"
	}
	// uv locks a script beside it, for example tool.py.lock.
	if resolutionrules.Pylock(b) || strings.HasSuffix(b, ".py.lock") {
		return "python"
	}
	if ecosystems.RoleOf(p) != ecosystems.NoRole {
		if ecosystems.AmbiguousManifest(p) {
			return ambiguousGroup
		}
		return "catalog"
	}
	if text, _ := resolutionrules.RequirementsPath(p); text {
		return "python"
	}
	switch strings.ToLower(path.Ext(b)) {
	case ".config":
		if strings.EqualFold(b, "NuGet.Config") || strings.EqualFold(b, "packages.config") || isNuGetProjectConfig(b) {
			return "nuget"
		}
	case ".gemspec":
		return "ruby"
	case ".csproj", ".fsproj", ".vbproj", ".vcxproj", ".sln", ".slnx", ".slnf", ".props", ".targets":
		return "nuget"
	case ".user":
		if nugetProject(b[:len(b)-len(".user")]) {
			return "nuget"
		}
	}
	if lockfiles.IsNuGetLockCandidateName(b) || strings.EqualFold(b, "global.json") {
		return "nuget"
	}
	if !gradleLockfile(p) && unrecognizedLock(p) {
		return "unrecognized"
	}
	return ""
}

func IsAdapterInput(p string) bool { return AdapterGroup(p) != "" }

// Extend adds the separately bounded Gradle and workspace inventories. A
// truncated inventory cannot establish that a new or deleted unit is absent.
func Extend(r *Fragment, files []AdapterFile, facts map[string]declarations.PythonInputFacts, limits AdapterLimits) {
	for i := range r.Units {
		r.Units[i].AdapterVersion = resolutionrules.Legacy
		r.Units[i].Lockfile = (&lockEvidence{manager: "maven", support: ecosystems.None}).observation()
		if limits.SourceIncomplete && r.Units[i].MavenManagement != nil {
			m := r.Units[i].MavenManagement
			m.Status = "partial"
			m.Reasons = unique(append(m.Reasons, "resolution_incomplete"))
		}
	}
	limits = limits.Normalized()
	g, gu, gl := buildGradle(files, limits)
	if _, omitted := limits.Omitted["gradle"]; gl || omitted || limits.SourceIncomplete {
		qualifyInventory(g)
	}
	other, ou, ol := buildAdapters(files, facts, limits)
	hidden, unknownNames := limits.Omitted["unrecognized"]
	r.Units = append(append(r.Units, g...), other...)
	r.SolutionGroups = buildSolutionGroups(files, r.Units, limits)
	annotateMixedSolutionUnits(r.Units, r.SolutionGroups)
	r.Unassigned = append(append(r.Unassigned, gu...), ou...)
	if limits.unnamedLocks(files) {
		hidden, unknownNames = "", true
	}
	questionMissing(r, hidden, unknownNames)
	boundLockfiles(r.Units)
	slices.SortFunc(r.Units, func(x, y Unit) int { return strings.Compare(x.ID, y.ID) })
	slices.SortFunc(r.Unassigned, func(x, y Unassigned) int { return strings.Compare(x.Path, y.Path) })
	r.InventoryComplete = r.InventoryComplete && !gl && !ol && !limits.SourceIncomplete && len(limits.Omitted) == 0
}

// unnamedLocks reports whether the group of unrecognized lockfile names is over
// its own limit, so that some were dropped here.
func (l AdapterLimits) unnamedLocks(files []AdapterFile) bool {
	if len(files) <= l.MaxFiles {
		return false
	}
	count := 0
	for _, f := range files {
		if AdapterGroup(f.Path) == "unrecognized" {
			count++
		}
	}
	return count > l.MaxFiles
}

// Only a source-wide omission can hide files from every ecosystem.
func qualifyInventory(units []Unit) {
	for i := range units {
		u := &units[i]
		if u.NuGetLinks != nil {
			u.NuGetLinks.Status = "partial"
			for j := range u.NuGetLinks.Links {
				u.NuGetLinks.Links[j].State = "indeterminate"
				u.NuGetLinks.Links[j].Reason = "inventory_incomplete"
			}
		}
		u.Coverage.LocalMembership = "partial"
		u.Coverage.LocalInputs = "partial"
		u.ReasonCodes = unique(append(u.ReasonCodes, "inventory_incomplete"))
		qualifyLockfile(u, "inventory_incomplete")
		u.Fingerprint.Status = "partial"
		u.Fingerprint.Digest = ""
	}
}

func buildAdapters(files []AdapterFile, facts map[string]declarations.PythonInputFacts, limits AdapterLimits) ([]Unit, []Unassigned, bool) {
	limits = limits.Normalized()
	groups := map[string][]AdapterFile{}
	for _, f := range files {
		if group := AdapterGroup(f.Path); group != "" {
			groups[group] = append(groups[group], f)
		}
	}
	// Some lockfiles belong to a manifest of another group, for example
	// pixi.lock beside pyproject.toml.
	shared := make(map[string]AdapterFile, len(files))
	for _, f := range files {
		if old, ok := shared[f.Path]; ok && (old.SHA256 != f.SHA256 || old.Status != f.Status) {
			f = AdapterFile{Path: f.Path, Status: "changed"}
		}
		shared[f.Path] = f
	}
	units := []Unit{}
	unassigned := []Unassigned{}
	limited := false
	if extra := groups[ambiguousGroup]; len(extra) > 0 {
		groups["catalog"] = append(groups["catalog"], extra...)
		delete(groups, ambiguousGroup)
	}
	for group, inputs := range groups {
		limits := limits
		cutoff, omitted := limits.Omitted[group]
		if group == "catalog" {
			limits.MaxFiles *= 2
			if other, ok := limits.Omitted[ambiguousGroup]; ok && (!omitted || other < cutoff) {
				cutoff, omitted = other, true
			}
		}
		limits.FirstOmitted = cutoff
		u, ua, hit := buildAdapterGroup(group, inputs, shared, facts, limits)
		if hit || omitted || limits.SourceIncomplete {
			qualifyInventory(u)
			limited = true
		}
		units = append(units, u...)
		unassigned = append(unassigned, ua...)
	}
	owned := map[string]bool{}
	for _, u := range units {
		for _, in := range u.Inputs {
			owned[in.Path] = true
		}
	}
	unassigned = slices.DeleteFunc(unassigned, func(u Unassigned) bool {
		return (u.Reason == "unowned_lockfile" || u.Reason == "unrecognized_lockfile_name") && owned[u.Path]
	})
	sort.Slice(units, func(i, j int) bool { return units[i].ID < units[j].ID })
	sort.Slice(unassigned, func(i, j int) bool { return unassigned[i].Path < unassigned[j].Path })
	return units, unassigned, limited
}

// verified keeps content only when it is complete, within limits and matches
// its digest.
func (l AdapterLimits) verified(f AdapterFile) AdapterFile {
	lock := IsAdapterLock(f.Path)
	if f.Status == "" {
		f.Status = "uninspected"
	}
	if lock && int64(len(f.Data)) > l.LockfileBytes || !lock && int64(len(f.Data)) > declarations.MaxManifestBytes {
		f.Status = "oversize"
	} else if f.Status == "complete" && !f.compact {
		sum := sha256.Sum256(f.Data)
		if f.SHA256 != hex.EncodeToString(sum[:]) {
			f.Status = "invalid_digest"
		} else if lock {
			f.compactLock(f.Data)
		}
	}
	if f.Status != "complete" {
		f.Data = nil
		f.SHA256 = ""
	}
	return f
}

func buildAdapterGroup(group string, files []AdapterFile, shared map[string]AdapterFile, facts map[string]declarations.PythonInputFacts, limits AdapterLimits) ([]Unit, []Unassigned, bool) {
	units := []Unit{}
	unassigned := []Unassigned{}
	a := &adapterInventory{files: map[string]AdapterFile{}, shared: shared, ignored: map[string]bool{}, lockUsers: map[string]int{}, unreadRoots: map[string]bool{}, limits: limits, textRemaining: declarations.MaxOutputBytes, lockWork: limits.Work, lockText: declarations.MaxOutputBytes}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	bytes := 0
	truncated := false
	for _, f := range files {
		if !ValidPath(f.Path) {
			truncated = true
			continue
		}
		lock := IsAdapterLock(f.Path)
		if len(a.files) >= limits.MaxFiles || !lock && int64(bytes+len(f.Data)) > limits.MaxBytes {
			truncated = true
			continue
		}
		if !lock {
			bytes += len(f.Data)
		}
		f = limits.verified(f)
		if old, ok := a.files[f.Path]; ok {
			if old.SHA256 != f.SHA256 || old.Status != f.Status {
				f.Status = "changed"
				f.SHA256 = ""
				f.Data = nil
			}
		} else {
			a.paths = append(a.paths, f.Path)
		}
		// The digest above covers the original bytes. Package managers accept
		// one leading byte order mark, and Windows editors often write it.
		// Facts from the original bytes missed everything behind it.
		original := len(f.Data)
		f.Data = trimBOM(f.Data)
		if fact, ok := facts[f.Path]; ok && f.Status == "complete" && len(f.Data) == original {
			f.PythonFacts = &fact
		}
		a.files[f.Path] = f
	}
	var plans []*adapterPlan
	switch group {
	case "node":
		plans = a.nodePlans()
	case "go":
		plans = a.goPlans()
	case "cargo":
		plans = a.cargoPlans()
	case "composer":
		plans = a.composerPlans()
	case "migration":
		plans = a.migrationPlans()
	case "terraform", "helm", "dbt":
		plans = a.infrastructurePlans(group)
	case "swift", "mix", "sbt":
		plans = a.scriptedPlans(group)
	case "nuget":
		plans = a.nugetPlans()
	case "python":
		plans = a.pythonPlans()
	case "ruby":
		plans = a.rubyPlans()
	case "pub":
		plans = a.pubPlans()
	case "catalog":
		plans = a.catalogPlans()
	}
	a.findLocal(plans)
	claims := map[string]int{}
	for _, p := range plans {
		for _, m := range unique(slices.Clone(p.unit.Members)) {
			claims[m]++
		}
	}
	for _, p := range plans {
		if len(p.unit.Members) > 0 && claims[p.unit.Members[0]] > 1 {
			for _, m := range p.unit.Members {
				if claims[m] < 2 {
					claims[m] = 2
				}
			}
		}
	}
	assigned := map[string]bool{}
	inputOwned := map[string]bool{}
	for _, p := range plans {
		members := []string{}
		for _, m := range unique(p.unit.Members) {
			if claims[m] > 1 {
				a.partial(p, "competing_roots")
				p.unit.Coverage.LocalMembership = "partial"
				continue
			}
			members = append(members, m)
			assigned[m] = true
		}
		p.unit.Members = members
		if len(members) == 0 {
			continue
		}
		if a.limited {
			a.partial(p, "adapter_limit")
			p.unit.Coverage.LocalMembership = "partial"
		}
		a.observeLockfile(p)
		a.finish(p)
		for name := range p.inputs {
			inputOwned[name] = true
		}
		units = append(units, p.unit)
	}
	for _, f := range files {
		if !ValidPath(f.Path) {
			continue
		}
		switch {
		case claims[f.Path] > 1 && AdapterManifest(f.Path):
			unassigned = append(unassigned, Unassigned{Path: f.Path, Reason: "competing_roots"})
		case assigned[f.Path] || inputOwned[f.Path] || a.ignored[f.Path]:
			continue
		case group == "catalog" && ecosystems.RoleOf(f.Path) == ecosystems.Companion && !ecosystems.LooksLikeLock(f.Path):
			continue // A common name such as Manifest.toml means nothing alone.
		case IsAdapterLock(f.Path) || strings.EqualFold(path.Base(f.Path), "packages.config") || isNuGetProjectConfig(path.Base(f.Path)):
			if len(f.Path)+160 > a.textRemaining {
				truncated = true
				continue
			}
			a.textRemaining -= len(f.Path) + 160
			u := unownedInput(f.Path, a.files[f.Path])
			if group == "unrecognized" || group == "catalog" && ecosystems.RoleOf(f.Path) == ecosystems.Companion {
				u.Reason = "unrecognized_lockfile_name"
			}
			unassigned = append(unassigned, u)
		case AdapterManifest(f.Path):
			reason := "adapter_manifest_uninspected"
			if a.limited {
				reason = "adapter_limit"
			}
			unassigned = append(unassigned, Unassigned{Path: f.Path, Reason: reason})
		}
	}
	out := unassigned[:0]
	for _, v := range unassigned {
		if len(out) == 0 || out[len(out)-1] != v {
			out = append(out, v)
		}
	}
	return units, out, a.limited || truncated
}

// The input was observed but no retained unit owns it. Preserve only
// whole-file identities, independent of optional target inspection.
func unownedInput(name string, f AdapterFile) Unassigned {
	// A version catalog without a build, or packages.config without a project.
	u := Unassigned{Path: name, Reason: "unmodeled_manifest"}
	if IsAdapterLock(name) {
		u.Reason = "unowned_lockfile"
	}
	if f.Status == "complete" {
		u.SHA256 = f.SHA256
	}
	return u
}

func AdapterManifest(p string) bool {
	b := path.Base(p)
	switch b {
	case "Chart.yaml", "dbt_project.yml", "Package.swift", "mix.exs", "build.sbt", "composer.json", "Cargo.toml", "package.json", "pnpm-workspace.yaml", "go.mod", "go.work", "pyproject.toml", "setup.py", "setup.cfg", "Pipfile", "Gemfile", "gems.rb", "pubspec.yaml":
		return true
	}
	ext := strings.ToLower(path.Ext(p))
	_, requirements := resolutionrules.RequirementsPath(p)
	return ecosystems.RoleOf(p) == ecosystems.Manifest || MigrationAnchorKind(p) != "" || terraformManifest(p) || nugetProject(p) || ext == ".gemspec" || requirements || gradleBuild(p) || gradleSettings(p)
}
func (a *adapterInventory) charge() bool { return a.spend(1) }
func (a *adapterInventory) spend(steps int) bool {
	if steps == 0 {
		return true
	}
	if steps > a.limits.Work || a.limited {
		a.limited = true
		return false
	}
	a.limits.Work -= steps
	return true
}

// Account for record metadata as well as text, as in the Gradle inventory.
// Short paths can otherwise multiply into hundreds of thousands of records
// when callers raise the traversal allowance for a dense workspace.
func (a *adapterInventory) retain(size int) bool {
	if !a.charge() || size > a.textRemaining {
		a.limited = true
		return false
	}
	a.textRemaining -= size
	return true
}
func (a *adapterInventory) newPlan(ecosystem, root string) *adapterPlan {
	u := mapdoc.ResolutionUnit{ID: ecosystem + ":" + root, Ecosystem: ecosystem, Root: path.Dir(root), AdapterVersion: ecosystem + "-local-inputs-v1", Members: []string{root}, Inputs: []mapdoc.ResolutionInput{}, ExternalReferences: []mapdoc.ResolutionExternalReference{}, Relationships: []mapdoc.ResolutionRelationship{}, Coverage: mapdoc.ResolutionCoverage{LocalMembership: "complete", LocalInputs: "complete", ExternalInputs: "unknown"}, ReasonCodes: []string{}, Fingerprint: mapdoc.ResolutionFingerprint{Algorithm: "sha256", RuleSet: FingerprintRuleSet, Status: "partial"}}
	return &adapterPlan{unit: u, inputs: map[string]map[string]bool{}, visited: map[string]bool{}}
}
func (a *adapterInventory) partial(p *adapterPlan, reason string) {
	p.unit.Coverage.LocalInputs = "partial"
	p.unit.ReasonCodes = append(p.unit.ReasonCodes, reason)
}
func (a *adapterInventory) versionCondition(p *adapterPlan, name, code string) {
	a.partial(p, code)
	if a.retain(len(name) + len(code) + 96) {
		p.unit.Conditions = append(p.unit.Conditions, mapdoc.ResolutionCondition{Path: name, Code: code, State: "unevaluated"})
	}
}

// packageConditions names each affected package. If the output budget cannot
// hold them all, one unnamed condition qualifies every declaration.
func (a *adapterInventory) packageConditions(p *adapterPlan, name, code string, packages []string) {
	a.partial(p, code)
	size := 0
	for _, pkg := range packages {
		size += len(name) + len(code) + len(pkg) + 112
	}
	if !a.retain(size) {
		p.unit.Conditions = append(p.unit.Conditions, mapdoc.ResolutionCondition{Path: name, Code: code, State: "unevaluated"})
		return
	}
	for _, pkg := range packages {
		p.unit.Conditions = append(p.unit.Conditions, mapdoc.ResolutionCondition{Path: name, Code: code, State: "unevaluated", Package: pkg})
	}
}

func (a *adapterInventory) add(p *adapterPlan, target, role string) bool {
	cost := len(role)
	if p.inputs[target] == nil {
		cost += len(target) + 160
	}
	if !a.retain(cost) || len(p.inputs) >= adapterMaxInputs && p.inputs[target] == nil {
		a.partial(p, "adapter_limit")
		return false
	}
	if !ValidPath(target) {
		a.partial(p, "outside_selected_inventory")
		return false
	}
	if p.inputs[target] == nil {
		p.inputs[target] = map[string]bool{}
	}
	p.inputs[target][role] = true
	f, ok := a.files[target]
	if !ok || f.Status != "complete" {
		a.partial(p, "input_uninspected")
		return false
	}
	return true
}
func (a *adapterInventory) optional(p *adapterPlan, target, role string) {
	if _, ok := a.files[target]; ok {
		a.add(p, target, role)
	}
}
func (a *adapterInventory) external(p *adapterPlan, from, kind, reason string) {
	if !a.retain(len(from) + len(kind) + len(reason) + 128) {
		return
	}
	p.unit.ExternalReferences = append(p.unit.ExternalReferences, mapdoc.ResolutionExternalReference{From: from, Kind: kind, Value: "[unresolved-selected-reference]", Reason: reason})
	a.partial(p, reason)
}
func (a *adapterInventory) relation(p *adapterPlan, from, to, kind string) {
	if !ValidPath(to) {
		a.partial(p, "outside_selected_inventory")
		return
	}
	if !a.retain(2*len(from) + len(to) + len(kind) + 96) {
		return
	}
	p.unit.Relationships = append(p.unit.Relationships, mapdoc.ResolutionRelationship{From: from, To: to, Kind: kind, Evidence: from})
}
func (a *adapterInventory) finish(p *adapterPlan) {
	for name, roles := range p.inputs {
		f, ok := a.files[name]
		status := f.Status
		if !ok {
			status = a.limits.missingStatus(name)
		}
		in := mapdoc.ResolutionInput{Path: name, Roles: []string{}, Status: status}
		for role := range roles {
			in.Roles = append(in.Roles, role)
		}
		sort.Strings(in.Roles)
		if status == "complete" {
			in.SHA256 = f.SHA256
		} else {
			a.partial(p, "input_"+in.Status)
		}
		p.unit.Inputs = append(p.unit.Inputs, in)
	}
	sort.Strings(p.unit.Members)
	sort.Slice(p.unit.Inputs, func(i, j int) bool { return p.unit.Inputs[i].Path < p.unit.Inputs[j].Path })
	sort.Slice(p.unit.Relationships, func(i, j int) bool {
		x, y := p.unit.Relationships[i], p.unit.Relationships[j]
		return cmp.Or(strings.Compare(x.From, y.From), strings.Compare(x.Kind, y.Kind), strings.Compare(x.To, y.To)) < 0
	})
	sort.Slice(p.unit.ExternalReferences, func(i, j int) bool {
		x, y := p.unit.ExternalReferences[i], p.unit.ExternalReferences[j]
		return cmp.Or(strings.Compare(x.From, y.From), strings.Compare(x.Kind, y.Kind), strings.Compare(x.Reason, y.Reason)) < 0
	})
	p.unit.Relationships = slices.Compact(p.unit.Relationships)
	p.unit.ExternalReferences = slices.Compact(p.unit.ExternalReferences)
	p.unit.ReasonCodes = unique(p.unit.ReasonCodes)
	if p.unit.Coverage.LocalMembership == "complete" && p.unit.Coverage.LocalInputs == "complete" {
		p.unit.Fingerprint.Status = "complete"
		p.unit.Fingerprint.Digest = mapdoc.ResolutionDigest(p.unit.Inputs)
	}
}
func (a *adapterInventory) parsed(p *adapterPlan, doc *declarations.Document) bool {
	if doc == nil || !doc.Parsed || doc.Project == nil {
		a.partial(p, "unsupported_manifest_syntax")
		return false
	}
	if len(doc.Diagnostics) > 0 {
		a.partial(p, "qualified_declaration_syntax")
	}
	return true
}
func localTarget(from, raw, suffix string) (string, bool) {
	if raw == "" || strings.ContainsAny(raw, "\\$*?{}[]") || path.IsAbs(raw) || strings.Contains(raw, ":") {
		return "", false
	}
	target := path.Join(path.Dir(from), raw)
	if suffix != "" && path.Base(target) != suffix {
		target = path.Join(target, suffix)
	}
	return target, ValidPath(target)
}
