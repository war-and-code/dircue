package resolution

import (
	"bytes"
	"encoding/xml"
	"io"
	"path"
	"strings"

	"github.com/war-and-code/dircue/internal/lockfiles"
	"github.com/war-and-code/dircue/internal/xmlencoding"
)

func (a *adapterInventory) nugetPlans() []*adapterPlan {
	plans := []*adapterPlan{}
	for _, name := range a.paths {
		if !nugetProject(name) {
			continue
		}
		p := a.newPlan("nuget", name)
		a.nugetProjectInputs(p, name, map[string]bool{}, 0)
		plans = append(plans, p)
	}
	return plans
}

// Each referenced project has its own automatic MSBuild and restore inputs.
func (a *adapterInventory) nugetProjectInputs(p *adapterPlan, name string, active map[string]bool, depth int) {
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
	a.nugetInputs(p, name, active, depth)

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
			if _, ok := a.files[target]; ok {
				if strings.HasSuffix(base, ".props") || strings.HasSuffix(base, ".targets") {
					a.nugetInputs(p, target, active, depth+1)
				} else {
					a.add(p, target, "toolchain-config")
				}
				break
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
		for _, base := range []string{"NuGet.Config", "nuget.config"} {
			a.optional(p, path.Join(dir, base), "restore-config")
		}
		if dir == "." {
			break
		}
		dir = path.Dir(dir)
	}
	lock := path.Join(path.Dir(name), lockfiles.NuGetProjectLockName(name))
	if _, ok := a.files[lock]; !ok {
		lock = path.Join(path.Dir(name), "packages.lock.json")
	}
	if _, ok := a.files[lock]; ok && a.add(p, lock, "lockfile") {
		state, _, reason := lockfiles.InspectSyntax(lock, a.files[lock].Data)
		if state != "supported" {
			a.partial(p, reason)
		}
	}
}

func (a *adapterInventory) nugetInputs(p *adapterPlan, name string, active map[string]bool, depth int) {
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
	data, err := xmlencoding.Decode(a.files[name].Data)
	if err != nil {
		a.partial(p, "unsupported_msbuild_xml")
		return
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var namespace string
	nodes := 0
	depthXML := 0
	root := false
	for {
		token, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			a.partial(p, "unsupported_msbuild_xml")
			return
		}
		if _, ok := token.(xml.Directive); ok {
			a.partial(p, "unsupported_msbuild_xml")
			return
		}
		if _, ok := token.(xml.EndElement); ok {
			depthXML--
			continue
		}
		if chars, ok := token.(xml.CharData); ok && depthXML == 0 && strings.TrimSpace(string(chars)) != "" {
			a.partial(p, "unsupported_msbuild_xml")
			return
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if depthXML == 0 && root {
			a.partial(p, "unsupported_msbuild_xml")
			return
		}
		depthXML++
		if !root {
			namespace = start.Name.Space
		}
		if depthXML > 128 || start.Name.Space != namespace || namespace != "" && namespace != "http://schemas.microsoft.com/developer/msbuild/2003" {
			a.partial(p, "unsupported_msbuild_xml")
			return
		}
		nodes++
		if nodes > 8192 || !a.charge() {
			a.partial(p, "adapter_limit")
			return
		}
		if !root {
			root = true
			if start.Name.Local != "Project" {
				a.partial(p, "unsupported_msbuild_root")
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
				a.partial(p, "unsupported_msbuild_xml")
				return
			}
			attrs[key] = attr.Value
		}
		if _, conditional := attrs["condition"]; conditional {
			a.partial(p, "conditional_msbuild_input")
		}
		property := strings.ToLower(start.Name.Local)
		switch {
		case strings.HasPrefix(property, "custombefore"), strings.HasPrefix(property, "customafter"):
			a.partial(p, "msbuild_automatic_import_override")
		case property == "directorybuildpropspath", property == "directorybuildtargetspath", property == "importdirectorybuildprops", property == "importdirectorybuildtargets", property == "directorypackagespropspath", property == "importdirectorypackagesprops", property == "alternatecommonprops", property == "commontargetspath", property == "msbuildextensionspath", property == "msbuildextensionspath32", property == "msbuildextensionspath64", property == "msbuilduserextensionspath":
			a.partial(p, "msbuild_automatic_import_override")
		}
		if property == "nugetlockfilepath" {
			a.partial(p, "custom_nuget_lock_path_unmodeled")
		}
		if property == "projectreference" {
			if !nugetProject(name) {
				// Item paths in imported files are relative to the consuming project,
				// which this shared import traversal does not retain as context.
				a.external(p, name, "project-reference", "unsupported_msbuild_project_reference")
				continue
			}
			target, ok := msbuildTarget(name, attrs["include"])
			if !ok || !nugetProject(target) {
				a.external(p, name, "project-reference", "unsupported_msbuild_project_reference")
			} else {
				a.relation(p, name, target, "project-reference")
				a.nugetProjectInputs(p, target, active, depth+1)
			}
		}
		if start.Name.Local != "Import" {
			continue
		}
		if _, sdk := attrs["sdk"]; sdk {
			a.external(p, name, "msbuild-import", "unsupported_msbuild_import")
			continue
		}
		raw := attrs["project"]
		if suffix, ok := strings.CutPrefix(raw, "$(MSBuildThisFileDirectory)"); ok {
			raw = "./" + suffix
		}
		target, ok := msbuildTarget(name, raw)
		if !ok || (path.Ext(target) != ".props" && path.Ext(target) != ".targets") {
			a.external(p, name, "msbuild-import", "unsupported_msbuild_import")
			continue
		}
		a.relation(p, name, target, "msbuild-import")
		a.nugetInputs(p, target, active, depth+1)
	}
	if !root {
		a.partial(p, "unsupported_msbuild_xml")
	}
}

func nugetProject(name string) bool {
	ext := strings.ToLower(path.Ext(name))
	return ext == ".csproj" || ext == ".fsproj" || ext == ".vbproj"
}

func msbuildTarget(from, raw string) (string, bool) {
	if strings.ContainsAny(raw, ";%@") {
		return "", false
	}
	return localTarget(from, strings.ReplaceAll(raw, "\\", "/"), "")
}
