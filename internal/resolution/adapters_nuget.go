package resolution

import (
	"bytes"
	"encoding/xml"
	"io"
	"path"
	"strings"

	"github.com/war-and-code/dircue/internal/lockfiles"
)

func (a *adapterInventory) nugetPlans() []*adapterPlan {
	plans := []*adapterPlan{}
	for _, name := range a.paths {
		ext := strings.ToLower(path.Ext(name))
		if ext != ".csproj" && ext != ".fsproj" && ext != ".vbproj" {
			continue
		}
		p := a.newPlan("nuget", name)
		a.nugetInputs(p, name, map[string]bool{}, 0)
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
						a.nugetInputs(p, target, map[string]bool{}, 0)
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
		a.optional(p, path.Join(path.Dir(name), "packages.lock.json"), "lockfile")
		a.optional(p, path.Join(path.Dir(name), "packages."+strings.TrimSuffix(path.Base(name), path.Ext(name))+".lock.json"), "lockfile")
		for name, roles := range p.inputs {
			if roles["lockfile"] && a.files[name].Status == "complete" {
				state, _, reason := lockfiles.InspectSyntax(name, a.files[name].Data)
				if state != "supported" {
					a.partial(p, reason)
				}
			}
		}
		plans = append(plans, p)
	}
	return plans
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
	dec := xml.NewDecoder(bytes.NewReader(a.files[name].Data))
	nodes := 0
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
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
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
			attrs[attr.Name.Local] = attr.Value
		}
		if attrs["Condition"] != "" {
			a.partial(p, "conditional_msbuild_input")
		}
		if start.Name.Local == "NuGetLockFilePath" {
			a.partial(p, "custom_nuget_lock_path_unmodeled")
		}
		if start.Name.Local == "ProjectReference" {
			target, ok := localTarget(name, attrs["Include"], "")
			if !ok {
				a.external(p, name, "project-reference", "unsupported_msbuild_project_reference")
			} else {
				a.relation(p, name, target, "project-reference")
				a.nugetInputs(p, target, active, depth+1)
			}
		}
		if start.Name.Local != "Import" {
			continue
		}
		raw := attrs["Project"]
		raw = strings.ReplaceAll(raw, "$(MSBuildThisFileDirectory)", "./")
		target, ok := localTarget(name, raw, "")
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
