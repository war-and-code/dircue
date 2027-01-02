// Package targets retains bounded, independently identified generation inputs.
package targets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/artifacts"
	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/formats"
	"github.com/war-and-code/dircue/v2/internal/projects"
)

const Version = "1.3.0"
const outputReserve = 1536

type Limits struct {
	Rows            int   `json:"rows"`
	HashBytes       int64 `json:"hash_bytes"`
	InspectionBytes int64 `json:"inspection_bytes"`
	InspectionFiles int   `json:"inspection_files"`
	FileBytes       int64 `json:"file_bytes"`
	OutputBytes     int   `json:"output_bytes"`
}

func (l Limits) Defaults() Limits {
	if l.Rows == 0 {
		l.Rows = 4096
	}
	if l.HashBytes == 0 {
		l.HashBytes = 32 << 20
	}
	if l.InspectionBytes == 0 {
		l.InspectionBytes = 16 << 20
	}
	if l.InspectionFiles == 0 {
		l.InspectionFiles = 32
	}
	if l.FileBytes == 0 {
		l.FileBytes = 16 << 20
	}
	if l.OutputBytes == 0 {
		l.OutputBytes = 8 << 20
	}
	return l
}

type Coverage struct {
	Enumeration     string `json:"enumeration"`
	Identity        string `json:"identity"`
	Inspection      string `json:"inspection"`
	Observed        int64  `json:"observed"`
	Retained        int64  `json:"retained"`
	Omitted         int64  `json:"omitted"`
	HashBytes       int64  `json:"hash_bytes"`
	InspectionBytes int64  `json:"inspection_bytes"`
}
type Identity struct {
	Status       string `json:"status"`
	SHA256       string `json:"sha256,omitempty"`
	PrefixSHA256 string `json:"prefix_sha256,omitempty"`
	Bytes        int64  `json:"bytes"`
}
type Inspection struct {
	Status   string                 `json:"status"`
	Reason   string                 `json:"reason,omitempty"`
	Metadata *artifacts.Observation `json:"metadata,omitempty"`
}
type Association struct {
	UnitID      string `json:"unit_id,omitempty"`
	ComponentID string `json:"component_id,omitempty"`
	MemberID    string `json:"member_id,omitempty"`
	Relation    string `json:"relation"`
	Evidence    string `json:"evidence"`
}
type Entry struct {
	ID              string        `json:"id"`
	Path            string        `json:"path"`
	Kind            string        `json:"kind"`
	Size            int64         `json:"size"`
	ParentArchive   string        `json:"parent_archive,omitempty"`
	Roles           []string      `json:"roles"`
	Associations    []Association `json:"associations"`
	Identity        Identity      `json:"identity"`
	Inspection      Inspection    `json:"inspection"`
	Membership      string        `json:"membership,omitempty"`
	ContextCoverage string        `json:"context_coverage,omitempty"`
}
type Report struct {
	Provider       string           `json:"provider"`
	Version        string           `json:"version"`
	Status         string           `json:"status"`
	Limits         Limits           `json:"limits"`
	Coverage       Coverage         `json:"coverage"`
	Entries        []Entry          `json:"entries"`
	Omissions      map[string]int64 `json:"omissions"`
	retainedBytes  int
	inspectedFiles int
}

func Kind(p string, executable bool) string {
	b := strings.ToLower(path.Base(p))
	if b == "dockerfile" || b == "containerfile" || strings.HasPrefix(b, "dockerfile.") || strings.HasPrefix(b, "containerfile.") || strings.HasSuffix(b, ".dockerfile") || strings.HasSuffix(b, ".containerfile") {
		return "container_definition"
	}
	if b == "oci-layout" {
		return "oci_layout"
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".jar", ".war", ".ear", ".whl", ".nupkg", ".zip", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".7z":
		return "archive"
	case ".dll", ".exe", ".so", ".dylib", ".a", ".o", ".class":
		return "compiled_artifact"
	}
	if declarations.IsManifest(p) || projects.IsManifest(p) {
		return "manifest"
	}
	if executable {
		return "executable"
	}
	return ""
}

// ArtifactInspectable reports whether a kind has artifact metadata to inspect.
func ArtifactInspectable(kind string) bool {
	return kind == "archive" || kind == "compiled_artifact" || kind == "executable"
}

// OCIMarker returns the marker path for a layout index or SHA-256 blob path.
func OCIMarker(p string) (string, bool) {
	dir, base := path.Split(p)
	if base == "index.json" {
		return dir + "oci-layout", true
	}
	if root, ok := strings.CutSuffix(dir, "blobs/sha256/"); ok && (root == "" || strings.HasSuffix(root, "/")) && base != "" {
		return root + "oci-layout", true
	}
	return "", false
}

