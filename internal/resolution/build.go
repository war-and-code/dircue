package resolution

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"path"
	"sort"
	"strings"

	"github.com/war-and-code/dircue/internal/declarations"
)

func IsInput(p string) bool { return path.Base(p) == "pom.xml" }
func validPath(p string) bool {
	return p != "" && p != "." && !strings.Contains(p, "\\") && !strings.HasPrefix(p, "/") && path.Clean(p) == p && p != ".." && !strings.HasPrefix(p, "../")
}
func value(p declarations.Project, kind string) string {
	for _, r := range p.Requirements {
		if r.Kind == kind && r.Condition == "" && r.State != "unresolved" {
			return r.Value
		}
	}
	return ""
}
func coordinates(p declarations.Project) string {
	g, v := value(p, "maven-groupId"), value(p, "maven-version")
	parent := strings.Split(value(p, "maven-parent"), ":")
	if len(parent) == 3 {
		if g == "" {
			g = parent[0]
		}
		if v == "" {
			v = parent[2]
		}
	}
	return g + ":" + value(p, "maven-artifactId") + ":" + v
}
func literal(s string) bool {
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" || strings.Contains(p, "${") {
			return false
		}
	}
	return true
}

// Build groups only unconditional module aggregation. Inheritance and BOM
// consumption add inputs, never merge otherwise independent invocation roots.
func Build(report *declarations.Report, observations []InputObservation, inventoryComplete bool) *Fragment {
	f := &Fragment{Version: Version, RuleSet: RuleSet, InventoryComplete: inventoryComplete, Units: []Unit{}, Unassigned: []Unassigned{}}
	obs := map[string]InputObservation{}
	candidates := map[string]bool{}
	for _, o := range observations {
		if !validPath(o.Path) {
			continue
		}
		if IsInput(o.Path) {
			candidates[o.Path] = true
		}
		if old, ok := obs[o.Path]; ok && old != o {
			o.Status = "changed"
			o.SHA256 = ""
		}
		obs[o.Path] = o
	}
	ps := map[string]declarations.Project{}
	ids := []string{}
	if report != nil {
		for _, p := range report.Projects {
			if p.Kind == "maven" && validPath(p.ID) {
				if _, exists := ps[p.ID]; exists {
					continue
				}
				ps[p.ID] = p
				candidates[p.ID] = true
				ids = append(ids, p.ID)
			}
		}
	}
	sort.Strings(ids)
	for candidate := range candidates {
		if _, ok := ps[candidate]; !ok {
			inventoryComplete = false
		}
	}
	f.InventoryComplete = inventoryComplete
	children := map[string][]string{}
	indegree := map[string]int{}
	local := map[string][]Relationship{}
	external := map[string][]ExternalReference{}
	reasons := map[string][]string{}
	coordinateIndex := map[string][]string{}
	for _, id := range ids {
		c := coordinates(ps[id])
		if literal(c) {
			coordinateIndex[c] = append(coordinateIndex[c], id)
		}
	}
	for _, id := range ids {
		p := ps[id]
		parentSeen := false
		for _, r := range p.References {
			if r.Kind != "module" && r.Kind != "parent" {
				continue
			}
			kind := r.Kind
			if kind == "parent" {
				parentSeen = true
			}
			target := r.Target
			if kind == "module" && target != "" && path.Ext(target) != ".xml" {
				target = path.Join(target, "pom.xml")
			}
			reason := ""
			if r.Condition != "" || r.State == "conditional" || r.State == "unresolved" {
				reason = "conditional_or_unresolved_reference"
			} else if _, ok := ps[target]; !ok {
				reason = "local_target_uninspected"
			} else if o, ok := obs[target]; !ok || o.Status != "complete" {
				reason = "local_target_uninspected"
			} else if kind == "parent" && (!literal(value(p, "maven-parent")) || value(p, "maven-parent") != coordinates(ps[target])) {
				reason = "parent_coordinates_unconfirmed"
			}
			if reason != "" {
				external[id] = append(external[id], ExternalReference{id, kind, referenceValue(p, r), reason})
				reasons[id] = append(reasons[id], reason)
				continue
			}
			local[id] = append(local[id], Relationship{id, target, kind, r.Evidence})
			if kind == "module" {
				children[id] = append(children[id], target)
				indegree[target]++
			}
		}
		for _, r := range p.Requirements {
			if r.Kind == "maven-parent" && !parentSeen {
				external[id] = append(external[id], ExternalReference{id, "parent", r.Value, "repository_parent"})
			}
			if r.Kind == "maven-dependency" || r.Kind == "maven-managed-dependency" || r.Kind == "maven-plugin" {
				external[id] = append(external[id], ExternalReference{id, r.Kind, r.Value, "external_artifact"})
			}
			if r.Kind != "maven-bom-import" {
				continue
			}
			targets := coordinateIndex[r.Value]
			if literal(r.Value) && r.Condition == "" && r.State != "unresolved" && len(targets) == 1 && obs[targets[0]].Status == "complete" {
				local[id] = append(local[id], Relationship{id, targets[0], "bom-import", r.Evidence})
			} else {
				external[id] = append(external[id], ExternalReference{id, "bom-import", r.Value, "external_or_unresolved_bom"})
				if len(targets) > 1 {
					reasons[id] = append(reasons[id], "ambiguous_bom_coordinates")
				}
				if len(targets) == 1 && obs[targets[0]].Status != "complete" {
					reasons[id] = append(reasons[id], "local_bom_uninspected")
				}
				if !literal(r.Value) || r.Condition != "" || r.State == "unresolved" {
					reasons[id] = append(reasons[id], "conditional_or_unresolved_bom")
				}
			}
		}
	}
	roots := []string{}
	for _, id := range ids {
		if indegree[id] == 0 {
			roots = append(roots, id)
		}
	}
	// Bound both traversal work and retained membership/input evidence. Sharing
	// never permits an adversarial forest to multiply output without limit.
	work := 0
	const maxWork = 100000
	limited := false
	charge := func() bool {
		work++
		if work > maxWork {
			limited = true
			return false
		}
		return true
	}
	cycleRoots := map[string]bool{}
	ownership := map[string][]string{}
	rootMembers := map[string][]string{}
	for _, root := range roots {
		seen := map[string]bool{}
		visiting := map[string]bool{}
		var visit func(string)
		visit = func(id string) {
			if !charge() {
				return
			}
			if visiting[id] {
				cycleRoots[root] = true
				return
			}
			if seen[id] {
				return
			}
			seen[id] = true
			visiting[id] = true
			ownership[id] = append(ownership[id], root)
			rootMembers[root] = append(rootMembers[root], id)
			for _, c := range children[id] {
				visit(c)
				if limited {
					break
				}
			}
			visiting[id] = false
		}
		visit(root)
	}
	for _, id := range ids {
		if len(ownership[id]) == 0 {
			reason := "aggregation_cycle"
			if limited {
				reason = "resolution_limit"
			}
			f.Unassigned = append(f.Unassigned, Unassigned{id, reason})
		} else if len(ownership[id]) > 1 {
			f.Unassigned = append(f.Unassigned, Unassigned{id, "competing_roots"})
		}
	}
	for _, root := range roots {
		u := Unit{ID: "maven:" + root, Ecosystem: "maven", Root: path.Dir(root), Members: []string{}, Inputs: []Input{}, ExternalReferences: []ExternalReference{}, Relationships: []Relationship{}, ReasonCodes: []string{}, Coverage: Coverage{"complete", "complete", "unknown"}}
		roles := map[string]map[string]bool{}
		seen := map[string]bool{}
		active := map[string]bool{}
		var add func(string, string)
		add = func(id, role string) {
			if !charge() {
				u.Coverage.LocalInputs = "partial"
				return
			}
			if roles[id] == nil {
				roles[id] = map[string]bool{}
			}
			roles[id][role] = true
			if active[id] {
				u.ReasonCodes = append(u.ReasonCodes, "input_cycle")
				u.Coverage.LocalInputs = "partial"
				return
			}
			if seen[id] {
				return
			}
			seen[id] = true
			active[id] = true
			u.ExternalReferences = append(u.ExternalReferences, external[id]...)
			u.ReasonCodes = append(u.ReasonCodes, reasons[id]...)
			for _, r := range local[id] {
				if r.Kind == "module" {
					continue
				}
				u.Relationships = append(u.Relationships, r)
				add(r.To, r.Kind)
			}
			active[id] = false
		}
		for _, id := range rootMembers[root] {
			if !charge() {
				u.Coverage.LocalMembership = "partial"
				break
			}
			if len(ownership[id]) != 1 {
				u.Coverage.LocalMembership = "partial"
				u.ReasonCodes = append(u.ReasonCodes, "competing_roots")
				continue
			}
			u.Members = append(u.Members, id)
			add(id, "manifest")
			for _, r := range local[id] {
				if r.Kind == "module" {
					u.Relationships = append(u.Relationships, r)
				}
			}
		}
		if cycleRoots[root] {
			u.Coverage.LocalMembership = "partial"
			u.ReasonCodes = append(u.ReasonCodes, "aggregation_cycle")
		}
		if limited {
			u.Coverage.LocalInputs = "partial"
			u.ReasonCodes = append(u.ReasonCodes, "resolution_limit")
		}
		if !inventoryComplete || limited || report == nil || report.Status != "complete" {
			u.Coverage.LocalMembership = "partial"
			u.ReasonCodes = append(u.ReasonCodes, "inventory_incomplete")
		}
		if len(u.ReasonCodes) > 0 {
			u.Coverage.LocalInputs = "partial"
		}
		for id, rs := range roles {
			o, ok := obs[id]
			if !ok {
				o = InputObservation{Path: id, Status: "uninspected"}
			}
			in := Input{Path: id, Roles: []string{}, Status: o.Status}
			for role := range rs {
				in.Roles = append(in.Roles, role)
			}
			sort.Strings(in.Roles)
			decoded, err := hex.DecodeString(o.SHA256)
			if o.Status == "complete" && err == nil && len(decoded) == 32 {
				in.SHA256 = strings.ToLower(o.SHA256)
			} else {
				in.Status = o.Status
				if in.Status == "complete" {
					in.Status = "invalid_digest"
				}
				u.Coverage.LocalInputs = "partial"
				u.ReasonCodes = append(u.ReasonCodes, "input_"+in.Status)
			}
			u.Inputs = append(u.Inputs, in)
		}
		sort.Strings(u.Members)
		sort.Slice(u.Inputs, func(i, j int) bool { return u.Inputs[i].Path < u.Inputs[j].Path })
		sort.Slice(u.Relationships, func(i, j int) bool {
			a, b := u.Relationships[i], u.Relationships[j]
			return a.From+"\x00"+a.Kind+"\x00"+a.To < b.From+"\x00"+b.Kind+"\x00"+b.To
		})
		sort.Slice(u.ExternalReferences, func(i, j int) bool {
			a, b := u.ExternalReferences[i], u.ExternalReferences[j]
			return a.From+"\x00"+a.Kind+"\x00"+a.Value < b.From+"\x00"+b.Kind+"\x00"+b.Value
		})
		u.ReasonCodes = unique(u.ReasonCodes)
		u.Fingerprint = Fingerprint{Algorithm: "sha256", RuleSet: FingerprintRuleSet, Status: "partial"}
		if u.Coverage.LocalMembership == "complete" && u.Coverage.LocalInputs == "complete" {
			u.Fingerprint.Status = "complete"
			u.Fingerprint.Digest = Digest(u.Inputs)
		}
		f.Units = append(f.Units, u)
	}
	for p := range candidates {
		if _, ok := ps[p]; !ok {
			f.Unassigned = append(f.Unassigned, Unassigned{p, "manifest_uninspected"})
		}
	}
	if limited {
		f.InventoryComplete = false
		for i := range f.Units {
			u := &f.Units[i]
			u.Coverage.LocalMembership = "partial"
			u.Coverage.LocalInputs = "partial"
			u.ReasonCodes = unique(append(u.ReasonCodes, "resolution_limit"))
			u.Fingerprint.Digest = ""
			u.Fingerprint.Status = "partial"
		}
	}
	sort.Slice(f.Unassigned, func(i, j int) bool { return f.Unassigned[i].Path < f.Unassigned[j].Path })
	return f
}
func unique(s []string) []string {
	sort.Strings(s)
	out := []string{}
	for _, v := range s {
		if len(out) == 0 || out[len(out)-1] != v {
			out = append(out, v)
		}
	}
	return out
}

// Digest hashes the ASCII domain followed by sorted unique UTF-8 paths, each
// framed with its unsigned big-endian uint64 byte length, followed by the raw
// 32-byte SHA-256 content digest. Roles do not alter the digest.
func Digest(inputs []Input) string {
	pairs := map[string]string{}
	for _, in := range inputs {
		if prior, ok := pairs[in.Path]; ok && prior != in.SHA256 {
			return ""
		}
		pairs[in.Path] = in.SHA256
	}
	paths := []string{}
	for p := range pairs {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	h := sha256.New()
	h.Write([]byte("dircue-resolution-inputs\x00" + FingerprintRuleSet + "\x00"))
	var n [8]byte
	for _, p := range paths {
		b, err := hex.DecodeString(pairs[p])
		if !validPath(p) || err != nil || len(b) != 32 {
			return ""
		}
		binary.BigEndian.PutUint64(n[:], uint64(len([]byte(p))))
		h.Write(n[:])
		h.Write([]byte(p))
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func referenceValue(p declarations.Project, r declarations.Reference) string {
	if r.Kind == "parent" {
		for _, q := range p.Requirements {
			if q.Kind == "maven-parent" {
				return q.Value
			}
		}
	}
	return r.Value
}
