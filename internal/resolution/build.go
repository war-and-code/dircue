package resolution

import (
	"encoding/hex"
	"path"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func IsInput(p string) bool { return path.Base(p) == "pom.xml" && declarations.IsManifest(p) }

// ValidPath reports whether a manifest path is portable and can be retained.
func ValidPath(p string) bool {
	return utf8.ValidString(p) && len(p) <= declarations.MaxStringBytes && !drivePrefix(p) && !strings.ContainsRune(p, 0) && p != "" && p != "." && !strings.Contains(p, "\\") && !strings.HasPrefix(p, "/") && path.Clean(p) == p && p != ".." && !strings.HasPrefix(p, "../")
}

// drivePrefix matches a directory such as "C:". The map format cannot tell it
// from an absolute Windows path.
func drivePrefix(p string) bool {
	return len(p) > 1 && p[1] == ':' && (p[0]|0x20) >= 'a' && (p[0]|0x20) <= 'z' && (len(p) == 2 || p[2] == '/')
}

// An empty field in the lookup index is a wildcard, never an exact match.
// Preserve the other known fields so an unrelated unresolved version does
// not disqualify every import in the repository.
type coordinate [3]string

func parseCoordinate(value string) coordinate {
	parts := strings.Split(value, ":")
	if len(parts) != 3 {
		return coordinate{}
	}
	return coordinate{resolutionrules.MavenCoordinatePart(parts[0], false), resolutionrules.MavenCoordinatePart(parts[1], false), resolutionrules.MavenCoordinatePart(parts[2], true)}
}

func (c coordinate) complete() bool { return c[0] != "" && c[1] != "" && c[2] != "" }

// Only omitted group and version fields inherit parent values. A POM
// without an artifact declaration cannot identify an import candidate.
func coordinates(p declarations.Project) (coordinate, bool) {
	var c, parent coordinate
	var group, artifact, version bool
	for _, r := range p.Requirements {
		if r.Condition != "" {
			continue
		}
		value := r.Value
		if r.State != "declared" {
			value = ""
		}
		switch r.Kind {
		case "maven-parent":
			parent = parseCoordinate(value)
		case "maven-groupId":
			group = true
			c[0] = resolutionrules.MavenCoordinatePart(value, false)
		case "maven-artifactId":
			artifact = true
			c[1] = resolutionrules.MavenCoordinatePart(value, false)
		case "maven-version":
			version = true
			c[2] = resolutionrules.MavenCoordinatePart(value, true)
		}
	}
	if !group {
		c[0] = parent[0]
	}
	if !version {
		c[2] = parent[2]
	}
	return c, artifact
}

// Check the seven possible partial keys in constant time per import.
func (c coordinate) mayMatch(unknown map[coordinate]bool) bool {
	if len(unknown) == 0 {
		return false
	}
	for mask := 1; mask < 8; mask++ {
		key := c
		for i := range key {
			if mask&(1<<i) != 0 {
				key[i] = ""
			}
		}
		if unknown[key] {
			return true
		}
	}
	return false
}

type projectLinks struct {
	owner                string
	competing            bool
	indegree             int
	local                []Relationship
	external             []ExternalReference
	reasons              []string
	membershipIncomplete bool
	textCost             int
}

// Index coordinates once so each import can distinguish unique matches from
// ambiguous or repository-only references without rescanning all projects.
func linkProjects(ids []string, ps map[string]declarations.Project, obs map[string]InputObservation, report *declarations.Report) map[string]*projectLinks {
	links := make(map[string]*projectLinks, len(ids))
	for _, id := range ids {
		links[id] = &projectLinks{}
	}
	if report != nil {
		for _, diag := range report.Diagnostics {
			if links[diag.Path] != nil {
				links[diag.Path].reasons = append(links[diag.Path].reasons, "declaration_incomplete")
				links[diag.Path].membershipIncomplete = true
			}
		}
	}
	coordinateIndex := map[coordinate][]string{}
	uncertain := map[coordinate]bool{}
	byProject := map[string]coordinate{}
	for _, id := range ids {
		c, hasArtifact := coordinates(ps[id])
		if c.complete() {
			byProject[id] = c
			coordinateIndex[c] = append(coordinateIndex[c], id)
		} else if hasArtifact {
			uncertain[c] = true
		}
	}
	for _, id := range ids {
		p, link := ps[id], links[id]
		if obs[id].MavenConfig {
			link.reasons = append(link.reasons, "maven_config_uninspected")
		}
		if p.MavenExtensions {
			link.reasons = append(link.reasons, "maven_extension_uninspected")
		}
		parentSeen := false
		var parent string
		var parentCoordinate coordinate
		for _, req := range p.Requirements {
			if req.Kind == "maven-parent" {
				parent = req.Value
				if req.State == "declared" && req.Condition == "" {
					parentCoordinate = parseCoordinate(parent)
				}
				break
			}
		}
		for _, r := range p.References {
			if r.Kind != "module" && r.Kind != "parent" {
				continue
			}
			kind := r.Kind
			if kind == "parent" {
				parentSeen = true
				// An omitted default path can lie outside the selected root or
				// be demonstrably absent. Neither permits reading outside the scan.
				if r.ImplicitParent && r.Condition == "" && parentCoordinate.complete() {
					if id == "pom.xml" || (r.State == "missing" && r.TargetStatus == "missing" && report.Coverage.OmittedFiles == 0) {
						reason := "repository_parent"
						if id == "pom.xml" {
							reason = "parent_outside_inventory"
						}
						link.external = append(link.external, ExternalReference{From: id, Kind: kind, Value: parent, Reason: reason})
						continue
					}
				}
			}
			target := r.Target
			reason := ""
			if r.Condition != "" || r.State == "unresolved" || r.State == "conditional" {
				reason = "conditional_or_unresolved_reference"
			} else if r.State == "missing" || links[target] == nil || obs[target].Status != "complete" {
				reason = "local_target_uninspected"
			} else if kind == "parent" && (!parentCoordinate.complete() || parentCoordinate != byProject[target]) {
				reason = "parent_coordinates_unconfirmed"
			}
			if reason != "" {
				value := r.Value
				if kind == "parent" {
					value = parent
				} else {
					link.membershipIncomplete = true
					if links[target] != nil {
						links[target].membershipIncomplete = true
						links[target].reasons = append(links[target].reasons, "module_ownership_unconfirmed")
					}
				}
				link.external = append(link.external, ExternalReference{From: id, Kind: kind, Value: value, Reason: reason})
				link.reasons = append(link.reasons, reason)
				continue
			}
			link.local = append(link.local, Relationship{From: id, To: target, Kind: kind, Evidence: r.Evidence})
			if kind == "module" {
				links[target].indegree++
			}
		}
		for _, r := range p.Requirements {
			if r.PotentialBOM {
				link.reasons = append(link.reasons, "conditional_or_unresolved_bom")
			}
			if r.PotentialSystem {
				link.reasons = append(link.reasons, "local_artifact_uninspected")
			}
			if r.Kind == "maven-parent" && !parentSeen {
				link.external = append(link.external, ExternalReference{From: id, Kind: "parent", Value: r.Value, Reason: "repository_parent"})
			}
			switch r.Kind {
			case "maven-dependency", "maven-managed-dependency":
				if r.SystemScope {
					continue
				}
				reason := "external_artifact"
				if r.PotentialSystem {
					reason = "external_or_system_artifact"
				}
				link.external = append(link.external, ExternalReference{From: id, Kind: r.Kind, Value: r.Value, Reason: reason})
			case "maven-plugin", "maven-managed-plugin":
				link.external = append(link.external, ExternalReference{From: id, Kind: r.Kind, Value: r.Value, Reason: "external_artifact"})
			}
			if r.Kind != "maven-bom-import" {
				continue
			}
			wanted := parseCoordinate(r.Value)
			targets := coordinateIndex[wanted]
			confirmed := wanted.complete() && r.Condition == "" && r.State == "declared"
			possible := confirmed && wanted.mayMatch(uncertain)
			if confirmed && !possible && len(targets) == 1 && obs[targets[0]].Status == "complete" {
				link.local = append(link.local, Relationship{From: id, To: targets[0], Kind: "bom-import", Evidence: r.Evidence})
			} else {
				link.external = append(link.external, ExternalReference{From: id, Kind: "bom-import", Value: r.Value, Reason: "external_or_unresolved_bom"})
				if len(targets) > 1 || possible && len(targets) == 1 {
					link.reasons = append(link.reasons, "ambiguous_bom_coordinates")
				} else if possible {
					link.reasons = append(link.reasons, "local_bom_coordinates_unresolved")
				}
				if len(targets) == 1 && obs[targets[0]].Status != "complete" {
					link.reasons = append(link.reasons, "local_bom_uninspected")
				}
				if !confirmed {
					link.reasons = append(link.reasons, "conditional_or_unresolved_bom")
				}
			}
		}
	}
	for _, id := range ids {
		link := links[id]
		cost := len(id)
		for _, ref := range link.external {
			cost += len(ref.From) + len(ref.Kind) + len(ref.Value) + len(ref.Reason)
		}
		for _, edge := range link.local {
			cost += len(edge.From) + len(edge.To) + len(edge.Kind) + len(edge.Evidence)
		}
		link.textCost = cost
	}
	return links
}

// assignOwners propagates roots in topological order. A shared subtree is
// visited once, even if many roots reach it. Nodes left with incoming edges
// are in or downstream of a cycle and cannot be assigned reliably.
func assignOwners(ids []string, links map[string]*projectLinks, remaining *int) ([]string, map[string][]string) {
	queue := make([]string, 0, len(ids))
	for _, id := range ids {
		if links[id].indegree == 0 {
			links[id].owner = id
			queue = append(queue, id)
		}
	}
	roots := queue
	for i := 0; i < len(queue); i++ {
		link := links[queue[i]]
		*remaining -= 1 + len(link.local)
		if *remaining < 0 {
			return nil, nil
		}
		for _, edge := range link.local {
			if edge.Kind != "module" {
				continue
			}
			child := links[edge.To]
			if child.owner == "" {
				child.owner = link.owner
			}
			child.competing = child.competing || link.competing || child.owner != link.owner
			child.indegree--
			if child.indegree == 0 {
				queue = append(queue, edge.To)
			}
		}
	}
	members := make(map[string][]string, len(roots))
	for _, id := range ids {
		link := links[id]
		if link.indegree == 0 && !link.competing {
			members[link.owner] = append(members[link.owner], id)
		}
	}
	return roots, members
}

// Build groups only unconditional module aggregation. Inheritance and BOM
// consumption add inputs, never merge otherwise independent invocation roots.
func Build(report *declarations.Report, observations []InputObservation, inventoryComplete bool, maxWork int) *Fragment {
	f := &Fragment{Version: Version, RuleSet: RuleSet, Units: []Unit{}, Unassigned: []Unassigned{}}
	obs := map[string]InputObservation{}
	for _, o := range observations {
		if !IsInput(o.Path) {
			continue
		}
		if !ValidPath(o.Path) {
			inventoryComplete = false
			continue
		}
		if old, ok := obs[o.Path]; ok && old != o {
			o.Status = "changed"
			o.SHA256 = ""
		}
		obs[o.Path] = o
	}
	ps := map[string]declarations.Project{}
	ids := []string{}
	if report == nil || report.Status == "skipped" || report.Coverage.OmittedDiagnostics > 0 {
		inventoryComplete = false
	}
	if report != nil {
		for _, p := range report.Projects {
			if p.Kind == "maven" && IsInput(p.ID) && ValidPath(p.ID) {
				if _, exists := ps[p.ID]; exists {
					continue
				}
				ps[p.ID] = p
				ids = append(ids, p.ID)
			}
		}
	}
	sort.Strings(ids)
	for candidate := range obs {
		if _, ok := ps[candidate]; !ok {
			inventoryComplete = false
		}
	}
	f.InventoryComplete = inventoryComplete
	links := linkProjects(ids, ps, obs, report)
	remaining := maxWork
	if remaining == 0 {
		remaining = DefaultWork
	}
	roots, rootMembers := assignOwners(ids, links, &remaining)
	limited := remaining < 0
	if !limited {
		for _, id := range ids {
			if links[id].indegree > 0 {
				f.Unassigned = append(f.Unassigned, Unassigned{Path: id, Reason: "aggregation_cycle"})
			} else if links[id].competing {
				f.Unassigned = append(f.Unassigned, Unassigned{Path: id, Reason: "competing_roots"})
			}
		}
	}
	// Charge shared parent and BOM evidence to each consumer.
	textBudget := declarations.MaxOutputBytes
	managementBudget := remaining
	managementText := declarations.MaxOutputBytes
	managementIndex, managementIndexCost := indexMavenManagement(ps)
	managementBudget -= managementIndexCost
	for _, root := range roots {
		if limited {
			break
		}
		u := Unit{
			ID: "maven:" + root, Ecosystem: "maven", Root: path.Dir(root),
			Members: []string{}, Inputs: []Input{}, ExternalReferences: []ExternalReference{},
			Relationships: []Relationship{}, ReasonCodes: []string{},
			Coverage: Coverage{LocalMembership: "complete", LocalInputs: "complete", ExternalInputs: "unknown"},
		}
		roles := map[string]map[string]bool{}
		seen := map[string]bool{}
		active := map[string]bool{}
		var add func(string, string)
		add = func(id, role string) {
			remaining--
			if remaining < 0 {
				limited = true
				return
			}
			if roles[id] == nil {
				roles[id] = map[string]bool{}
			}
			roles[id][role] = true
			if active[id] {
				u.ReasonCodes = append(u.ReasonCodes, "input_cycle")
				return
			}
			if seen[id] {
				return
			}
			seen[id] = true
			active[id] = true
			// Account for repeated consumption of the same highly connected parent.
			link := links[id]
			remaining -= len(link.external) + len(link.reasons) + len(link.local)
			textBudget -= link.textCost
			if remaining < 0 || textBudget < 0 {
				limited = true
				return
			}
			u.ExternalReferences = append(u.ExternalReferences, link.external...)
			u.ReasonCodes = append(u.ReasonCodes, link.reasons...)
			for _, r := range link.local {
				if r.Kind == "module" {
					continue
				}
				u.Relationships = append(u.Relationships, r)
				add(r.To, r.Kind)
				if limited {
					break
				}
			}
			active[id] = false
		}
		for _, id := range rootMembers[root] {
			if links[id].membershipIncomplete {
				u.Coverage.LocalMembership = "partial"
			}
			u.Members = append(u.Members, id)
			add(id, "manifest")
			if limited {
				break
			}
			for _, r := range links[id].local {
				if r.Kind != "module" {
					continue
				}
				u.Relationships = append(u.Relationships, r)
				target := links[r.To]
				if target.indegree > 0 {
					u.Coverage.LocalMembership = "partial"
					u.ReasonCodes = append(u.ReasonCodes, "aggregation_cycle")
				} else if target.competing {
					u.Coverage.LocalMembership = "partial"
					u.ReasonCodes = append(u.ReasonCodes, "competing_roots")
				}
			}
		}
		if !inventoryComplete {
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
				if in.Status == "complete" {
					in.Status = "invalid_digest"
				}
				u.Coverage.LocalInputs = "partial"
				u.ReasonCodes = append(u.ReasonCodes, "input_"+in.Status)
			}
			u.Inputs = append(u.Inputs, in)
		}
		sort.Slice(u.Inputs, func(i, j int) bool { return u.Inputs[i].Path < u.Inputs[j].Path })
		u.ReasonCodes = unique(u.ReasonCodes)
		u.Fingerprint = Fingerprint{Algorithm: "sha256", RuleSet: FingerprintRuleSet, Status: "partial"}
		if !limited && u.Coverage.LocalMembership == "complete" && u.Coverage.LocalInputs == "complete" {
			u.Fingerprint.Status = "complete"
			u.Fingerprint.Digest = mapdoc.ResolutionDigest(u.Inputs)
		}
		if limited {
			// The unfinished traversal may have retained an edge without its target input.
			u.MavenManagement = &mapdoc.MavenManagementObservation{Version: "1", Status: "partial", Declarations: []mapdoc.MavenManagementDeclaration{}, Reasons: []string{"resolution_limit"}}
		} else {
			addMavenManagement(&u, ps, managementIndex, &managementBudget, &managementText)
		}
		f.Units = append(f.Units, u)
	}
	for p := range obs {
		if _, ok := ps[p]; !ok {
			reason := "manifest_uninspected"
			if status := obs[p].Status; status != "" && status != "complete" {
				reason = "manifest_" + status
			}
			f.Unassigned = append(f.Unassigned, Unassigned{Path: p, Reason: reason})
		}
	}
	if limited {
		f.InventoryComplete = false
		accounted := map[string]bool{}
		for _, x := range f.Unassigned {
			accounted[x.Path] = true
		}
		for i := range f.Units {
			u := &f.Units[i]
			for _, member := range u.Members {
				accounted[member] = true
			}
			u.Coverage.LocalMembership = "partial"
			u.Coverage.LocalInputs = "partial"
			u.ReasonCodes = unique(append(u.ReasonCodes, "resolution_limit"))
			u.Fingerprint.Digest = ""
			u.Fingerprint.Status = "partial"
			if u.MavenManagement != nil {
				u.MavenManagement.Status = "partial"
				u.MavenManagement.Reasons = unique(append(u.MavenManagement.Reasons, "resolution_limit"))
			}
		}
		for _, id := range ids {
			if !accounted[id] {
				f.Unassigned = append(f.Unassigned, Unassigned{Path: id, Reason: "resolution_limit"})
			}
		}
	}
	sort.Slice(f.Unassigned, func(i, j int) bool { return f.Unassigned[i].Path < f.Unassigned[j].Path })
	return f
}

func unique(s []string) []string {
	slices.Sort(s)
	return slices.Compact(s)
}
