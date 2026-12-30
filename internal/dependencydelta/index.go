package dependencydelta

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/manifestfacts"
	"github.com/war-and-code/dircue/v2/internal/resolution"
)

type project struct {
	records        []Declaration
	partial        bool
	absencePartial bool
	structural     map[string]string
}

// Index builds manifest lookups once, independent of project/evidence order.
// It borrows no source readers and never evaluates declaration expressions.
type Index struct {
	projects           map[string]project
	files              map[string]manifestfacts.File
	catalogs           map[string]map[string]manifestfacts.CatalogEntry
	available, partial bool
	absenceGaps        bool
}

func NewIndex(r *declarations.Report, facts *manifestfacts.Report) *Index {
	x := &Index{projects: map[string]project{}, files: map[string]manifestfacts.File{}, catalogs: map[string]map[string]manifestfacts.CatalogEntry{}, available: r != nil}
	if facts != nil && facts.Version == manifestfacts.Version {
		for _, f := range facts.Files {
			entries := map[string]manifestfacts.CatalogEntry{}
			duplicates := map[string]bool{}
			if len(f.CatalogEntries) > manifestfacts.MaxCatalogEntries {
				f.CatalogEntries = nil
				f.CatalogStatus = "partial"
			}
			for _, e := range f.CatalogEntries {
				if !manifestfacts.ValidCatalogEntry(e) {
					f.CatalogStatus = "partial"
					continue
				}
				if _, ok := entries[e.Alias]; ok {
					duplicates[e.Alias] = true
					f.CatalogStatus = "partial"
				}
				entries[e.Alias] = e
			}
			for alias := range duplicates {
				delete(entries, alias)
			}
			x.catalogs[f.Path] = entries
			if _, ok := x.files[f.Path]; ok {
				x.files[f.Path] = manifestfacts.File{Path: f.Path, Status: "ambiguous"}
			} else {
				x.files[f.Path] = f
			}
		}
		x.partial = facts.Truncated
	}
	if r == nil {
		return x
	}
	x.absenceGaps = r.Coverage.OmittedDiagnostics > 0 || r.ProviderVersion != declarations.ProviderVersion
	x.partial = x.partial || r.Coverage.OmittedFiles > 0 || r.Coverage.OmittedDiagnostics > 0 || r.ProviderVersion != declarations.ProviderVersion
	diagnostics := map[string]bool{}
	absenceDiagnostics := map[string]bool{}
	for _, d := range r.Diagnostics {
		diagnostics[d.Path] = true
		if d.Code != "unsupported-package-manager-semantics" {
			absenceDiagnostics[d.Path] = true
		}
		if d.Path == "." {
			x.partial = true
		}
	}
	for _, p := range r.Projects {
		q := project{partial: diagnostics[p.ID], absencePartial: absenceDiagnostics[p.ID], structural: map[string]string{}}
		structural := map[string][]string{}
		addRecord := func(req declarations.Requirement) {
			d, relevant, ok := parse(p.ID, req)
			if !relevant {
				return
			}
			if ok {
				q.records = append(q.records, d)
			}
			if !ok || conditional(req) {
				q.partial, q.absencePartial = true, true
			}
		}
		for _, r := range p.Requirements {
			addRecord(r)
			code := ""
			switch r.Kind {
			case "maven-parent", "maven-bom-import":
				code = "parent_or_bom_changed"
			case "maven-managed-dependency", "cargo-workspace-dependency":
				code = "central_management_changed"
			case "maven-plugin", "maven-managed-plugin", "package-manager", "go-toolchain", "go-version":
				code = "build_or_toolchain_config_changed"
			}
			if code != "" {
				v, _ := json.Marshal(r)
				structural[code] = append(structural[code], string(v))
			}
		}
		for code, values := range structural {
			slices.Sort(values)
			q.structural[code] = strings.Join(values, "\x00")
		}
		for _, ref := range p.References {
			addRecord(declarations.Requirement{Kind: ref.Kind, Value: ref.Value, State: ref.State, Condition: ref.Condition, Evidence: ref.Evidence})
		}
		if _, exists := x.projects[p.ID]; exists {
			q.partial = true
			q.absencePartial = true
			q.records = append(q.records, x.projects[p.ID].records...)
		}
		x.projects[p.ID] = q
	}
	return x
}
func conditional(r declarations.Requirement) bool {
	if r.State != "declared" {
		return true
	}
	if r.Condition == "" {
		return false
	}
	// The fixed npm section label describes scope.
	if r.Kind == "npm-dependency" {
		return false
	}
	if r.Kind == "cargo-dependency" && r.Condition == "dependencies; source=registry" {
		return false
	}
	return true
}

var pythonName = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*)(.*)$`)
var sensitiveAssignment = regexp.MustCompile(`(?i)(?:token|password|passwd|secret|credential|api[_-]?key|authorization)\s*[:=]`)
var textAssignment = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_-]*\s*=`)
var versionText = regexp.MustCompile(`^[A-Za-z0-9*\[\](][A-Za-z0-9._+*\[\](),<>!~^| =-]*$`)

func literalVersion(s string) bool {
	return s != "" && safe(s) && versionText.MatchString(s) && !manifestfacts.WithholdVersion(s)
}

