package targets

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func NormalizeLimits(l Limits) (Limits, error) {
	l = l.Defaults()
	if l.Rows < 1 || l.Rows > 65536 || l.HashBytes < 1 || l.HashBytes > 1<<30 || l.InspectionBytes < 1 || l.InspectionBytes > 256<<20 || l.InspectionFiles < 1 || l.InspectionFiles > 4096 || l.FileBytes < 1 || l.FileBytes > 64<<20 || l.OutputBytes < 4096 || l.OutputBytes > 64<<20 {
		return l, fmt.Errorf("target limits exceed supported bounds")
	}
	return l, nil
}
func validDigest(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32 && s == strings.ToLower(s)
}
func Validate(r *Report, d *mapdoc.Document) error {
	if r == nil {
		return fmt.Errorf("missing targets")
	}
	if r.Provider != "dircue-targets" || r.Version != Version && r.Version != "1.2.0" && r.Version != "1.1.0" && r.Version != "1.0.0" {
		return fmt.Errorf("unsupported target provider/version")
	}
	if normalized, err := NormalizeLimits(r.Limits); err != nil {
		return err
	} else if normalized != r.Limits {
		return fmt.Errorf("saved target limits require explicit values")
	}
	if len(r.Entries) > r.Limits.Rows || r.Coverage.Retained != int64(len(r.Entries)) || r.Coverage.Observed < r.Coverage.Retained || r.Coverage.Omitted < 0 || r.Coverage.HashBytes < 0 || r.Coverage.HashBytes > r.Limits.HashBytes || r.Coverage.InspectionBytes < 0 || r.Coverage.InspectionBytes > r.Limits.InspectionBytes {
		return fmt.Errorf("invalid target coverage")
	}
	if r.Coverage.Observed-r.Coverage.Retained != r.Coverage.Omitted {
		return fmt.Errorf("target observed/retained/omitted counts disagree")
	}
	for _, status := range []string{r.Coverage.Enumeration, r.Coverage.Identity, r.Coverage.Inspection} {
		if status != "complete" && status != "partial" && status != "unavailable" {
			return fmt.Errorf("invalid target coverage status")
		}
	}
	if r.Status != "complete" && r.Status != "partial" {
		return fmt.Errorf("invalid target status")
	}
	if r.Status == "complete" && (r.Coverage.Enumeration != "complete" || r.Coverage.Identity != "complete" || r.Coverage.Inspection != "complete" || len(r.Omissions) > 0) {
		return fmt.Errorf("complete target report has coverage gaps")
	}
	if len(r.Omissions) > 64 {
		return fmt.Errorf("too many target omission codes")
	}
	remaining := r.Coverage.Omitted
	for k, n := range r.Omissions {
		if k == "" || !safeCode(k) {
			return fmt.Errorf("invalid target omission code")
		}
		if n <= 0 {
			return fmt.Errorf("invalid target omission count")
		}
		if countsCandidates(k) {
			if n > remaining {
				return fmt.Errorf("target omissions exceed observed count")
			}
			remaining -= n
		}
		if k != "association_limit" && r.Coverage.Enumeration == "complete" {
			return fmt.Errorf("complete target enumeration has scope omissions")
		}
	}
	if remaining != 0 {
		return fmt.Errorf("missing target omission reasons")
	}
	var hashBytes, inspectionBytes int64
	inspectedFiles := 0
	seen := map[string]bool{}
	parents := map[string]Entry{}
	for _, e := range r.Entries {
		parents[e.ID] = e
	}
	units := map[string]bool{}
	memberUnits := map[string]map[string]bool{}
	components := map[string]bool{}
	if d != nil {
		for _, n := range d.Nodes {
			if n.Kind == mapdoc.NodeComponent {
				components[n.ID] = true
			}
		}
	}
	if d != nil && d.ResolutionUnits != nil {
		for _, u := range d.ResolutionUnits.Units {
			units[u.ID] = true
			memberUnits[u.ID] = map[string]bool{}
			for _, m := range u.Members {
				memberUnits[u.ID][m] = true
			}
		}
	}
	for _, e := range r.Entries {
		if e.Identity.Status != "complete" && r.Coverage.Identity == "complete" {
			return fmt.Errorf("complete identity coverage has unobserved entries")
		}
		if e.Inspection.Status != "complete" && r.Coverage.Inspection == "complete" && (r.Version != Version || ArtifactInspectable(e.Kind)) {
			return fmt.Errorf("complete inspection coverage has uninspected entries")
		}
		if !safeCode(e.Inspection.Reason) || len(e.Roles) > 32 || len(e.Associations) > maxAssociations {
			return fmt.Errorf("invalid target evidence bounds")
		}
		for _, role := range e.Roles {
			if !safeCode(role) {
				return fmt.Errorf("invalid target role")
			}
		}
		switch e.Kind {
		case "archive", "compiled_artifact", "manifest", "executable", "container_definition", "oci_layout", "oci_component":
		default:
			return fmt.Errorf("unsupported target kind")
		}
		if r.Version == Version {
			if !ArtifactInspectable(e.Kind) {
				if e.Inspection.Status != "unsupported" || e.Inspection.Reason != "not_artifact_format" || e.Inspection.Metadata != nil {
					return fmt.Errorf("invalid non-artifact inspection")
				}
			} else if e.Inspection.Reason == "not_artifact_format" {
				return fmt.Errorf("artifact inspection cannot be marked inapplicable")
			}
		}
		switch e.Inspection.Status {
		case "complete", "partial", "uninspected", "unsupported", "unreadable":
		default:
			return fmt.Errorf("invalid target inspection status")
		}
		if e.Kind == "container_definition" && e.ContextCoverage != "unknown" {
			return fmt.Errorf("missing container context coverage")
		}
		if e.Kind != "container_definition" && e.ContextCoverage != "" {
			return fmt.Errorf("context coverage on non-container")
		}
		if r.Version == Version && r.Coverage.Enumeration == "complete" && e.Kind == "oci_component" {
			marker, ok := OCIMarker(e.Path)
			layout, found := parents[ID(marker, e.ParentArchive)]
			if !ok || !found || layout.Kind != "oci_layout" {
				return fmt.Errorf("OCI component lacks layout marker")
			}
		}
		if !safePath(e.Path) {
			return fmt.Errorf("invalid target path")
		}
		if e.ParentArchive != "" {
			p, ok := parents[e.ParentArchive]
			if !ok || p.Kind != "archive" || p.Membership == "unknown" || p.Membership == "" {
				return fmt.Errorf("invalid enclosing archive")
			}
		}
		for p, depth := e.ParentArchive, 0; p != ""; depth++ {
			if depth >= 16 || p == e.ID {
				return fmt.Errorf("cyclic or excessive archive nesting")
			}
			parent, ok := parents[p]
			if !ok {
				return fmt.Errorf("dangling archive parent")
			}
			p = parent.ParentArchive
		}
		if e.Membership != "" && e.Membership != "unknown" && e.Membership != "partial" && e.Membership != "complete" {
			return fmt.Errorf("invalid membership")
		}
		if (e.Kind == "archive" || e.Kind == "oci_layout") && e.Membership == "" {
			return fmt.Errorf("missing container membership coverage")
		}
		if e.Membership != "" && e.Kind != "archive" && e.Kind != "oci_layout" {
			return fmt.Errorf("membership on non-container")
		}
		if e.ID != ID(e.Path, e.ParentArchive) || seen[e.ID] || e.Size < 0 || e.Identity.Bytes < 0 || e.Identity.Bytes > e.Size {
			return fmt.Errorf("invalid target identity for %q", e.Path)
		}
		seen[e.ID] = true
		switch e.Identity.Status {
		case "complete":
			if !validDigest(e.Identity.SHA256) || e.Identity.PrefixSHA256 != "" || e.Identity.Bytes != e.Size {
				return fmt.Errorf("invalid complete target digest")
			}
		case "prefix":
			if !validDigest(e.Identity.PrefixSHA256) || e.Identity.SHA256 != "" || e.Identity.Bytes >= e.Size {
				return fmt.Errorf("invalid prefix target digest")
			}
		case "unreadable", "uninspected":
			if e.Identity.SHA256 != "" || e.Identity.PrefixSHA256 != "" || e.Identity.Bytes != 0 {
				return fmt.Errorf("unobserved target has digest")
			}
		default:
			return fmt.Errorf("invalid target identity status")
		}
		hashBytes += e.Identity.Bytes
		if e.Identity.Bytes > r.Limits.FileBytes || hashBytes > r.Coverage.HashBytes {
			return fmt.Errorf("target identity exceeds admitted bytes")
		}
		if e.Inspection.Metadata == nil && (e.Inspection.Status == "complete" || e.Inspection.Status == "partial" || e.Membership == "complete") {
			return fmt.Errorf("missing target metadata")
		}
		if e.Inspection.Metadata != nil {
			o := e.Inspection.Metadata
			if o.WithheldFields < 0 || o.Status == "complete" && o.WithheldFields != 0 {
				return fmt.Errorf("inconsistent target metadata withholding")
			}
			if !safeCode(o.Format) || !safeCode(o.Status) || len(o.Diagnostics) > 128 {
				return fmt.Errorf("invalid metadata codes")
			}
			for _, code := range o.Diagnostics {
				if !safeCode(code) || code == "fields_withheld" && o.WithheldFields == 0 {
					return fmt.Errorf("invalid metadata diagnostic")
				}
			}
			if o.Path != e.Path || o.Size != e.Size || o.BytesRead < 0 || o.BytesRead > e.Size || o.BytesRead > 16<<20 || len(o.Facts) > 1024 || o.Status != e.Inspection.Status || (o.ReadScope != "complete" && o.ReadScope != "prefix") || !validDigest(o.SHA256) || (o.ReadScope == "complete" && o.BytesRead != o.Size) || (o.ReadScope == "prefix" && o.BytesRead >= o.Size) {
				return fmt.Errorf("invalid target metadata extent")
			}
			inspectedFiles++
			inspectionBytes += o.BytesRead
			if o.BytesRead > r.Limits.FileBytes || inspectionBytes > r.Coverage.InspectionBytes || inspectedFiles > r.Limits.InspectionFiles {
				return fmt.Errorf("target inspection exceeds admitted budget")
			}
			if e.Membership == "complete" && o.ReadScope != "complete" {
				return fmt.Errorf("incomplete archive extent")
			}
			if e.Identity.Bytes == o.BytesRead && (e.Identity.SHA256 != "" && e.Identity.SHA256 != o.SHA256 || e.Identity.PrefixSHA256 != "" && e.Identity.PrefixSHA256 != o.SHA256) {
				return fmt.Errorf("conflicting target digest for matching extent")
			}
			for _, f := range o.Facts {
				if !safeFactValue(f.Kind) || !safeFactValue(f.Name) || !safeFactValue(f.Version) || !safeFactValue(f.Source) {
					return fmt.Errorf("unsafe target metadata")
				}
			}
		}
		assoc := map[Association]bool{}
		for _, a := range e.Associations {
			if !a.validReferences() || assoc[a] {
				return fmt.Errorf("invalid or duplicate target association")
			}
			assoc[a] = true
			switch a.Relation {
			case "local_input", "declared_local_reference", "scope_hint":
			default:
				return fmt.Errorf("invalid target relation")
			}
			if d != nil && a.MemberID != "" && a.UnitID != "" && !memberUnits[a.UnitID][a.MemberID] {
				return fmt.Errorf("target association refers to unknown unit member")
			}
			if d != nil && a.ComponentID != "" && !components[a.ComponentID] {
				return fmt.Errorf("target association refers to unknown component")
			}
			if d != nil && a.UnitID != "" && !units[a.UnitID] {
				return fmt.Errorf("target association refers to unknown unit")
			}
		}
	}
	b, _ := json.Marshal(r)
	if len(b) > r.Limits.OutputBytes {
		return fmt.Errorf("targets exceed output byte bound")
	}
	return nil
}

func safeFactValue(v string) bool {
	if !utf8.ValidString(v) || v != "" && (v[0] == ' ' || v[len(v)-1] == ' ') {
		return false
	}
	if strings.Contains(v, "://") || strings.ContainsAny(v, "?@#&=\\") || strings.Contains(v, "..") {
		return false
	}
	for _, c := range v {
		if unicode.IsControl(c) || c != ' ' && unicode.IsSpace(c) {
			return false
		}
	}
	return len(v) <= 1024
}

func safeCode(s string) bool {
	if len(s) > 128 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
