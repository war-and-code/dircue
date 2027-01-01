package resolution

import (
	"bytes"
	"encoding/xml"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/lockfiles"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/internal/xmlencoding"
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
	a.evaluateNuGet(projects)
	index := nugetIndex{paths: map[string][]string{}, owners: map[string]int{}, parsed: map[string]msbuildFile{}, directories: map[string][]nugetConfig{}, links: map[string]nugetSource{}, linkWork: a.limits.Work, linkText: a.textRemaining, redirects: map[string]bool{}}
	for _, name := range a.paths {
		key := strings.ToLower(name)
		index.paths[key] = append(index.paths[key], name)
		if isNuGetProjectConfig(path.Base(name)) {
			index.hasProjectConfigs = true
		}
	}
	for _, name := range projects {
		for _, lock := range index.locks(name) {
			index.owners[strings.ToLower(lock)]++
		}
		for _, config := range index.projectConfigs(name) {
			key := strings.ToLower(config)
			if len(index.paths[key]) != 0 {
				index.owners[key]++
			}
		}
	}
	// Explicit literal lock paths may claim another project's lock. A value
	// in a shared import can be relative to any consuming project.
	for _, name := range a.paths {
		if !resolutionrules.NuGetXMLInput(name) {
			continue
		}
		if a.files[name].Status != "complete" {
			index.unknownLockRedirect = true
			continue
		}
		if index.linkWork <= 0 {
			index.unknownLockRedirect = true
			break
		}
		source := a.nugetLinkSource(&index, name)
		if source.truncated {
			index.unknownLockRedirect = true
			break
		}
		for _, raw := range source.lockPaths {
			owners := projects
			if nugetProject(name) {
				owners = []string{name}
			}
			for _, owner := range owners {
				if !index.spendLink(1) {
					index.unknownLockRedirect = true
					break
				}
				target, ok := msbuildTarget(owner, raw)
				if !ok {
					index.unknownLockRedirect = true
					break
				}
				index.redirects[strings.ToLower(target)] = true
			}
		}
	}
	plans := make([]*adapterPlan, 0, len(projects))
	for _, name := range projects {
		p := a.newPlan("nuget", name)
		a.nugetProjectInputs(p, name, map[string]bool{}, 0, &index)
		a.observeNuGetLinks(p, name, &index)
		plans = append(plans, p)
	}
	return plans
}

type nugetIndex struct {
	hasProjectConfigs   bool
	unknownLockRedirect bool
	redirects           map[string]bool
	paths               map[string][]string
	owners              map[string]int
	parsed              map[string]msbuildFile
	directories         map[string][]nugetConfig
	links               map[string]nugetSource
	linkWork, linkText  int
}