func ID(p, parent string) string {
	s := sha256.Sum256([]byte("dircue-target-v1\x00" + parent + "\x00" + p))
	return "target:" + hex.EncodeToString(s[:])
}
func digest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
func New(l Limits) *Report {
	return &Report{Provider: "dircue-targets", Version: Version, Status: "complete", Limits: l.Defaults(), Coverage: Coverage{Enumeration: "complete", Identity: "complete", Inspection: "complete"}, Entries: []Entry{}, Omissions: map[string]int64{}}
}

// A skipped subtree or capped association does not identify a specific
// number of omitted targets. Only these failures count identified candidates.
func countsCandidates(reason string) bool {
	switch reason {
	case "row_limit", "output_limit", "path_limit", "archive_member_invalid":
		return true
	}
	return false
}

func (r *Report) Omit(reason string, n int64) {
	if n > 0 {
		r.Omissions[reason] += n
		r.Status = "partial"
		r.Coverage.Enumeration = "partial"
		if countsCandidates(reason) {
			r.Coverage.Omitted += n
		}
	}
}

// Observe must be called in path order. Reads are charged independently by purpose,
// even when a shared scanner reader serves both purposes from cached bytes.
func (r *Report) Observe(ctx context.Context, c formats.Candidate, kind string) error {
	return r.observe(ctx, c, kind, "")
}

// ObserveSkipped retains a selected path without reading it.
func (r *Report) ObserveSkipped(ctx context.Context, c formats.Candidate, kind, reason string) error {
	return r.observe(ctx, c, kind, reason)
}
func (r *Report) observe(ctx context.Context, c formats.Candidate, kind, skipReason string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.Coverage.Observed++
	if !safePath(c.Path) {
		r.Omit("path_limit", 1)
		return nil
	}
	if len(r.Entries) >= r.Limits.Rows {
		r.Omit("row_limit", 1)
		return nil
	}
	e := Entry{ID: ID(c.Path, ""), Path: c.Path, Kind: kind, Size: c.Size, Roles: []string{"independent_candidate"}, Associations: []Association{}, Identity: Identity{Status: "uninspected"}, Inspection: Inspection{Status: "uninspected", Reason: "inspection_limit"}}
	for _, part := range strings.Split(c.Path, "/") {
		switch strings.ToLower(part) {
		case "vendor", "vendored", "third_party":
			e.Roles = append(e.Roles, "vendored")
		case "test", "tests", "fixtures", "examples":
			e.Roles = append(e.Roles, "fixture_or_example")
		case "dist", "build", "target", "bin", "obj":
			e.Roles = append(e.Roles, "generated_output_hint")
		}
	}
	slices.Sort(e.Roles)
	e.Roles = slices.Compact(e.Roles)
	e.ContextCoverage = contextCoverage(kind)
	e.Membership = membership(kind)
	eligible := ArtifactInspectable(kind)
	if !eligible {
		e.Inspection = Inspection{Status: "unsupported", Reason: "not_artifact_format"}
	} else if skipReason != "" {
		e.Inspection.Reason = skipReason
	}
	var embedded []Entry
	hashN := min(c.Size, r.Limits.FileBytes, r.Limits.HashBytes-r.Coverage.HashBytes)
	inspect := eligible && r.inspectedFiles < r.Limits.InspectionFiles
	inspectN := int64(0)
	if inspect {
		inspectN = min(c.Size, int64(artifacts.MaxInputBytes), r.Limits.FileBytes, r.Limits.InspectionBytes-r.Coverage.InspectionBytes)
		inspect = inspectN > 0 || c.Size == 0
	}
	n := max(hashN, inspectN)
	if skipReason == "" && c.Read != nil && n >= 0 && (n > 0 || c.Size == 0) {
		r.Coverage.HashBytes += hashN
		if inspect {
			r.Coverage.InspectionBytes += inspectN
			r.inspectedFiles++
		}
		b, size, err := c.Read(ctx, n)
		if err != nil || size != c.Size || int64(len(b)) != n {
			e.Identity.Status = "unreadable"
			if inspect {
				e.Inspection = Inspection{Status: "unreadable", Reason: "read_failed"}
			}
		} else {
			if hashN > 0 || c.Size == 0 {
				h := digest(b[:hashN])
				e.Identity.Bytes = hashN
				if hashN == c.Size {
					e.Identity.Status = "complete"
					e.Identity.SHA256 = h
				} else {
					e.Identity.Status = "prefix"
					e.Identity.PrefixSHA256 = h
				}
			}
			if inspect {
				o := artifacts.Inspect(ctx, c.Path, c.Size, b[:inspectN])
				e.Inspection = Inspection{Status: o.Status, Metadata: &o}
				if kind == "archive" && inspectN == c.Size {
					if members, ok := artifacts.ArchiveMembers(b[:inspectN]); ok {
						e.Membership = "complete"
						seen := map[string]bool{}
						layouts := map[string]bool{}
						for _, m := range members {
							if path.Base(m.Path) == "oci-layout" && safePath(m.Path) {
								layouts[m.Path] = true
							}
						}
						for _, m := range members {
							k := Kind(m.Path, false)
							if marker, ok := OCIMarker(m.Path); ok && layouts[marker] {
								k = "oci_component"
							}
							if k == "" {
								continue
							}
							if !safePath(m.Path) || m.Size > 1<<63-1 || seen[m.Path] {
								e.Membership = "partial"
								r.Coverage.Observed++
								r.Omit("archive_member_invalid", 1)
								continue
							}
							seen[m.Path] = true
							inspection := Inspection{Status: "uninspected", Reason: "archive_payload_not_read"}
							if !ArtifactInspectable(k) {
								inspection = Inspection{Status: "unsupported", Reason: "not_artifact_format"}
							}
							embedded = append(embedded, Entry{ID: ID(m.Path, e.ID), Path: m.Path, ParentArchive: e.ID, Kind: k, Size: int64(m.Size), Roles: []string{"embedded_member"}, Associations: []Association{}, Identity: Identity{Status: "uninspected"}, Inspection: inspection, Membership: membership(k), ContextCoverage: contextCoverage(k)})
						}
					}
				}
			}
		}
	}
	r.Coverage.Observed += int64(len(embedded))
	encoded, _ := json.Marshal(e)
	if r.retainedBytes+len(encoded)+outputReserve > r.Limits.OutputBytes {
		r.Omit("output_limit", 1+int64(len(embedded)))
		return ctx.Err()
	}
	r.retainedBytes += len(encoded) + 1
	r.Entries = append(r.Entries, e)
	r.Coverage.Retained++
	parentIndex := len(r.Entries) - 1
	for _, child := range embedded {
		if len(r.Entries) >= r.Limits.Rows {
			r.Omit("row_limit", 1)
			r.Entries[parentIndex].Membership = "partial"
			continue
		}
		b, _ := json.Marshal(child)
		if r.retainedBytes+len(b)+outputReserve > r.Limits.OutputBytes {
			r.Omit("output_limit", 1)
			r.Entries[parentIndex].Membership = "partial"
			continue
		}
		r.retainedBytes += len(b) + 1
		r.Entries = append(r.Entries, child)
		r.Coverage.Retained++
	}
	return ctx.Err()
}
func (r *Report) boundOutput() {
	used := outputReserve
	keep := len(r.Entries)
	for i, e := range r.Entries {
		b, _ := json.Marshal(e)
		used += len(b) + 1
		if used > r.Limits.OutputBytes {
			keep = i
			break
		}
	}
	if keep == len(r.Entries) {
		return
	}
	removed := append([]Entry{}, r.Entries[keep:]...)
	r.Entries = r.Entries[:keep]
	// A serialized report may be shuffled. Drop children whose enclosing target
	// was trimmed instead of leaving dangling archive references.
	for depth := 0; depth < 16; depth++ {
		ids := map[string]bool{}
		for _, e := range r.Entries {
			ids[e.ID] = true
		}
		retained := r.Entries[:0]
		changed := false
		for _, e := range r.Entries {
			if e.ParentArchive != "" && !ids[e.ParentArchive] {
				removed = append(removed, e)
				changed = true
				continue
			}
			retained = append(retained, e)
		}
		r.Entries = retained
		if !changed {
			break
		}
	}
	parents := map[string]bool{}
	for _, e := range removed {
		if e.ParentArchive != "" {
			parents[e.ParentArchive] = true
		}
	}
	for i := range r.Entries {
		if parents[r.Entries[i].ID] {
			r.Entries[i].Membership = "partial"
		}
	}
	r.Omit("output_limit", int64(len(removed)))
	r.Coverage.Retained = int64(len(r.Entries))
}