func safe(s string) bool {
	if !utf8.ValidString(s) || len(s) > 4096 || strings.ContainsAny(s, "$`{}\\\"'\n\r\t") || strings.Contains(s, "://") || sensitiveAssignment.MatchString(s) || textAssignment.MatchString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_.+*/@:<>=!~^| [],();", r)) {
			return false
		}
	}
	return true
}
func atom(s string) bool {
	if s == "" || !safe(s) {
		return false
	}
	for _, r := range s {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_.", r)) {
			return false
		}
	}
	return true
}
func parse(manifest string, r declarations.Requirement) (Declaration, bool, bool) {
	d := Declaration{Manifest: manifest}
	// A supplied snapshot can contain arbitrary condition text. Expose only
	// the same presence marker as the source declaration observer.
	if r.Condition != "" && conditional(r) {
		d.Condition = "condition-present; expression-withheld"
	}
	v := strings.TrimSpace(r.Value)
	switch r.Kind {
	case "maven-dependency":
		d.Ecosystem = "maven"
		parts := strings.Split(v, ":")
		if len(parts) < 2 || len(parts) > 3 || !atom(parts[0]) || !atom(parts[1]) {
			return d, true, false
		}
		d.Coordinate = parts[0] + ":" + parts[1]
		d.Key = d.Coordinate
		if len(parts) == 3 {
			d.Version = parts[2]
		}
		if r.Maven != nil {
			if r.Maven.Scope != nil {
				d.Scope = *r.Maven.Scope
			}
			if r.Maven.Optional != nil {
				d.Optional = *r.Maven.Optional
			}
			if r.Maven.Type != nil {
				d.Type = *r.Maven.Type
			}
			if r.Maven.Classifier != nil {
				d.Classifier = *r.Maven.Classifier
			}
		}
		if d.Scope != "" && !atom(d.Scope) || d.Type != "" && !atom(d.Type) || d.Classifier != "" && !atom(d.Classifier) || d.Optional != "" && d.Optional != "true" && d.Optional != "false" {
			return d, true, false
		}
		typ := d.Type
		if typ == "" {
			typ = "jar"
		}
		d.Key += ":" + typ
		if d.Classifier != "" {
			d.Key += ":" + d.Classifier
		}
	case "package-reference":
		// PackageVersion entries are management evidence, never direct declarations.
		base := strings.ToLower(path.Base(manifest))
		if !strings.HasSuffix(base, "proj") && base != "packages.config" {
			return d, false, false
		}
		d.Ecosystem = "nuget"
		d.Coordinate, d.Version, _ = strings.Cut(v, "@")
		if !atom(d.Coordinate) {
			return d, true, false
		}
		d.Key = strings.ToLower(d.Coordinate)
	case "npm-dependency":
		d.Ecosystem = "npm"
		at := strings.LastIndex(v, "@")
		if at <= 0 {
			return d, true, false
		}
		d.Coordinate, d.Version = v[:at], v[at+1:]
		d.Key = d.Coordinate
		d.Scope = r.Condition
		if strings.HasPrefix(d.Coordinate, "@") {
			a, b, ok := strings.Cut(d.Coordinate[1:], "/")
			if !ok || !atom(a) || !atom(b) {
				return d, true, false
			}
		} else if !atom(d.Coordinate) {
			return d, true, false
		}
		if !slices.Contains([]string{"dependencies", "devDependencies", "optionalDependencies", "peerDependencies"}, d.Scope) {
			return d, true, false
		}
	case "go-require":
		if r.Condition == "indirect declaration" {
			return d, false, false
		}
		d.Ecosystem = "go"
		d.Coordinate, d.Version, _ = strings.Cut(v, "@")
		d.Key = d.Coordinate
		if strings.Contains(d.Coordinate, ":") || strings.HasPrefix(d.Coordinate, "/") || strings.Contains(d.Coordinate, " ") {
			return d, true, false
		}
	case "python-dependency":
		d.Ecosystem = "python"
		m := pythonName.FindStringSubmatch(v)
		if m == nil {
			return d, true, false
		}
		d.Coordinate = m[1]
		d.Key = manifestfacts.PythonKey(m[1])
		d.Version = strings.TrimSpace(m[2])
		if strings.HasPrefix(d.Version, "==") && !strings.HasPrefix(d.Version, "===") {
			d.Version = "==" + strings.TrimSpace(d.Version[2:])
		}
		if strings.HasPrefix(d.Version, "[") {
			return d, true, false
		}
	case "cargo-dependency":
		d.Ecosystem = "cargo"
		parts := strings.Fields(v)
		if len(parts) == 0 {
			return d, true, false
		}
		d.Coordinate = parts[0]
		rest := strings.TrimSpace(strings.TrimPrefix(v, d.Coordinate))
		if strings.HasPrefix(rest, "(package=") {
			end := strings.Index(rest, ")")
			if end < 0 {
				return d, true, false
			}
			d.Coordinate = rest[len("(package="):end]
			rest = strings.TrimSpace(rest[end+1:])
		}
		if !atom(d.Coordinate) {
			return d, true, false
		}
		d.Key = strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' {
				return r + ('a' - 'A')
			}
			if r == '_' {
				return '-'
			}
			return r
		}, d.Coordinate)
		d.Version = rest
		if strings.HasPrefix(rest, "=") {
			d.Version = "=" + strings.TrimSpace(rest[1:])
		}
		d.Scope, _, _ = strings.Cut(r.Condition, ";")
		if strings.Contains(r.Condition, "optional=true") {
			d.Optional = "true"
		}
	default:
		return d, false, false
	}
	if !resolution.ValidPath(manifest) || strings.IndexFunc(manifest, unicode.IsControl) >= 0 {
		return d, true, false
	}
	for _, s := range []string{d.Key, d.Coordinate, d.Version, d.Scope, d.Optional, d.Type, d.Classifier} {
		if !safe(s) {
			return d, true, false
		}
	}
	// Arbitrary URL/protocol syntax can never become a version observation.
	if strings.ContainsAny(d.Version, "/@:") || manifestfacts.WithholdVersion(d.Version) || d.Key == "" || d.Coordinate == "" {
		return d, true, false
	}
	return d, true, true
}
