package providerjoin

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/packageevidence"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

type syftReport struct {
	Descriptor struct {
		Name, Version string
	} `json:"descriptor"`
	Source struct {
		Type string `json:"type"`
	} `json:"source"`
	Artifacts []struct {
		ID, Name, Version, Type, PURL string
		Locations                     []struct{ Path, AccessPath string } `json:"locations"`
	} `json:"artifacts"`
	ArtifactRelationships []struct{ Parent, Child, Type string } `json:"artifactRelationships"`
}

func ingestSyft(data []byte, in Input, limit int, key string) (Result, error) {
	var doc syftReport
	if !validPackageJSON(data, "syft") || decodeOne(data, &doc) != nil {
		return Result{}, fmt.Errorf("invalid Syft JSON envelope")
	}
	if doc.Artifacts == nil && in.reportTree != "" {
		return Result{}, fmt.Errorf("a bound Syft inventory requires an artifacts array")
	}
	// Preserve artifact order and cap every retained location and relationship.
	reached := len(doc.Artifacts) > limit
	doc.Artifacts = doc.Artifacts[:min(len(doc.Artifacts), limit)]
	remaining := limit - len(doc.Artifacts)
	for i := range doc.Artifacts {
		a := &doc.Artifacts[i]
		if len(a.Locations) > remaining {
			reached = true
			a.Locations = a.Locations[:remaining]
		}
		remaining -= len(a.Locations)
	}
	if len(doc.ArtifactRelationships) > remaining {
		reached = true
		doc.ArtifactRelationships = doc.ArtifactRelationships[:remaining]
	}
	provider := packageevidence.SafeText(doc.Descriptor.Name)
	if provider == "" {
		provider = "syft"
	}
	version := fallbackVersion(packageevidence.SafeText(doc.Descriptor.Version))
	b, reason := binding(in.Snapshot, reportIdentity{Tree: in.reportTree})
	tool := toolNode(provider, version, key, b, reason, nil)
	out := Result{Nodes: []mapdoc.Node{tool}}
	byArtifact := map[string]string{}
	artifactIDs := map[string]int{}
	for _, artifact := range doc.Artifacts {
		if artifact.ID != "" {
			artifactIDs[artifact.ID]++
		}
	}
	covered := []string{}
	observations := []syftPackageObservation{}
	ownerIndex := componentOwners(in.Nodes)
	duplicates := map[[32]byte]int{}
	if in.syftSlot == "" {
		in.syftSlot = key
	}
	for _, a := range doc.Artifacts {
		paths := []string{"."}
		invalidPath := false
		for _, loc := range a.Locations {
			p := loc.Path
			if p == "" {
				p = loc.AccessPath
			}
			clean, ok := cleanSyftPath(p, doc.Source.Type)
			if ok && loc.AccessPath != "" && loc.AccessPath != p {
				access, accessOK := cleanSyftPath(loc.AccessPath, doc.Source.Type)
				ok = accessOK && (access == clean || validNestedSyftPath(clean, access))
				clean = access
			}
			if ok {
				paths = append(paths, clean)
				covered = append(covered, clean)
			} else {
				invalidPath = true
			}
		}
		paths = compact(paths)
		// Attachment position keeps reports separate. Hash the producer record so
		// unrelated report changes do not rename this package; an ordinal only
		// distinguishes otherwise identical records within this attachment.
		record, _ := json.Marshal(a)
		fingerprint := sha256.Sum256(record)
		ordinal := duplicates[fingerprint]
		duplicates[fingerprint]++
		disc := fmt.Sprintf("syft:%s:%x:%d", in.syftSlot, fingerprint, ordinal)
		n := mapdoc.NewNode(mapdoc.NodePackage, paths, disc)
		name, versionText, typ := packageevidence.SafeText(a.Name), packageevidence.SafeText(a.Version), packageevidence.SafeText(a.Type)
		purl := packageURL(a.PURL)
		n.Name = name
		n.Properties = map[string]string{"package_type": typ}
		if versionText != "" {
			n.Properties["version"] = versionText
		}
		if purl != "" {
			n.Properties["purl"] = purl
		}
		n.Coverage = mapdoc.Coverage{Status: mapdoc.CoverageComplete}
		duplicateID := a.ID != "" && artifactIDs[a.ID] > 1
		if duplicateID {
			n.Coverage = mapdoc.Coverage{Status: mapdoc.CoveragePartial, Reasons: []string{"duplicate_component_reference"}}
		}
		withheld := name != a.Name || versionText != a.Version || typ != a.Type || (a.PURL != "" && purl == "")
		identityConflict := withheld || syftMavenIdentityConflict(purl, name, versionText) || syftMavenTypeConflict(purl, typ)
		if identityConflict {
			n.Coverage.Status = mapdoc.CoveragePartial
			n.Coverage.Reasons = append(n.Coverage.Reasons, "conflicting_component_identity")
		}
		if invalidPath {
			n.Coverage.Status = mapdoc.CoveragePartial
			n.Coverage.Reasons = append(n.Coverage.Reasons, "component_location_withheld_or_unconfined")
		}
		if reached {
			n.Coverage.Status = mapdoc.CoveragePartial
			n.Coverage.Reasons = append(n.Coverage.Reasons, "attachment_record_limit_reached")
		}
		n.Evidence = []mapdoc.Evidence{evidence(provider, version, paths[0], 0)}
		out.Nodes = append(out.Nodes, n)
		nodeIndex := len(out.Nodes) - 1
		if a.ID != "" && !duplicateID {
			byArtifact[a.ID] = n.ID
		}
		e := mapdoc.NewEdge(mapdoc.EdgeAnalyzedBy, n.ID, tool.ID, "")
		e.Coverage, e.Evidence = n.Coverage, n.Evidence
		out.Edges = append(out.Edges, e)
		assigned := map[string][]string{}
		if !invalidPath && !reached && !identityConflict && !duplicateID && b != BindingMismatch {
			var complete bool
			assigned, complete = occurrenceOwners(ownerIndex, paths)
			if !complete {
				out.Nodes[nodeIndex].Coverage.Status = mapdoc.CoveragePartial
				out.Nodes[nodeIndex].Coverage.Reasons = append(out.Nodes[nodeIndex].Coverage.Reasons, "component_unassigned")
			}
		}
		for _, owner := range sortedOwnerIDs(assigned) {
			locations := assigned[owner]

			associated := mapdoc.NewEdge(mapdoc.EdgePackagedIn, n.ID, owner, "provider_location")
			associated.Coverage = mapdoc.Coverage{Status: mapdoc.CoverageComplete}
			for _, p := range locations {
				associated.Evidence = append(associated.Evidence, evidence(provider, version, p, 0))
			}
			observations = append(observations, syftPackageObservation{nodeIndex: nodeIndex, key: syftPackageKey(typ, purl, name), owner: owner, evidence: associated.Evidence[0]})
			out.Edges = append(out.Edges, associated)
		}
	}
	for _, rel := range doc.ArtifactRelationships {
		parent, pok := byArtifact[rel.Parent]
		child, cok := byArtifact[rel.Child]
		if !pok || !cok {
			continue
		}
		var typ mapdoc.EdgeType
		switch strings.ToLower(rel.Type) {
		case "contains":
			typ = mapdoc.EdgePackagedIn
		case "dependency-of":
			typ = mapdoc.EdgeDependsOnLocal
		default:
			continue
		}
		e := mapdoc.NewEdge(typ, child, parent, "syft:"+rel.Type)
		e.Coverage = mapdoc.Coverage{Status: mapdoc.CoverageComplete}
		e.Evidence = []mapdoc.Evidence{evidence(provider, version, ".", 0)}
		out.Edges = append(out.Edges, e)
	}
	covered = compact(covered)
	if !reached {
		reconcileSyftRequirements(&out, in, b, observations)
	}
	ledgerReason := reason
	if reached {
		ledgerReason = "attachment_record_limit_reached"
	}
	out.Ledger = []CoverageEntry{{Tool: provider, ReportKind: "syft-json", Scope: ".", Binding: b, Ran: true, CoveredFiles: covered, State: coverageState(covered), Reason: ledgerReason}}
	return out, nil
}

