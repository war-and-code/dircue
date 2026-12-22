package resolution

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/xmlencoding"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

const nugetLinkLimit = 4096

type nugetLockEntry struct{ group, id, requested, resolved string }
type nugetLockObservation struct {
	entries []nugetLockEntry
	groups  []string
	valid   bool
}

func readNuGetLock(data []byte, reason string) *nugetLockObservation {
	o := &nugetLockObservation{}
	if reason != "" {
		return o
	}
	d := json.NewDecoder(bytes.NewReader(data))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return o
	}
	version := 0
	dependencies := false
	for d.More() {
		keyToken, err := d.Token()
		if err != nil {
			return &nugetLockObservation{}
		}
		key, ok := keyToken.(string)
		if !ok {
			return &nugetLockObservation{}
		}
		switch key {
		case "version":
			if d.Decode(&version) != nil {
				return &nugetLockObservation{}
			}
		case "dependencies":
			dependencies = true
			token, err = d.Token()
			if err != nil || token != json.Delim('{') {
				return &nugetLockObservation{}
			}
			for d.More() {
				groupToken, err := d.Token()
				if err != nil {
					return &nugetLockObservation{}
				}
				group, ok := groupToken.(string)
				if !ok || group == "" || len(group) > 4096 || len(o.groups) >= nugetLinkLimit {
					return &nugetLockObservation{}
				}
				o.groups = append(o.groups, group)
				token, err = d.Token()
				if err != nil || token != json.Delim('{') {
					return &nugetLockObservation{}
				}
				for d.More() {
					idToken, err := d.Token()
					if err != nil {
						return &nugetLockObservation{}
					}
					id, ok := idToken.(string)
					if !ok || len(id) > 4096 {
						return &nugetLockObservation{}
					}
					var value struct {
						Type      string `json:"type"`
						Requested string `json:"requested"`
						Resolved  string `json:"resolved"`
					}
					if d.Decode(&value) != nil {
						return &nugetLockObservation{}
					}
					if value.Type == "Direct" {
						if len(o.entries) >= nugetLinkLimit || len(value.Requested) > 4096 || len(value.Resolved) > 4096 {
							return &nugetLockObservation{}
						}
						o.entries = append(o.entries, nugetLockEntry{group, id, value.Requested, value.Resolved})
					}
				}
				if _, err = d.Token(); err != nil {
					return &nugetLockObservation{}
				}
			}
			if _, err = d.Token(); err != nil {
				return &nugetLockObservation{}
			}
		default:
			var discard json.RawMessage
			if d.Decode(&discard) != nil {
				return &nugetLockObservation{}
			}
		}
	}
	if _, err = d.Token(); err != nil || version != 2 || !dependencies {
		return &nugetLockObservation{}
	}
	sort.Strings(o.groups)
	sort.Slice(o.entries, func(i, j int) bool {
		a, b := o.entries[i], o.entries[j]
		if a.group != b.group {
			return a.group < b.group
		}
		return a.id < b.id
	})
	o.valid = true
	return o
}

type nugetDeclaration struct {
	id, version string
	uncertain   bool
}
type nugetSource struct {
	refs, versions []nugetDeclaration
	central        string
	uncertain      bool
}

