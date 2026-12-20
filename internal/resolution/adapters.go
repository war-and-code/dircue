package resolution

import (
	"encoding/hex"
	"path"
	"sort"
	"strings"

	"github.com/war-and-code/dircue/internal/declarations"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

const adapterMaxFiles = 4096
const adapterMaxWork = 100000
const adapterMaxInputs = 4096
const adapterMaxBytes = 16 << 20

type adapterInventory struct {
	files    map[string]AdapterFile
	paths    []string
	projects map[string]declarations.Project
	work     int
	limited  bool
}
type adapterPlan struct {
	unit    mapdoc.ResolutionUnit
	inputs  map[string]map[string]bool
	visited map[string]bool
}

// IsAdapterInput names the bounded, syntactic inventory supported by v1. Maven
// and Gradle retain their own adapters. No path is reopened by these adapters.
func IsAdapterInput(p string) bool {
	for _, part := range strings.Split(p, "/") {
		if part == "node_modules" {
			return false
		}
	}
	b := path.Base(p)
	switch b {
	case "package.json", "package-lock.json", "npm-shrinkwrap.json", "pnpm-workspace.yaml", "pnpm-lock.yaml", "yarn.lock", ".yarnrc.yml", ".npmrc", ".pnpmfile.cjs", "pnpmfile.cjs", "go.mod", "go.sum", "go.work", "go.work.sum", "Directory.Packages.props", "Directory.Build.props", "Directory.Build.targets", "packages.lock.json", "global.json", "NuGet.Config", "nuget.config", "pyproject.toml", "uv.toml", "uv.lock", "poetry.lock", "Pipfile", "Pipfile.lock", "setup.cfg", "setup.py", "Gemfile", "Gemfile.lock", "pubspec.yaml", "pubspec.lock", "pubspec_overrides.yaml":
		return true
	}
	ext := strings.ToLower(path.Ext(b))
	if ext == ".csproj" || ext == ".fsproj" || ext == ".vbproj" || ext == ".props" || ext == ".targets" || ext == ".gemspec" {
		return true
	}
	return ext == ".txt" || strings.HasPrefix(b, "packages.") && strings.HasSuffix(b, ".lock.json")
}

func Adapters(files []AdapterFile, report *declarations.Report) (units []mapdoc.ResolutionUnit, unassigned []mapdoc.ResolutionUnassigned) {
	units = []mapdoc.ResolutionUnit{}
	unassigned = []mapdoc.ResolutionUnassigned{}
	a := &adapterInventory{files: map[string]AdapterFile{}, projects: map[string]declarations.Project{}}
	sorted := append([]AdapterFile{}, files...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	bytes := 0
	for _, f := range sorted {
		if len(f.Path) > 8192 {
			a.limited = true
			continue
		}
		if !ValidPath(f.Path) || !IsAdapterInput(f.Path) {
			continue
		}
		if len(a.files) >= adapterMaxFiles || bytes+len(f.Data) > adapterMaxBytes {
			a.limited = true
			continue
		}
		bytes += len(f.Data)
		if len(f.Data) > 1<<20 {
			f.Data = nil
			f.Status = "oversize"
		}
		if old, ok := a.files[f.Path]; ok {
			if old.SHA256 != f.SHA256 || old.Status != f.Status {
				f.Status = "changed"
				f.Data = nil
			}
		} else {
			a.paths = append(a.paths, f.Path)
		}
		a.files[f.Path] = f
	}
	if report != nil {
		for _, p := range report.Projects {
			a.projects[p.ID] = p
		}
	}
	plans := []*adapterPlan{}
	plans = append(plans, a.nodePlans()...)
	plans = append(plans, a.goPlans()...)
	plans = append(plans, a.nugetPlans()...)
	plans = append(plans, a.pythonPlans()...)
	plans = append(plans, a.rubyPlans()...)
	plans = append(plans, a.pubPlans()...)
	claims := map[string]int{}
	for _, p := range plans {
		for _, m := range unique(p.unit.Members) {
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
		a.finish(p)
		for name := range p.inputs {
			inputOwned[name] = true
		}
		units = append(units, p.unit)
	}
	for _, f := range files {
		if !ValidPath(f.Path) || !IsAdapterInput(f.Path) || !adapterManifest(f.Path) {
			continue
		}
		if claims[f.Path] > 1 {
			unassigned = append(unassigned, mapdoc.ResolutionUnassigned{Path: f.Path, Reason: "competing_roots"})
		} else if !assigned[f.Path] && !inputOwned[f.Path] {
			reason := "adapter_manifest_uninspected"
			if a.limited {
				reason = "adapter_limit"
			}
			unassigned = append(unassigned, mapdoc.ResolutionUnassigned{Path: f.Path, Reason: reason})
		}
	}
	sort.Slice(units, func(i, j int) bool { return units[i].ID < units[j].ID })
	sort.Slice(unassigned, func(i, j int) bool { return unassigned[i].Path < unassigned[j].Path })
	out := unassigned[:0]
	for _, v := range unassigned {
		if len(out) == 0 || out[len(out)-1] != v {
			out = append(out, v)
		}
	}
	return units, out
}
func adapterManifest(p string) bool {
	b := path.Base(p)
	switch b {
	case "package.json", "go.mod", "go.work", "pyproject.toml", "setup.py", "setup.cfg", "Pipfile", "Gemfile", "pubspec.yaml":
		return true
	}
	ext := strings.ToLower(path.Ext(p))
	return ext == ".csproj" || ext == ".fsproj" || ext == ".vbproj" || ext == ".gemspec" || ext == ".txt" && (strings.HasPrefix(b, "requirements") || strings.HasPrefix(b, "constraints") || path.Base(path.Dir(p)) == "requirements")
}
func (a *adapterInventory) charge() bool {
	a.work++
	if a.work > adapterMaxWork {
		a.limited = true
		return false
	}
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
func (a *adapterInventory) add(p *adapterPlan, target, role string) bool {
	if !a.charge() || len(p.inputs) >= adapterMaxInputs {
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
	p.unit.ExternalReferences = append(p.unit.ExternalReferences, mapdoc.ResolutionExternalReference{From: from, Kind: kind, Value: "[unresolved-selected-reference]", Reason: reason})
	a.partial(p, reason)
}
func (a *adapterInventory) relation(p *adapterPlan, from, to, kind string) {
	p.unit.Relationships = append(p.unit.Relationships, mapdoc.ResolutionRelationship{From: from, To: to, Kind: kind, Evidence: from})
}
func (a *adapterInventory) finish(p *adapterPlan) {
	for name, roles := range p.inputs {
		f, ok := a.files[name]
		status := f.Status
		if !ok {
			status = "missing"
		}
		in := mapdoc.ResolutionInput{Path: name, Roles: []string{}, Status: status}
		for role := range roles {
			in.Roles = append(in.Roles, role)
		}
		sort.Strings(in.Roles)
		hash, err := hex.DecodeString(f.SHA256)
		if status == "complete" && err == nil && len(hash) == 32 {
			in.SHA256 = strings.ToLower(f.SHA256)
		} else {
			if status == "complete" {
				in.Status = "invalid_digest"
			}
			a.partial(p, "input_"+in.Status)
		}
		p.unit.Inputs = append(p.unit.Inputs, in)
	}
	sort.Strings(p.unit.Members)
	sort.Slice(p.unit.Inputs, func(i, j int) bool { return p.unit.Inputs[i].Path < p.unit.Inputs[j].Path })
	sort.Slice(p.unit.Relationships, func(i, j int) bool {
		x, y := p.unit.Relationships[i], p.unit.Relationships[j]
		return x.From+"\x00"+x.Kind+"\x00"+x.To < y.From+"\x00"+y.Kind+"\x00"+y.To
	})
	sort.Slice(p.unit.ExternalReferences, func(i, j int) bool {
		x, y := p.unit.ExternalReferences[i], p.unit.ExternalReferences[j]
		return x.From+"\x00"+x.Kind+"\x00"+x.Reason < y.From+"\x00"+y.Kind+"\x00"+y.Reason
	})
	p.unit.ReasonCodes = unique(p.unit.ReasonCodes)
	if p.unit.Coverage.LocalMembership == "complete" && p.unit.Coverage.LocalInputs == "complete" {
		p.unit.Fingerprint.Status = "complete"
		p.unit.Fingerprint.Digest = mapdoc.ResolutionDigest(p.unit.Inputs)
	}
}
func (a *adapterInventory) parsed(p *adapterPlan, name string, doc *declarations.Document) bool {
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
