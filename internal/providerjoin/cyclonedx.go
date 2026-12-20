package providerjoin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path"
	"strings"
	"unicode"

	"github.com/war-and-code/dircue/pkg/mapdoc"
)

// CycloneDX location observations are data, never filesystem paths to open.
type cycloneComponent struct {
	Type       string             `json:"type"`
	Name       string             `json:"name"`
	Version    string             `json:"version"`
	PURL       string             `json:"purl"`
	Ref        string             `json:"bom-ref"`
	Components []cycloneComponent `json:"components"`
	Evidence   struct {
		Occurrences []struct {
			Location string `json:"location"`
		} `json:"occurrences"`
	} `json:"evidence"`
}
type cycloneReport struct {
	BOMFormat   string             `json:"bomFormat"`
	SpecVersion string             `json:"specVersion"`
	Version     json.Number        `json:"version"`
	Components  []cycloneComponent `json:"components"`
}

// boundJSONDepth rejects deeply nested inputs before unmarshalling recursive structures.
func boundJSONDepth(data []byte, max int) error {
	d := json.NewDecoder(bytes.NewReader(stripBOM(data)))
	depth := 0
	for {
		t, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("invalid JSON")
		}
		if delim, ok := t.(json.Delim); ok {
			switch delim {
			case '{', '[':
				depth++
				if depth > max {
					return fmt.Errorf("CycloneDX nesting exceeds %d levels", max)
				}
			case '}', ']':
				depth--
			}
		}
	}
	return nil
}

func ingestCycloneDX(data []byte, in Input, limit int, key string) (Result, error) {
	if err := boundJSONDepth(data, 64); err != nil {
		return Result{}, err
	}
	var doc cycloneReport
	if err := decodeOne(data, &doc); err != nil {
		return Result{}, fmt.Errorf("invalid CycloneDX JSON envelope")
	}
	if doc.Components == nil && in.reportTree != "" {
		return Result{}, fmt.Errorf("a bound CycloneDX inventory requires a components array")
	}
	if doc.BOMFormat != "CycloneDX" || (doc.SpecVersion != "1.5" && doc.SpecVersion != "1.6") {
		return Result{}, fmt.Errorf("expected CycloneDX 1.5 or 1.6 JSON envelope")
	}
	// A CycloneDX serial number identifies the report, never the scanned source.
	b, reason := binding(in.Snapshot, reportIdentity{Tree: in.reportTree})
	tool := toolNode("cyclonedx", doc.SpecVersion, key, b, reason, nil)
	out := Result{Nodes: []mapdoc.Node{tool}}
	// Pre-index path ownership once. A scan of every node for each
	// occurrence multiplies two independently configurable input bounds.
	owners := make(map[string]string)
	for _, n := range in.Nodes {
		if n.Kind != mapdoc.NodeComponent {
			continue
		}
		for _, root := range n.Paths {
			if other, ok := owners[root]; ok && other != n.ID {
				owners[root] = ""
			} else {
				owners[root] = n.ID
			}
		}
	}
	flat := []cycloneComponent{}
	parents := []int{}
	reached := false
	var visit func([]cycloneComponent, int)
	visit = func(cs []cycloneComponent, parent int) {
		for _, c := range cs {
			if len(flat) >= limit {
				reached = true
				return
			}
			index := len(flat)
			flat = append(flat, c)
			parents = append(parents, parent)
			visit(c.Components, index)
			if reached {
				return
			}
		}
	}
	visit(doc.Components, -1)
	refs := map[string]int{}
	for _, c := range flat {
		if c.Ref != "" {
			refs[c.Ref]++
		}
	}
	covered := []string{}
	usedRecords := len(flat)
	for i, c := range flat {
		reasons := []string{"cyclonedx_component_scope_not_exhaustive"}
		if c.Ref != "" && refs[c.Ref] > 1 {
			reasons = append(reasons, "duplicate_component_reference")
		}
		name := safeCycloneField(c.Name)
		version := safeCycloneField(c.Version)
		typ := safeCycloneField(c.Type)
		purl := safeCyclonePURL(c.PURL)
		if c.PURL != "" && purl == "" {
			reasons = append(reasons, "package_url_withheld_or_invalid")
		}
		if purl != "" && cycloneIdentityConflict(purl, name, version) {
			reasons = append(reasons, "conflicting_component_identity")
		}
		paths := []string{}
		invalidPath := false
		for _, occ := range c.Evidence.Occurrences {
			if usedRecords >= limit {
				reached = true
				break
			}
			usedRecords++
			if p, ok := cleanReportPath(occ.Location); ok && safeCyclonePath(p) {
				paths = append(paths, p)
			} else {
				invalidPath = true
			}
		}
		paths = compact(paths)
		if len(paths) == 0 {
			paths = []string{"."}
			reasons = append(reasons, "component_location_unavailable")
		} else {
			covered = append(covered, paths...)
		}
		if invalidPath {
			reasons = append(reasons, "component_location_withheld_or_unconfined")
		}
		n := mapdoc.NewNode(mapdoc.NodePackage, paths, fmt.Sprintf("cyclonedx:%s:%d", key, i))
		n.Name = name
		n.Properties = map[string]string{"package_type": typ}
		if version != "" {
			n.Properties["version"] = version
		}
		if purl != "" {
			n.Properties["purl"] = purl
		}
		n.Coverage = mapdoc.Coverage{Status: mapdoc.CoveragePartial, Reasons: compact(reasons)}
		n.Evidence = []mapdoc.Evidence{evidence("cyclonedx", doc.SpecVersion, paths[0], 0)}
		out.Nodes = append(out.Nodes, n)
		e := mapdoc.NewEdge(mapdoc.EdgeAnalyzedBy, n.ID, tool.ID, "")
		e.Coverage = n.Coverage
		e.Evidence = n.Evidence
		out.Edges = append(out.Edges, e)
		if parents[i] >= 0 {
			parent := out.Nodes[parents[i]+1]
			nested := mapdoc.NewEdge(mapdoc.EdgePackagedIn, n.ID, parent.ID, "cyclonedx_nested_component")
			nested.Coverage = mapdoc.Coverage{Status: mapdoc.CoveragePartial, Reasons: []string{"provider_reported_nesting"}}
			nested.Evidence = n.Evidence
			out.Edges = append(out.Edges, nested)
		}
		// Do not attribute duplicate or contradictory identities. Location alone is
		// candidate attribution, and remains partial regardless of snapshot binding.
		owner := ""
		if b != BindingMismatch && !(c.Ref != "" && refs[c.Ref] > 1) && !cycloneIdentityConflict(purl, name, version) {
			owner = uniqueCycloneOwner(owners, paths)
		}
		if owner != "" {
			e := mapdoc.NewEdge(mapdoc.EdgePackagedIn, n.ID, owner, "provider_location")
			e.Coverage = mapdoc.Coverage{Status: mapdoc.CoveragePartial, Reasons: []string{"provider_location_is_candidate_attribution"}}
			e.Evidence = n.Evidence
			out.Edges = append(out.Edges, e)
		} else {
			out.Nodes[len(out.Nodes)-1].Coverage.Reasons = compact(append(out.Nodes[len(out.Nodes)-1].Coverage.Reasons, "component_unassigned"))
		}
	}
	covered = compact(covered)
	ledgerReason := reason
	if reached {
		ledgerReason = "attachment_record_limit_reached"
	}
	out.Ledger = []CoverageEntry{{Tool: "cyclonedx", ReportKind: "cyclonedx-json", Scope: ".", Binding: b, Ran: true, CoveredFiles: covered, State: coverageState(covered), Reason: ledgerReason}}
	return out, nil
}