func literalNuGetID(s string) bool {
	if s == "" || len(s) > 100 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// Only direct, unconditional elements and literal values are modeled.
func parseNuGetSource(data []byte) nugetSource {
	var out nugetSource
	decoded, err := xmlencoding.Decode(data)
	if err != nil {
		out.uncertain = true
		return out
	}
	d := xml.NewDecoder(bytes.NewReader(decoded))
	depth := 0
	nodes := 0
	ns := ""
	stack := []string{}
	conditional := []bool{}
	var current *nugetDeclaration
	var kind string
	var text strings.Builder
	for {
		tok, e := d.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			out.uncertain = true
			break
		}
		switch x := tok.(type) {
		case xml.Directive:
			out.uncertain = true
		case xml.StartElement:
			nodes++
			depth++
			if nodes > 8192 || depth > 128 {
				out.uncertain = true
				return out
			}
			if depth == 1 {
				if nodes != 1 {
					out.uncertain = true
				}
				ns = x.Name.Space
				if x.Name.Local != "Project" || ns != "" && ns != "http://schemas.microsoft.com/developer/msbuild/2003" {
					out.uncertain = true
				}
			}
			if x.Name.Space != ns {
				out.uncertain = true
			}
			attrs := map[string]string{}
			cond := false
			if len(conditional) > 0 {
				cond = conditional[len(conditional)-1]
			}
			for _, a := range x.Attr {
				if a.Name.Space == "xmlns" || a.Name.Local == "xmlns" {
					continue
				}
				if a.Name.Space != "" {
					out.uncertain = true
				}
				k := strings.ToLower(a.Name.Local)
				if _, ok := attrs[k]; ok {
					out.uncertain = true
				}
				attrs[k] = a.Value
				if k == "condition" {
					cond = true
				}
			}
			stack = append(stack, strings.ToLower(x.Name.Local))
			conditional = append(conditional, cond)
			n := stack[len(stack)-1]
			parent := ""
			if len(stack) > 1 {
				parent = stack[len(stack)-2]
			}
			if n == "import" || n == "choose" || n == "target" || n == "sdk" || strings.HasPrefix(n, "custombefore") || strings.HasPrefix(n, "customafter") || n == "directorypackagespropspath" || n == "importdirectorypackagesprops" || n == "nugetlockfilepath" || n == "directorybuildpropspath" || n == "directorybuildtargetspath" {
				out.uncertain = true
			}
			if n == "managepackageversionscentrally" && (depth != 3 || parent != "propertygroup") {
				out.uncertain = true
			}
			if n == "packagereference" || n == "packageversion" {
				if current != nil || depth != 3 {
					out.uncertain = true
				}
				v := nugetDeclaration{id: attrs["include"], version: attrs["version"], uncertain: cond || parent != "itemgroup" || attrs["update"] != "" || attrs["remove"] != "" || attrs["versionoverride"] != ""}
				if !literalNuGetID(v.id) || attrs["update"] != "" || attrs["remove"] != "" {
					v.uncertain = true
					out.uncertain = true
				}
				if _, override := attrs["versionoverride"]; override || len(attrs) > 2 {
					v.uncertain = true
				}
				current = &v
				kind = n
			}
			if n == "version" || n == "versionoverride" || n == "managepackageversionscentrally" {
				text.Reset()
			}
		case xml.CharData:
			if len(stack) > 0 {
				n := stack[len(stack)-1]
				if n == "version" || n == "versionoverride" || n == "managepackageversionscentrally" {
					text.Write([]byte(x))
				}
			}
		case xml.EndElement:
			n := strings.ToLower(x.Name.Local)
			if n == "version" && current != nil {
				if current.version != "" || depth != 4 || stack[depth-2] != kind {
					current.uncertain = true
				}
				current.version = strings.TrimSpace(text.String())
				if conditional[len(conditional)-1] {
					current.uncertain = true
				}
			}
			if n == "versionoverride" && current != nil {
				current.uncertain = true
			}
			if n == "managepackageversionscentrally" {
				v := strings.TrimSpace(text.String())
				if conditional[len(conditional)-1] || out.central != "" {
					out.uncertain = true
				}
				out.central = v
			}
			if (n == "packagereference" || n == "packageversion") && current != nil {
				if kind == "packagereference" {
					out.refs = append(out.refs, *current)
				} else {
					out.versions = append(out.versions, *current)
				}
				current = nil
			}
			if depth > 0 {
				depth--
				stack = stack[:len(stack)-1]
				conditional = conditional[:len(conditional)-1]
			}
		}
	}
	if depth != 0 || nodes == 0 {
		out.uncertain = true
	}
	return out
}

var nugetPlainVersion = regexp.MustCompile(`^(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)$`)