// Keep the generic fallback when only a case variant of a specific lock
// exists. Both ownership counting and input selection use the same candidates.
func (i *nugetIndex) locks(project string) []string {
	var locks []string
	for _, base := range []string{resolutionrules.NuGetProjectLockName(project), "packages.lock.json"} {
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

func isNuGetProjectConfig(base string) bool {
	const prefix, suffix = "packages.", ".config"
	return len(base) > len(prefix)+len(suffix) && strings.EqualFold(base[:len(prefix)], prefix) && strings.EqualFold(base[len(base)-len(suffix):], suffix)
}

func (i *nugetIndex) projectConfigs(project string) []string {
	if !i.hasProjectConfigs {
		return nil
	}
	return legacyPackageConfigs(project)
}

// legacyPackageConfigs names the packages.<project>.config files of a project.
// NuGet versions have used both the literal project name and the legacy
// underscore substitution for spaces. Include both when they differ.
func legacyPackageConfigs(project string) []string {
	stem := strings.TrimSuffix(path.Base(project), path.Ext(project))
	literal := path.Join(path.Dir(project), "packages."+stem+".config")
	if !strings.Contains(stem, " ") {
		return []string{literal}
	}
	legacy := path.Join(path.Dir(project), "packages."+strings.ReplaceAll(stem, " ", "_")+".config")
	return []string{literal, legacy}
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

	dir := path.Dir(name)
	if key := "directory:" + dir; !p.visited[key] {
		p.visited[key] = true
		for _, cfg := range a.nugetConfigs(index, dir) {
			if a.limited {
				return
			}
			if cfg.reason != "" {
				a.partial(p, cfg.reason)
			}
			if cfg.role == "manifest-or-import" {
				a.nugetInputs(p, cfg.name, active, depth+1, index)
			} else {
				a.add(p, cfg.name, cfg.role)
			}
		}
	}
	// Project-specific files must be processed per project, including when a
	// referenced project lives in a directory already visited by this unit.
	for _, config := range index.projectConfigs(name) {
		key := strings.ToLower(config)
		variants := index.paths[key]
		for _, observed := range variants {
			if a.limited {
				return
			}
			if index.owners[key] > 1 {
				a.partial(p, "ambiguous_nuget_config_owner")
			}
			if observed != config || len(variants) > 1 {
				a.partial(p, "nuget_config_case_unresolved")
			}
			a.add(p, observed, "legacy-packages")
		}
	}
	locks := index.locks(name)
	if project, ok := a.nuget[name]; ok && !project.Conventional && project.State != lockIndeterminate {
		// Restore uses the configured file and ignores the usual name.
		locks = nil
		if project.LockPath != "" {
			a.adopt(p, project.LockPath, "lockfile")
		}
	}
	for _, lock := range locks {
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
			if reason := a.files[observed].lockReason; reason != "" {
				a.partial(p, reason)
			}
		}
	}
}

type nugetConfig struct{ name, role, reason string }

// Project references can revisit a directory from many restore roots.
// Cache its lexical search once. Each consumer still pays for its own inputs.
func (a *adapterInventory) nugetConfigs(index *nugetIndex, root string) []nugetConfig {
	if cached, ok := index.directories[root]; ok {
		return cached
	}
	var configs []nugetConfig
	add := func(candidate, role, reason string) {
		configs = append(configs, nugetConfig{candidate, role, reason})
	}
	legacy := index.paths[strings.ToLower(path.Join(root, "packages.config"))]
	for _, name := range legacy {
		if !a.charge() {
			return nil
		}
		reason := ""
		if len(legacy) > 1 {
			reason = "nuget_config_case_unresolved"
		}
		add(name, "legacy-packages", reason)
	}
	// Each automatic import shadows its ancestors independently. NuGet.Config
	// files, by contrast, accumulate all the way to the selected root.
	automatic := [...]string{"Directory.Packages.props", "Directory.Build.props", "Directory.Build.targets", "global.json"}
	var found [len(automatic)]bool
	for dir := root; ; dir = path.Dir(dir) {
		if !a.charge() {
			return nil
		}
		for i, base := range automatic {
			if found[i] {
				continue
			}
			target := path.Join(dir, base)
			variants := index.paths[strings.ToLower(target)]
			for _, name := range variants {
				if !a.charge() {
					return nil
				}
				role, reason := "manifest-or-import", ""
				if base == "global.json" {
					role = "toolchain-config"
				}
				if name != target || len(variants) > 1 {
					reason = "msbuild_config_case_unresolved"
				}
				add(name, role, reason)
				if name == target {
					found[i] = true
				}
			}
		}
		variants := index.paths[strings.ToLower(path.Join(dir, "NuGet.Config"))]
		for _, name := range variants {
			if !a.charge() {
				return nil
			}
			reason := ""
			if len(variants) > 1 || (path.Base(name) != "NuGet.Config" && path.Base(name) != "nuget.config") {
				reason = "nuget_config_case_unresolved"
			}
			add(name, "restore-config", reason)
		}
		if dir == "." {
			break
		}
	}
	index.directories[root] = configs
	return configs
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
		if !a.spend(file.nodes) {
			a.partial(p, "adapter_limit")
			return
		}
		index.parsed[name] = file
	}
	if !a.spend(1 + len(file.events)) {
		a.partial(p, "adapter_limit")
		return
	}
	for _, event := range file.events {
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
}

type msbuildFile struct {
	nodes  int
	events []msbuildEvent
}
type msbuildEvent struct {
	kind, value string
}

// Retain only references and qualifications, not the XML tree or property values.
// The available work only decreases, so a capped parse cannot be reused later
// with a larger allowance.
func readMSBuild(input []byte, remaining int) (file msbuildFile) {
	// A qualification is a set membership fact, even if a shared props
	// file contains hundreds of conditional elements.
	reasons := map[string]bool{}
	record := func(kind, value string) {
		if kind == "reason" {
			if reasons[value] {
				return
			}
			reasons[value] = true
		}
		file.events = append(file.events, msbuildEvent{kind, value})
	}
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
		if property == "project" && depthXML == 1 {
			if sdk, exists := attrs["sdk"]; exists {
				for _, name := range strings.Split(sdk, ";") {
					if !lockfiles.IsNuGetModeledSDK(name) {
						record("reason", "unsupported_msbuild_sdk")
					}
				}
			}
		}
		if property == "sdk" {
			if _, versioned := attrs["version"]; versioned || attrs["minimumversion"] != "" || !lockfiles.IsNuGetModeledSDK(attrs["name"]) {
				record("reason", "unsupported_msbuild_sdk")
			}
		}
		if property == "projectreference" {
			include, hasInclude := attrs["include"]
			_, update := attrs["update"]
			_, remove := attrs["remove"]
			if !hasInclude || update || remove {
				record("reason", "unsupported_msbuild_project_reference")
			}
			if hasInclude {
				record("project-reference", include)
			}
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