func safeCycloneField(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 256 || strings.Contains(s, "://") || strings.ContainsAny(s, "\\\r\n\t") {
		return ""
	}
	low := strings.ToLower(s)
	for _, x := range []string{"password", "secret", "token", "apikey", "api_key", "authorization"} {
		if strings.Contains(low, x) {
			return ""
		}
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return ""
		}
	}
	return s
}
func safeCyclonePath(s string) bool {
	return safeCycloneField(s) != "" && !strings.Contains(s, "@") && !strings.ContainsAny(s, "?#")
}
func safeCyclonePURL(s string) string {
	base, query, hasQuery := strings.Cut(s, "?")
	if hasQuery {
		// Only preserve an explicit Maven artifact type. Arbitrary query
		// parameters can contain private endpoint or authentication data.
		typ, ok := strings.CutPrefix(query, "type=")
		if !ok || !strings.HasPrefix(base, "pkg:maven/") || typ == "" || len(typ) > 64 || strings.Trim(typ, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-_") != "" {
			return ""
		}
	}
	if safeCycloneField(s) == "" || !strings.HasPrefix(s, "pkg:") || strings.Contains(s, "#") {
		return ""
	}
	rest := strings.TrimPrefix(s, "pkg:")
	typ, tail, ok := strings.Cut(rest, "/")
	if !ok || typ == "" || tail == "" || strings.Contains(tail, ":") {
		return ""
	}
	decoded, err := url.PathUnescape(tail)
	if err != nil || safeCycloneField(decoded) == "" || strings.Contains(decoded, ":") {
		return ""
	}
	return s
}
func cycloneIdentityConflict(purl, name, version string) bool {
	if purl == "" {
		return false
	}
	purl, _, _ = strings.Cut(purl, "?")
	rest := strings.TrimPrefix(purl, "pkg:")
	_, tail, ok := strings.Cut(rest, "/")
	if !ok {
		return true
	}
	nv := []string{tail}
	if i := strings.LastIndex(tail, "@"); i >= 0 {
		nv = []string{tail[:i], tail[i+1:]}
	}
	decoded, err := url.PathUnescape(nv[0])
	if err != nil {
		return true
	}
	part := decoded
	if i := strings.LastIndex(part, "/"); i >= 0 {
		part = part[i+1:]
	}
	if name != "" && !strings.EqualFold(name, part) && !strings.EqualFold(name, decoded) {
		return true
	}
	if version != "" && len(nv) == 2 {
		v, err := url.PathUnescape(nv[1])
		if err != nil || v != version {
			return true
		}
	}
	return false
}
func uniqueCycloneOwner(index map[string]string, paths []string) string {
	owner := ""
	for _, p := range paths {
		if p == "." {
			return ""
		}
		for {
			if id, ok := index[p]; ok {
				if id == "" || owner != "" && owner != id {
					return ""
				}
				owner = id
				break
			}
			if p == "." {
				return ""
			}
			p = path.Dir(p)
		}
	}
	return owner
}