func nugetRequestComparison(version, request string) string {
	if !nugetPlainVersion.MatchString(version) {
		return "indeterminate"
	}
	// NuGet's bare minimum version is represented as [version, ) in v2 locks.
	if len(request) < 5 || request[0] != '[' || request[len(request)-1] != ')' {
		return "indeterminate"
	}
	parts := strings.Split(request[1:len(request)-1], ",")
	if len(parts) != 2 || strings.TrimSpace(parts[1]) != "" {
		return "indeterminate"
	}
	lower := strings.TrimSpace(parts[0])
	if !nugetPlainVersion.MatchString(lower) {
		return "indeterminate"
	}
	if lower == version {
		return "match"
	}
	return "different"
}
func (a *adapterInventory) observeNuGetLinks(p *adapterPlan, project string, index *nugetIndex) {
	result := &mapdoc.NuGetLinks{RuleSet: mapdoc.NuGetLinksRuleSet, Status: "complete", Links: []mapdoc.NuGetLink{}}
	projectFile := a.files[project]
	if projectFile.Status != "complete" {
		return
	}
	src := a.nugetLinkSource(index, project)
	if len(src.refs) == 0 && !src.uncertain {
		return
	}
	p.unit.NuGetLinks = result
	if len(src.refs) == 0 {
		result.Status = "partial"
		return
	}
	// All observed automatic imports other than the applicable central props are
	// potential sources of changes to items or management settings.
	centralPath := ""
	uncertain := src.uncertain || src.central != "" || len(src.versions) > 0 || len(index.paths[strings.ToLower(project+".user")]) > 0 || p.unit.Coverage.LocalInputs != "complete"
	for _, cfg := range a.nugetConfigs(index, path.Dir(project)) {
		if cfg.role != "manifest-or-import" {
			if cfg.role == "toolchain-config" {
				uncertain = true
			}
			continue
		}
		if path.Base(cfg.name) == "Directory.Packages.props" && centralPath == "" {
			if p.inputs[cfg.name] == nil {
				result.Status = "partial"
				return
			}
			centralPath = cfg.name
		} else {
			uncertain = true
		}
	}
	var central nugetSource
	if centralPath != "" {
		f := a.files[centralPath]
		if f.Status != "complete" {
			uncertain = true
		} else {
			central = a.nugetLinkSource(index, centralPath)
			uncertain = uncertain || central.uncertain
		}
	}
	locks := index.locks(project)
	lockPath := ""
	var lock *nugetLockObservation
	if len(locks) == 1 && index.owners[strings.ToLower(locks[0])] == 1 && len(index.paths[strings.ToLower(locks[0])]) == 1 && index.paths[strings.ToLower(locks[0])][0] == locks[0] {
		if p.inputs[locks[0]] == nil {
			result.Status = "partial"
			return
		}
		lockPath = locks[0]
		lock = a.files[lockPath].nugetLock
	} else if len(locks) > 0 {
		uncertain = true
	}
	if lock == nil || !lock.valid {
		uncertain = true
	}
	appendLink := func(x mapdoc.NuGetLink) bool {
		if len(result.Links) >= nugetLinkLimit || !a.retain(256+len(x.Project)+len(x.PackageID)+len(x.CentralPath)+len(x.LockPath)+len(x.TargetGroup)+len(x.Requested)+len(x.Resolved)+len(x.CentralVersion)+len(x.ReferenceVersion)) {
			result.Status = "partial"
			return false
		}
		if x.State == "indeterminate" {
			result.Status = "partial"
		}
		result.Links = append(result.Links, x)
		return true
	}
	refCounts := map[string]int{}
	for _, ref := range src.refs {
		refCounts[strings.ToLower(ref.id)]++
	}
	for _, ref := range src.refs {
		if len(ref.id) > 4096 || len(ref.version) > 4096 {
			result.Status = "partial"
			continue
		}
		if !a.spend(1 + len(central.versions)) {
			result.Status = "partial"
			return
		}
		if lock != nil && !a.spend(len(lock.entries)+len(lock.groups)) {
			result.Status = "partial"
			return
		}
		base := mapdoc.NuGetLink{Project: project, ReferencePath: project, PackageID: ref.id, ReferenceVersion: ref.version, CentralPath: centralPath, LockPath: lockPath, State: "indeterminate", Reason: "unmodeled_input"}
		if ref.id == "" {
			result.Status = "partial"
			continue
		}
		var matches []nugetDeclaration
		for _, v := range central.versions {
			if strings.EqualFold(v.id, ref.id) {
				matches = append(matches, v)
			}
		}
		version := ref.version
		localUncertain := uncertain || ref.uncertain || refCounts[strings.ToLower(ref.id)] != 1
		if strings.EqualFold(central.central, "true") {
			if len(matches) == 1 {
				if len(matches[0].version) > 4096 {
					result.Status = "partial"
					continue
				}
				base.CentralVersion = matches[0].version
				localUncertain = localUncertain || matches[0].uncertain
				if version != "" {
					localUncertain = true
				} else {
					version = matches[0].version
				}
			} else {
				localUncertain = true
			}
		} else if central.central != "" && !strings.EqualFold(central.central, "false") {
			localUncertain = true
		}
		if !nugetPlainVersion.MatchString(version) {
			localUncertain = true
		}
		var entries []nugetLockEntry
		if lock != nil {
			for _, e := range lock.entries {
				if strings.EqualFold(e.id, ref.id) {
					entries = append(entries, e)
				}
			}
		}
		if lock != nil && lock.valid {
			present := map[string]bool{}
			for _, e := range entries {
				present[e.group] = true
			}
			for _, g := range lock.groups {
				if !present[g] {
					x := base
					x.TargetGroup = g
					if !localUncertain {
						x.State = "missing"
						x.Reason = ""
					}
					if !appendLink(x) {
						return
					}
				}
			}
		}
		if len(entries) == 0 {
			if lock == nil || !lock.valid || len(lock.groups) == 0 {
				if !appendLink(base) {
					return
				}
			}
			continue
		}
		counts := map[string]int{}
		for _, e := range entries {
			counts[e.group]++
		}
		for _, e := range entries {
			x := base
			x.TargetGroup = e.group
			x.Requested = e.requested
			x.Resolved = e.resolved
			if !localUncertain && counts[e.group] == 1 {
				x.State = nugetRequestComparison(version, e.requested)
				if x.State == "indeterminate" {
					x.Reason = "unsupported_request"
				} else {
					x.Reason = ""
				}
			}
			if !appendLink(x) {
				return
			}
		}
	}
}

func (a *adapterInventory) nugetLinkSource(index *nugetIndex, name string) nugetSource {
	if v, ok := index.links[name]; ok {
		return v
	}
	f := a.files[name]
	v := parseNuGetSource(f.Data)
	if !a.spend(1 + len(v.refs) + len(v.versions)) {
		v.uncertain = true
	}
	index.links[name] = v
	return v
}