func cleanSyftPath(value, sourceType string) (string, bool) {
	v := strings.ReplaceAll(strings.TrimSpace(value), "\\", "/")
	for segment := range strings.SplitSeq(v, "/") {
		if segment == ".." {
			return "", false
		}
	}
	if strings.Contains(v, ":") || !unambiguousEncodedPath(v) {
		return "", false
	}
	if strings.HasPrefix(v, "/") {
		if !strings.EqualFold(sourceType, "directory") {
			return "", false
		}
		v = strings.TrimPrefix(v, "/")
	}
	clean, ok := cleanReportPath(packageevidence.SafeText(v))
	return clean, ok && clean != "."
}

// Nested entries are attributed to the physical archive only when the source
// explicitly provides its outer path and the entry stays strictly inside it.
func validNestedSyftPath(nested, outer string) bool {
	switch strings.ToLower(path.Ext(outer)) {
	case ".jar", ".war", ".ear":
		entry, ok := strings.CutPrefix(nested, outer)
		entry = strings.TrimPrefix(entry, "!")
		return ok && len(entry) > 1 && entry[0] == '/'
	}
	return false
}

func coverageState(paths []string) string {
	if len(paths) == 0 {
		return "unknown"
	}
	return "covered_files_reported"
}

// Maven names and versions are case-sensitive. Other ecosystems keep their
// existing Syft identity conventions.
func syftMavenIdentityConflict(purl, name, version string) bool {
	if !strings.HasPrefix(purl, "pkg:maven/") {
		return false
	}
	body, _, _ := strings.Cut(strings.TrimPrefix(purl, "pkg:maven/"), "?")
	body, _, _ = strings.Cut(body, "#")
	coords, v, hasVersion := strings.Cut(body, "@")
	group, artifact, ok := strings.Cut(coords, "/")
	if !ok {
		return false
	}
	group, errGroup := url.PathUnescape(group)
	artifact, errArtifact := url.PathUnescape(artifact)
	v, errVersion := url.PathUnescape(v)
	if errGroup != nil || errArtifact != nil || errVersion != nil {
		return false
	}
	if name != "" && name != artifact && name != group+":"+artifact {
		return true
	}
	return version != "" && hasVersion && v != "" && v != version
}

func syftMavenTypeConflict(purl, typ string) bool {
	if purl == "" || typ == "" {
		return false
	}
	maven := strings.HasPrefix(purl, "pkg:maven/")
	switch strings.ToLower(typ) {
	case "java-archive":
		return !maven && !strings.HasPrefix(purl, "pkg:generic/")
	case "maven", "java", "gradle", "jenkins-plugin":
		return !maven
	default:
		return maven
	}
}
