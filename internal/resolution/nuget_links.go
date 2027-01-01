package resolution

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/internal/versiontext"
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
				if !ok || group == "" || strings.ContainsRune(group, 0) || len(group) > 4096 || len(o.groups) >= nugetLinkLimit {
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
					if !ok || !resolutionrules.LiteralNuGetID(id) {
						return &nugetLockObservation{}
					}
					var value *struct {
						Type      string `json:"type"`
						Requested string `json:"requested"`
						Resolved  string `json:"resolved"`
					}
					if d.Decode(&value) != nil || value == nil {
						return &nugetLockObservation{}
					}
					switch strings.ToLower(value.Type) {
					case "direct":
					case "transitive", "project", "centraltransitive":
						continue
					default:
						return &nugetLockObservation{}
					}
					if len(o.entries) >= nugetLinkLimit || len(value.Requested) > 4096 || len(value.Resolved) > 4096 || strings.ContainsRune(value.Requested, 0) || strings.ContainsRune(value.Resolved, 0) {
						return &nugetLockObservation{}
					}
					if versiontext.Withhold(value.Requested) || versiontext.Withhold(value.Resolved) {
						return &nugetLockObservation{}
					}
					o.entries = append(o.entries, nugetLockEntry{group, id, value.Requested, value.Resolved})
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
	if _, err = d.Token(); err != nil || version < 1 || version > 2 || !dependencies {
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
	versionsByID   map[string][]nugetDeclaration
	central        string
	uncertain      bool
	lockPaths      []string
	truncated      bool
}

// Only direct, unconditional elements and literal values are modeled.
func parseNuGetSource(data []byte, index *nugetIndex) nugetSource {
	var out nugetSource
	if !index.spendLink(1 + len(data)/4096) {
		out.uncertain = true
		out.truncated = true
		return out
	}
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
		if !index.spendLink(1) {
			out.uncertain = true
			out.truncated = true
			break
		}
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
				out.truncated = true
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
			if parent == "version" || parent == "managepackageversionscentrally" || parent == "nugetlockfilepath" {
				out.uncertain = true
			}
			if n == "import" || n == "choose" || n == "target" || n == "sdk" || strings.HasPrefix(n, "custombefore") || strings.HasPrefix(n, "customafter") || n == "directorypackagespropspath" || n == "importdirectorypackagesprops" || n == "nugetlockfilepath" || n == "directorybuildpropspath" || n == "directorybuildtargetspath" {
				out.uncertain = true
			}
			if n == "globalpackagereference" || n == "packagedownload" {
				out.uncertain = true
			}
			if current != nil && parent == kind && n != "version" {
				current.uncertain = true
			}
			if n == "managepackageversionscentrally" && (depth != 3 || parent != "propertygroup") {
				out.uncertain = true
			}
			if n == "packagereference" || n == "packageversion" {
				if current != nil || depth != 3 {
					out.uncertain = true
				}
				v := nugetDeclaration{id: attrs["include"], version: attrs["version"], uncertain: cond || parent != "itemgroup"}
				if !resolutionrules.LiteralNuGetID(v.id) {
					// Invalid and unevaluated IDs (including MSBuild item
					// lists) cannot name a single package in the link table.
					v.id = ""
					out.uncertain = true
				}
				for key, value := range attrs {
					switch key {
					case "include":
					case "version":
						if strings.TrimSpace(value) == "" {
							v.uncertain = true
						}
					case "remove", "update":
						out.uncertain = true
					default:
						v.uncertain = true
					}
				}
				current = &v
				kind = n
			}
			if n == "version" || n == "versionoverride" || n == "managepackageversionscentrally" || n == "nugetlockfilepath" {
				text.Reset()
			}
		case xml.CharData:
			if len(stack) > 0 {
				n := stack[len(stack)-1]
				if n == "version" || n == "versionoverride" || n == "managepackageversionscentrally" || n == "nugetlockfilepath" {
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
				if current.version == "" || conditional[len(conditional)-1] {
					current.uncertain = true
				}
			}
			if n == "versionoverride" && current != nil {
				current.uncertain = true
			}
			if n == "nugetlockfilepath" {
				out.lockPaths = append(out.lockPaths, strings.TrimSpace(text.String()))
			}
			if n == "managepackageversionscentrally" {
				v := strings.TrimSpace(text.String())
				if v == "" || conditional[len(conditional)-1] || out.central != "" {
					out.uncertain = true
				}
				out.central = v
			}
			if (n == "packagereference" || n == "packageversion") && current != nil {
				if versiontext.Withhold(current.version) {
					current.version, current.uncertain = "", true
				}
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

func (a *adapterInventory) observeNuGetLinks(p *adapterPlan, project string, index *nugetIndex) {
	result := &mapdoc.NuGetLinks{RuleSet: mapdoc.NuGetLinksRuleSet, Status: "complete", Links: []mapdoc.NuGetLink{}}
	projectFile := a.files[project]
	if projectFile.Status != "complete" || p.inputs[project] == nil {
		return
	}
	src := a.nugetLinkSource(index, project)
	// All observed automatic imports other than the applicable central props are
	// potential sources of changes to items or management settings.
	centralPath := resolutionrules.NuGetCentralInput(project, func(candidate string) bool {
		if !p.inputs[candidate]["manifest-or-import"] {
			return false
		}
		f, ok := a.files[candidate]
		if !ok {
			return a.limits.missingStatus(candidate) != "missing"
		}
		return f.Status != "missing"
	})
	uncertain := index.unknownLockRedirect || src.uncertain || src.central != "" || len(src.versions) > 0 || len(index.paths[strings.ToLower(project+".user")]) > 0 || p.unit.Coverage.LocalInputs != "complete"
	for _, cfg := range index.directories[path.Dir(project)] {
		if cfg.role != "manifest-or-import" {
			if cfg.role == "toolchain-config" {
				uncertain = true
			}
			continue
		}
		if cfg.name != centralPath {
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
			uncertain = uncertain || central.uncertain || len(central.refs) > 0
		}
	}
	if len(src.refs) == 0 {
		// Unsupported global items can be the only package declarations.
		// Never invent project references for them.
		if src.uncertain || central.uncertain || len(central.refs) > 0 {
			result.Status = "partial"
			p.unit.NuGetLinks = result
		}
		return
	}
	p.unit.NuGetLinks = result
	// Retain declaration certainty independently from optional restore-lock evidence.
	declarationUncertain := uncertain
	locks := index.locks(project)
	lockPath := ""
	var lock *nugetLockObservation
	if len(locks) == 1 && index.owners[strings.ToLower(locks[0])] == 1 && len(index.paths[strings.ToLower(locks[0])]) == 1 && index.paths[strings.ToLower(locks[0])][0] == locks[0] {
		if p.inputs[locks[0]] == nil {
			result.Status = "partial"
			return
		}
		lockPath = locks[0]
		uncertain = uncertain || index.redirects[strings.ToLower(lockPath)]
		lock = a.files[lockPath].nugetLock
	} else if len(locks) > 0 {
		uncertain = true
	}
	// A lock is used only by its unique owner. Drop this index with the project.
	var entriesByID map[string][]nugetLockEntry
	if lock == nil || !lock.valid {
		uncertain = true
	} else {
		if !index.spendLink(len(lock.entries)) {
			result.Status = "partial"
			return
		}
		entriesByID = make(map[string][]nugetLockEntry)
		for _, e := range lock.entries {
			key := strings.ToLower(e.id)
			entriesByID[key] = append(entriesByID[key], e)
		}
	}
	appendLink := func(x mapdoc.NuGetLink) bool {
		// The link is left out when its text can hold a credential.
		if versiontext.Sensitive(x.PackageID) || versiontext.Sensitive(x.TargetGroup) || slices.ContainsFunc([]string{x.ReferenceVersion, x.CentralVersion, x.Requested, x.Resolved}, func(v string) bool {
			return versiontext.Sensitive(v) || versiontext.Withhold(v)
		}) {
			result.Status = "partial"
			return true
		}
		if len(result.Links) >= nugetLinkLimit || !index.retainLink(256+len(x.Project)+len(x.PackageID)+len(x.CentralPath)+len(x.LockPath)+len(x.TargetGroup)+len(x.Requested)+len(x.Resolved)+len(x.CentralVersion)+len(x.ReferenceVersion)) {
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
		if !index.spendLink(1) {
			result.Status = "partial"
			return
		}
		if lock != nil && !index.spendLink(len(lock.groups)) {
			result.Status = "partial"
			return
		}
		base := mapdoc.NuGetLink{Project: project, ReferencePath: project, PackageID: ref.id, ReferenceVersion: ref.version, CentralPath: centralPath, LockPath: lockPath, State: "indeterminate", Reason: "unmodeled_input"}
		if index.unknownLockRedirect {
			base.Reason = "unresolved_lock_redirect"
		} else if lockPath != "" && index.redirects[strings.ToLower(lockPath)] {
			base.Reason = "contested_lock_redirect"
		}
		if ref.id == "" {
			result.Status = "partial"
			continue
		}
		key := strings.ToLower(ref.id)
		matches := central.versionsByID[key]
		version := ref.version
		literalUncertain := declarationUncertain || ref.uncertain || refCounts[key] != 1
		if strings.EqualFold(central.central, "true") {
			if len(matches) == 1 {
				if len(matches[0].version) > 4096 {
					result.Status = "partial"
					continue
				}
				base.CentralVersion = matches[0].version
				literalUncertain = literalUncertain || matches[0].uncertain
				if version != "" {
					literalUncertain = true
				} else {
					version = matches[0].version
				}
			} else {
				literalUncertain = true
			}
		} else if central.central != "" && !strings.EqualFold(central.central, "false") {
			literalUncertain = true
		}
		if !resolutionrules.PlainNuGetVersion(version) {
			literalUncertain = true
		}
		localUncertain := uncertain || literalUncertain
		if lock == nil || !lock.valid || len(lock.groups) == 0 {
			if len(locks) == 0 && !literalUncertain {
				base.Reason = "lock_evidence_unavailable"
			}
			if !appendLink(base) {
				return
			}
			continue
		}
		entries := entriesByID[key]
		counts := map[string]int{}
		for _, e := range entries {
			counts[e.group]++
		}
		for _, group := range lock.groups {
			if counts[group] > 0 {
				continue
			}
			x := base
			x.TargetGroup = group
			if !localUncertain {
				x.State = "missing"
				x.Reason = ""
			}
			if !appendLink(x) {
				return
			}
		}
		for _, e := range entries {
			x := base
			x.TargetGroup = e.group
			x.Requested = e.requested
			x.Resolved = e.resolved
			if !localUncertain && counts[e.group] == 1 {
				x.State = resolutionrules.NuGetRequestComparison(version, e.requested)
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
	v := parseNuGetSource(f.Data, index)
	v.versionsByID = make(map[string][]nugetDeclaration)
	for _, declaration := range v.versions {
		key := strings.ToLower(declaration.id)
		v.versionsByID[key] = append(v.versionsByID[key], declaration)
	}
	index.links[name] = v
	return v
}

// Link observations have their own allowance so omitting optional link data
// cannot change ownership, fingerprints, or the adapter inventory budget.
func (i *nugetIndex) spendLink(steps int) bool {
	if steps > i.linkWork {
		return false
	}
	i.linkWork -= steps
	return true
}

func (i *nugetIndex) retainLink(size int) bool {
	if size > i.linkText || !i.spendLink(1) {
		return false
	}
	i.linkText -= size
	return true
}
