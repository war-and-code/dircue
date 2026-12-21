package resolution

import (
	"bytes"
	"encoding/xml"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/internal/lockfiles"
	"github.com/war-and-code/dircue/internal/resolutionrules"
	"github.com/war-and-code/dircue/internal/xmlencoding"
)

func (a *adapterInventory) nugetPlans() []*adapterPlan {
	var projects []string
	for _, name := range a.paths {
		if nugetProject(name) {
			projects = append(projects, name)
		}
	}
	if len(projects) == 0 {
		return nil
	}
	index := nugetIndex{paths: map[string][]string{}, owners: map[string]int{}, parsed: map[string]msbuildFile{}}
	for _, name := range a.paths {
		key := strings.ToLower(name)
		index.paths[key] = append(index.paths[key], name)
	}
	for _, name := range projects {
		for _, lock := range index.locks(name) {
			index.owners[strings.ToLower(lock)]++
		}
	}
	plans := make([]*adapterPlan, 0, len(projects))
	for _, name := range projects {
		p := a.newPlan("nuget", name)
		a.nugetProjectInputs(p, name, map[string]bool{}, 0, &index)
		plans = append(plans, p)
	}
	return plans
}

type nugetIndex struct {
	paths  map[string][]string
	owners map[string]int
	parsed map[string]msbuildFile
}

// Keep the generic fallback when only a case variant of a specific lock
// exists. Both ownership counting and input selection use the same candidates.
func (i *nugetIndex) locks(project string) []string {
	var locks []string
	for _, base := range []string{lockfiles.NuGetProjectLockName(project), "packages.lock.json"} {
		candidate := path.Join(path.Dir(project), base)
		variants := i.paths[strings.ToLower(candidate)]
		if len(variants) > 0 {
			locks = append(locks, candidate)
			if slices.Contains(variants, candidate) {
				break
			}
		}
	}
	return locks
}

// Each referenced project has its own automatic MSBuild and restore inputs.
func (a *adapterInventory) nugetProjectInputs(p *adapterPlan, name string, active map[string]bool, depth int, index *nugetIndex) {
	if depth > 64 {
		a.partial(p, "input_depth_limit")
		return
	}
	if active[name] {
		a.partial(p, "input_cycle")
		return
	}
	key := "project:" + name
	if p.visited[key] {
		return
	}
	p.visited[key] = true
	a.nugetInputs(p, name, active, depth, index)
	// Match the project-specific import observed by the static lockfile reader.
	user := name + ".user"
	for _, candidate := range index.paths[strings.ToLower(user)] {
		if candidate != user {
			a.partial(p, "msbuild_config_case_unresolved")
		}
		a.nugetInputs(p, candidate, active, depth+1, index)
	}

	// Restore invocations stay independent even when they consume one central
	// package/configuration file. Automatic MSBuild imports select the nearest.
	for _, base := range []string{"Directory.Packages.props", "Directory.Build.props", "Directory.Build.targets", "global.json"} {
		dir := path.Dir(name)
		for {
			if !a.charge() {
				a.partial(p, "adapter_limit")
				break
			}
			target := path.Join(dir, base)
			variants := index.paths[strings.ToLower(target)]
			if len(variants) > 0 {
				for _, candidate := range variants {
					if a.limited {
						return
					}
					if candidate != target || len(variants) > 1 {
						a.partial(p, "msbuild_config_case_unresolved")
					}
					if strings.HasSuffix(base, ".props") || strings.HasSuffix(base, ".targets") {
						a.nugetInputs(p, candidate, active, depth+1, index)
					} else {
						a.add(p, candidate, "toolchain-config")
					}
				}
				if slices.Contains(variants, target) {
					break
				}
			}
			if dir == "." {
				break
			}
			dir = path.Dir(dir)
		}
	}
	dir := path.Dir(name)
	for {
		if !a.charge() {
			a.partial(p, "adapter_limit")
			break
		}
		for _, target := range index.paths[strings.ToLower(path.Join(dir, "NuGet.Config"))] {
			a.add(p, target, "restore-config")
			if (path.Base(target) != "NuGet.Config" && path.Base(target) != "nuget.config") || len(index.paths[strings.ToLower(target)]) > 1 {
				a.partial(p, "nuget_config_case_unresolved")
			}
		}
		if dir == "." {
			break
		}
		dir = path.Dir(dir)
	}
	for _, lock := range index.locks(name) {
		key := strings.ToLower(lock)
		if index.owners[key] > 1 {
			a.partial(p, "ambiguous_nuget_lockfile_owner")
		}
		for _, observed := range index.paths[key] {
			if a.limited {
				return
			}
			if observed != lock || len(index.paths[key]) > 1 {
				a.partial(p, "nuget_lockfile_case_unresolved")
			}
			if !a.add(p, observed, "lockfile") {
				continue
			}
			state, _, reason := lockfiles.InspectSyntax(observed, a.files[observed].Data)
			if state != "supported" {
				a.partial(p, reason)
			}
		}
	}
}