func (r *Report) Finish() {
	if r.Coverage.Enumeration != "complete" {
		r.Coverage.Identity = "partial"
		r.Coverage.Inspection = "partial"
	}
	for _, e := range r.Entries {
		if e.Identity.Status != "complete" {
			r.Coverage.Identity = "partial"
		}
		if ArtifactInspectable(e.Kind) && e.Inspection.Status != "complete" {
			r.Coverage.Inspection = "partial"
		}
	}
	if r.Coverage.Enumeration != "complete" || r.Coverage.Identity != "complete" || r.Coverage.Inspection != "complete" {
		r.Status = "partial"
	}
}

func safePath(p string) bool {
	if len(p) >= 2 && p[1] == ':' && (p[0] >= 'A' && p[0] <= 'Z' || p[0] >= 'a' && p[0] <= 'z') {
		return false
	}
	for _, c := range p {
		if unicode.IsControl(c) {
			return false
		}
	}
	return p != "" && p != "." && path.Clean(p) == p && !strings.HasPrefix(p, "/") && p != ".." && !strings.HasPrefix(p, "../") && !strings.Contains(p, "\\") && utf8.ValidString(p) && len(p) <= 2048
}
func membership(k string) string {
	if k == "archive" || k == "oci_layout" {
		return "unknown"
	}
	return ""
}

func contextCoverage(k string) string {
	if k == "container_definition" {
		return "unknown"
	}
	return ""
}