func (a *adapterInventory) nugetInputs(p *adapterPlan, name string, active map[string]bool, depth int, index *nugetIndex) {
	if depth > 64 {
		a.partial(p, "input_depth_limit")
		return
	}
	if active[name] {
		a.partial(p, "input_cycle")
		return
	}
	if !a.add(p, name, "manifest-or-import") {
		return
	}
	if p.visited[name] {
		return
	}
	p.visited[name] = true
	active[name] = true
	defer delete(active, name)
	file, ok := index.parsed[name]
	if !ok {
		file = readMSBuild(a.files[name].Data, a.limits.Work)
		index.parsed[name] = file
	}
	// An import consumes the same budget at the same position in each
	// traversal. Only XML decoding is shared between restore units.
	visited := 0
	for _, event := range file.events {
		if !a.spend(event.node - visited) {
			a.partial(p, "adapter_limit")
			return
		}
		visited = event.node
		switch event.kind {
		case "reason":
			a.partial(p, event.value)
		case "project-reference":
			// Item paths in shared imports depend on the consuming project.
			target, valid := msbuildTarget(name, event.value)
			if !nugetProject(name) || !valid || !nugetProject(target) {
				a.external(p, name, event.kind, "unsupported_msbuild_project_reference")
				continue
			}
			a.relation(p, name, target, event.kind)
			a.nugetProjectInputs(p, target, active, depth+1, index)
		case "msbuild-import":
			target, valid := msbuildTarget(name, event.value)
			if !valid || (path.Ext(target) != ".props" && path.Ext(target) != ".targets") {
				a.external(p, name, event.kind, "unsupported_msbuild_import")
				continue
			}
			a.relation(p, name, target, event.kind)
			a.nugetInputs(p, target, active, depth+1, index)
		}
	}
	if !a.spend(file.nodes - visited) {
		a.partial(p, "adapter_limit")
	}
}

type msbuildFile struct {
	nodes  int
	events []msbuildEvent
}
type msbuildEvent struct {
	node        int
	kind, value string
}

// Retain only references and qualifications, not the XML tree or property values.
// The available work only decreases, so a capped parse cannot be reused later
// with a larger allowance.
func readMSBuild(input []byte, remaining int) (file msbuildFile) {
	record := func(kind, value string) { file.events = append(file.events, msbuildEvent{file.nodes, kind, value}) }
	data, err := xmlencoding.Decode(input)
	if err != nil {
		record("reason", "unsupported_msbuild_xml")
		return
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var namespace string
	depthXML := 0
	root := false
	for {
		token, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			record("reason", "unsupported_msbuild_xml")
			return
		}
		if _, ok := token.(xml.Directive); ok {
			record("reason", "unsupported_msbuild_xml")
			return
		}
		if _, ok := token.(xml.EndElement); ok {
			depthXML--
			continue
		}
		if chars, ok := token.(xml.CharData); ok && depthXML == 0 && strings.TrimSpace(string(chars)) != "" {
			record("reason", "unsupported_msbuild_xml")
			return
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if depthXML == 0 && root {
			record("reason", "unsupported_msbuild_xml")
			return
		}
		depthXML++
		if !root {
			namespace = start.Name.Space
		}
		if depthXML > 128 || start.Name.Space != namespace || namespace != "" && namespace != "http://schemas.microsoft.com/developer/msbuild/2003" {
			record("reason", "unsupported_msbuild_xml")
			return
		}
		if file.nodes >= 8192 {
			record("reason", "adapter_limit")
			return
		}
		file.nodes++
		if file.nodes > remaining {
			return
		}
		if !root {
			root = true
			if start.Name.Local != "Project" {
				record("reason", "unsupported_msbuild_root")
				return
			}
		}
		attrs := map[string]string{}
		for _, attr := range start.Attr {
			if attr.Name.Space == "xmlns" || attr.Name.Local == "xmlns" {
				continue
			}
			key := strings.ToLower(attr.Name.Local)
			if _, duplicate := attrs[key]; duplicate || attr.Name.Space != "" {
				record("reason", "unsupported_msbuild_xml")
				return
			}
			attrs[key] = attr.Value
		}
		if _, conditional := attrs["condition"]; conditional {
			record("reason", "conditional_msbuild_input")
		}
		property := strings.ToLower(start.Name.Local)
		switch {
		case strings.HasPrefix(property, "custombefore"), strings.HasPrefix(property, "customafter"):
			record("reason", "msbuild_automatic_import_override")
		case property == "directorybuildpropspath", property == "directorybuildtargetspath", property == "importdirectorybuildprops", property == "importdirectorybuildtargets", property == "directorypackagespropspath", property == "importdirectorypackagesprops", property == "alternatecommonprops", property == "commontargetspath", property == "msbuildextensionspath", property == "msbuildextensionspath32", property == "msbuildextensionspath64", property == "msbuilduserextensionspath":
			record("reason", "msbuild_automatic_import_override")
		}
		if property == "nugetlockfilepath" {
			record("reason", "custom_nuget_lock_path_unmodeled")
		}
		if property == "restoreconfigfile" {
			record("reason", "custom_nuget_config_path_unmodeled")
		}
		if property == "projectreference" {
			record("project-reference", attrs["include"])
		}
		if start.Name.Local == "Import" {
			raw := attrs["project"]
			if _, sdk := attrs["sdk"]; sdk {
				raw = ""
			}
			if suffix, ok := strings.CutPrefix(raw, "$(MSBuildThisFileDirectory)"); ok {
				raw = "./" + suffix
			}
			record("msbuild-import", raw)
		}
	}
	if !root {
		record("reason", "unsupported_msbuild_xml")
	}
	return
}

func nugetProject(name string) bool {
	return resolutionrules.MemberRole("nuget", name) != ""
}

func msbuildTarget(from, raw string) (string, bool) {
	if strings.ContainsAny(raw, ";%@") {
		return "", false
	}
	return localTarget(from, strings.ReplaceAll(raw, "\\", "/"), "")
}
