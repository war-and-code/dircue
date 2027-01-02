package reportdiff

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/assessment"
	"github.com/war-and-code/dircue/v2/internal/environments"
	"github.com/war-and-code/dircue/v2/internal/explain"
	"github.com/war-and-code/dircue/v2/internal/focus"
	"github.com/war-and-code/dircue/v2/internal/jsontext"
	"github.com/war-and-code/dircue/v2/internal/lockfiles"
	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/schema"
)

// Numeric tokens remain exact json.Number values. These bounds prevent the
// schema validator's rational arithmetic from amplifying tiny exponent inputs.
const MaxNumberBytes = 128
const MaxNumberExponent = 1024

// Load accepts aggregate dircue profiles, not Linguist's language-only JSON.
// Error text deliberately excludes payload values and parser excerpts.
func Load(reader io.Reader) (*Snapshot, error) {
	return load(reader, false)
}

// ReadEvidence decodes a bounded, schema-validated profile for retained-evidence
// queries. It shares comparison's strict validation of targeted population and
// provider contracts.
func ReadEvidence(reader io.Reader) (*profile.Report, string, error) {
	snapshot, err := load(reader, true)
	if err != nil {
		return nil, "", err
	}
	return &snapshot.profile, snapshot.sha256, nil
}

func load(reader io.Reader, targeted bool) (*Snapshot, error) {
	if reader == nil {
		return nil, ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(reader, MaxInputBytes+1))
	if err != nil {
		return nil, ErrInvalid
	}
	value, err := DecodeJSON(data)
	if err != nil {
		return nil, err
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, ErrInvalid
	}
	version, ok := object["schema_version"].(string)
	if !ok {
		return nil, ErrInvalid
	}
	level := -1
	for i, known := range []string{"1.0.0", "1.1.0", "1.2.0", "1.3.0", "1.4.0", "1.5.0", "1.6.0", "1.7.0", "1.8.0", "1.9.0", "1.10.0"} {
		if version == known {
			level = i
		}
	}
	if level < 0 {
		return nil, ErrUnsupported
	}
	for field, minimum := range map[string]int{"metrics": 1, "projects": 2, "structure": 2, "discovery": 3, "graph": 3, "package_evidence": 3, "registries": 3, "rules": 3, "declarations": 4, "formats": 5, "focus": 6, "focused_metrics": 6, "availability": 6, "explanation": 6, "environments": 7, "lockfiles": 8, "assessment": 9} {
		if _, found := object[field]; found && level < minimum {
			return nil, ErrInvalid
		}
	}
	if !validShape(value, reflect.TypeFor[profile.Report]()) {
		return nil, ErrInvalid
	}
	if schema.ValidateProfile(value) != nil {
		return nil, ErrInvalid
	}
	var result profile.Report
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, ErrInvalid
	}
	if !ValidProfileStates(result) {
		return nil, ErrInvalid
	}
	digest := sha256.Sum256(data)
	return &Snapshot{profile: result, sha256: hex.EncodeToString(digest[:]), bytes: int64(len(data)), validated: true}, nil
}

// DecodeJSON applies the saved-report byte, Unicode, number, nesting, node
// and duplicate-key limits before callers validate their own document schema.
func DecodeJSON(data []byte) (any, error) {
	if len(data) > MaxInputBytes {
		return nil, ErrByteLimit
	}
	if !utf8.Valid(data) || !jsontext.ValidUnicode(data) {
		return nil, ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	nodes := 0
	value, err := readValue(d, 0, &nodes)
	if err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, ErrInvalid
	}
	return value, nil
}

func readValue(d *json.Decoder, depth int, nodes *int) (any, error) {
	*nodes++
	if depth > MaxJSONDepth {
		return nil, fmt.Errorf("%w (maximum depth %d)", ErrLimit, MaxJSONDepth)
	}
	if *nodes > MaxJSONNodes {
		return nil, ErrNodeLimit
	}
	token, err := d.Token()
	if err != nil {
		return nil, ErrInvalid
	}
	if value, ok := token.(string); ok {
		if len(value) > MaxStringBytes {
			return nil, fmt.Errorf("%w (maximum %d bytes per string)", ErrLimit, MaxStringBytes)
		}
		return value, nil
	}
	if number, ok := token.(json.Number); ok {
		if err := boundedNumber(number); err != nil {
			return nil, err
		}
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return token, nil
	}
	switch delimiter {
	case '{':
		result := map[string]any{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return nil, ErrInvalid
			}
			name, ok := key.(string)
			if !ok || len(name) > MaxStringBytes {
				return nil, fmt.Errorf("%w (maximum %d bytes per string)", ErrLimit, MaxStringBytes)
			}
			if _, found := result[name]; found {
				return nil, ErrInvalid
			}
			value, err := readValue(d, depth+1, nodes)
			if err != nil {
				return nil, err
			}
			result[name] = value
		}
		if token, err := d.Token(); err != nil || token != json.Delim('}') {
			return nil, ErrInvalid
		}
		return result, nil
	case '[':
		result := []any{}
		for d.More() {
			value, err := readValue(d, depth+1, nodes)
			if err != nil {
				return nil, err
			}
			result = append(result, value)
		}
		if token, err := d.Token(); err != nil || token != json.Delim(']') {
			return nil, ErrInvalid
		}
		return result, nil
	}
	return nil, ErrInvalid
}

func boundedNumber(number json.Number) error {
	raw := string(number)
	if len(raw) > MaxNumberBytes {
		return fmt.Errorf("%w (maximum %d bytes per number)", ErrLimit, MaxNumberBytes)
	}
	if i := strings.IndexAny(raw, "eE"); i >= 0 {
		exponent, err := strconv.ParseInt(raw[i+1:], 10, 32)
		if err != nil || exponent < -MaxNumberExponent || exponent > MaxNumberExponent {
			return fmt.Errorf("%w (maximum absolute exponent %d)", ErrLimit, MaxNumberExponent)
		}
	}
	return nil
}

type fieldType struct {
	value    reflect.Type
	optional bool
}

func shapeFields(typ reflect.Type, fields map[string]fieldType) {
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if !field.IsExported() {
			continue
		}
		tag := field.Tag.Get("json")
		name, options, _ := strings.Cut(tag, ",")
		if name == "-" {
			continue
		}
		if field.Anonymous && name == "" && field.Type.Kind() == reflect.Struct {
			shapeFields(field.Type, fields)
			continue
		}
		if name == "" {
			name = field.Name
		}
		fields[name] = fieldType{field.Type, strings.Contains(options, "omitempty")}
	}
}

// Exact field names prevent encoding/json's case-insensitive alias matching.
// Required fields cannot silently acquire zero values from missing JSON.
func validShape(value any, typ reflect.Type) bool {
	// Raw provider metrics retain their JSON shape. The bounded decoder and
	// report schema validate their contents before they reach a Snapshot.
	if typ == reflect.TypeFor[json.RawMessage]() {
		return true
	}
	if value == nil {
		// Nullable scalar bounds (such as an empty histogram's extrema) use
		// pointers. The JSON Schema still decides which fields permit null;
		// optional module pointers do not thereby become nullable reports.
		return typ.Kind() == reflect.Pointer
	}
	if typ.Kind() == reflect.Pointer {
		return validShape(value, typ.Elem())
	}
	switch typ.Kind() {
	case reflect.Struct:
		object, ok := value.(map[string]any)
		if !ok {
			return false
		}
		fields := map[string]fieldType{}
		shapeFields(typ, fields)
		for name, field := range fields {
			v, found := object[name]
			if !found {
				if !field.optional {
					return false
				}
				continue
			}
			if !validShape(v, field.value) {
				return false
			}
		}
		for name := range object {
			if _, found := fields[name]; !found {
				return false
			}
		}
		return true
	case reflect.Slice, reflect.Array:
		array, ok := value.([]any)
		if !ok {
			return false
		}
		for _, v := range array {
			if !validShape(v, typ.Elem()) {
				return false
			}
		}
		return true
	case reflect.Map:
		object, ok := value.(map[string]any)
		if !ok || typ.Key().Kind() != reflect.String {
			return false
		}
		for _, v := range object {
			if !validShape(v, typ.Elem()) {
				return false
			}
		}
		return true
	case reflect.String:
		_, ok := value.(string)
		return ok
	case reflect.Bool:
		_, ok := value.(bool)
		return ok
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		number, ok := value.(json.Number)
		if !ok {
			return false
		}
		n, err := strconv.ParseInt(string(number), 10, typ.Bits())
		return err == nil && n >= 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		number, ok := value.(json.Number)
		if !ok {
			return false
		}
		_, err := strconv.ParseUint(string(number), 10, typ.Bits())
		return err == nil
	case reflect.Float32, reflect.Float64:
		number, ok := value.(json.Number)
		if !ok {
			return false
		}
		n, err := strconv.ParseFloat(string(number), typ.Bits())
		if err != nil || n < 0 || math.IsInf(n, 0) || math.IsNaN(n) {
			return false
		}
		if n == 0 {
			coefficient := string(number)
			if i := strings.IndexAny(coefficient, "eE"); i >= 0 {
				coefficient = coefficient[:i]
			}
			// A producer can emit a subnormal float, but cannot emit a nonzero
			// value that would disappear when decoded into this float field.
			if strings.ContainsAny(coefficient, "123456789") {
				return false
			}
		}
		return true
	}
	return false
}

// ValidProfileStates checks cross-module contracts on a schema-validated
// profile, whether standalone or inside a saved snapshot.
func ValidProfileStates(p profile.Report) bool {
	status := func(s string) bool {
		return s == "complete" || s == "partial" || s == "skipped" || s == "not_applicable"
	}
	if p.Formats != nil && (!status(p.Formats.Status) || !sourceMode(p.Formats.Source.Mode)) {
		return false
	}
	if p.Declarations != nil && (!status(p.Declarations.Status) || !sourceMode(p.Declarations.Source)) {
		return false
	}
	if p.Projects != nil && (!status(p.Projects.Status) || !sourceMode(p.Projects.Source)) {
		return false
	}
	if p.Registries != nil && (!status(p.Registries.Status) || !sourceMode(p.Registries.Source.Mode)) {
		return false
	}
	if p.Discovery != nil && (!status(p.Discovery.Status) || !sourceMode(p.Discovery.Source.Mode)) {
		return false
	}
	if p.Metrics != nil && (!status(p.Metrics.Status) || !sourceMode(p.Metrics.Source)) {
		return false
	}
	return validTargetedStates(p)
}

func sourceMode(mode string) bool { return mode == "git" || mode == "directory" }

// Targeted metrics must keep the source and population identity declared by
// their focus plan. This does not authenticate a caller-supplied report.
func validTargetedStates(p profile.Report) bool {
	if p.Assessment != nil {
		if assessment.ValidateReport(p.Assessment) != nil || p.Declarations == nil || p.Lockfiles == nil || p.Discovery == nil {
			return false
		}
		if p.Assessment.Source.Mode != p.Declarations.Source || p.Assessment.Source.Tree != p.Declarations.Tree {
			return false
		}
		if p.Assessment.Source.Mode != p.Discovery.Source.Mode || p.Assessment.Source.Tree != p.Discovery.Source.Tree {
			return false
		}
		// Companion reports must describe the same selected metadata population.
		// This establishes internal coherence, not authenticity of supplied JSON.
		if p.Assessment.Inventory.Files.Count != p.Discovery.Inventory.Files || p.Assessment.Inventory.Bytes.Count != p.Discovery.Inventory.Bytes {
			return false
		}
		if !assessmentManifestPopulationMatches(p) {
			return false
		}
		if !assessmentStructureIDsMatch(p) {
			return false
		}
	}
	if p.Environments != nil && environments.ValidateReport(p.Environments) != nil {
		return false
	}
	if p.Environments != nil && p.Declarations != nil &&
		(p.Environments.Source != p.Declarations.Source || p.Environments.Tree != p.Declarations.Tree) {
		return false
	}
	if p.Lockfiles != nil && lockfiles.ValidateReport(p.Lockfiles) != nil {
		return false
	}
	if p.Lockfiles != nil && p.Declarations != nil &&
		(p.Lockfiles.Source != p.Declarations.Source || p.Lockfiles.Tree != p.Declarations.Tree) {
		return false
	}
	if p.Explanation != nil && explain.ValidateReport(p.Explanation) != nil {
		return false
	}
	if p.Focus != nil && !validFocusIdentity(p) {
		return false
	}
	if p.Availability != nil {
		r := p.Availability
		if r.Provider != "dircue" || r.ProviderVersion != "1.0.0" || !sourceMode(r.Source.Mode) ||
			(r.Source.Mode == "git") != (r.Source.Tree != "") ||
			(r.Source.Mode == "git" && (r.Source.Consistency != "selected_git_tree" || r.Source.CheckoutMetadata != "not_inspected_for_git_tree")) ||
			(r.Source.Mode == "directory" && (r.Source.Consistency != "live_directory" || r.Source.CheckoutMetadata != "confined_local_metadata")) {
			return false
		}
		if p.Declarations != nil && (p.Declarations.Source != r.Source.Mode || p.Declarations.Tree != r.Source.Tree) {
			return false
		}
	}
	if p.FocusedMetrics == nil {
		return true
	}
	if p.Focus == nil || p.Focus.Scope.Role != "project" || p.Focus.PrimaryProject == nil || p.FocusedMetrics.ScopeID != p.Focus.Scope.ID || p.FocusedMetrics.Primary == nil {
		return false
	}
	sameSource := func(m *profile.MetricsReport) bool {
		return m != nil && m.Source == p.Focus.Source && m.Tree == p.Focus.Tree
	}
	if !sameSource(p.FocusedMetrics.Primary) {
		return false
	}
	selected := make(map[string]bool, len(p.Focus.Scope.RelatedProjects))
	for _, id := range p.Focus.Scope.RelatedProjects {
		if selected[id] || id == p.Focus.Scope.PrimaryProject {
			return false
		}
		selected[id] = true
	}
	seen := make(map[string]bool, len(p.FocusedMetrics.Related))
	for _, r := range p.FocusedMetrics.Related {
		if !selected[r.Project] || seen[r.Project] || !sameSource(r.Metrics) {
			return false
		}
		seen[r.Project] = true
	}
	return len(seen) == len(selected)
}

// assessmentStructureIDsMatch checks structural graph/member IDs against the
// exact companion declaration population when that population was retained in
// full. A partial declaration report is not a complete allow-list.
func assessmentStructureIDsMatch(p profile.Report) bool {
	if p.Assessment == nil || p.Assessment.Structure == nil || p.Declarations == nil {
		return true
	}
	d := p.Declarations
	if d.Status != "complete" || d.Coverage.OmittedFiles != 0 || d.Coverage.OmittedDiagnostics != 0 || len(d.Diagnostics) != 0 {
		return true
	}
	s := p.Assessment.Structure
	projectIDs := make(map[string]bool, len(d.Projects))
	manifestIDs := make(map[string]bool, len(d.Projects))
	for _, project := range d.Projects {
		if project.ID == "" || manifestIDs[project.ID] {
			return false
		}
		manifestIDs[project.ID] = true
		counted, known := declarationProjectKind(project.Kind)
		if !known {
			// Declaration companions retain virtual roots, solutions, and
			// configuration records too. Unknown kinds, or kinds requiring
			// parser-private eligibility metadata, prevent an exact join.
			return true
		}
		if counted {
			projectIDs[project.ID] = true
		}
	}
	if int64(len(projectIDs)) != s.Dependencies.Projects.Count {
		return true
	}
	for _, component := range s.Dependencies.Components {
		if !projectIDs[component.ID] {
			return false
		}
		for _, project := range component.Projects {
			if !projectIDs[project] {
				return false
			}
		}
	}
	for _, edge := range s.Dependencies.Edges {
		if !projectIDs[edge.From] || !projectIDs[edge.To] {
			return false
		}
	}
	for _, groups := range [][]assessment.StructureGroup{s.WorkspaceGroups, s.SolutionGroups} {
		for _, group := range groups {
			if !manifestIDs[group.ID] {
				return false
			}
			for _, member := range group.Members {
				if !manifestIDs[member] {
					return false
				}
			}
		}
	}
	for _, entry := range s.EntryPoints {
		if entry.ProjectID != "" && !projectIDs[entry.ProjectID] {
			return false
		}
	}
	return true
}

// isCountedDeclarationProjectKind mirrors only the stable kind-level part of
// assessment's vertex selection. Some kinds (for example pyproject.toml)
// require parser-private metadata; those are intentionally left unknown here
// so cross-report validation is skipped rather than overclaiming an exact join.
func declarationProjectKind(kind string) (counted, known bool) {
	switch kind {
	case "autoconf", "bazel-module", "bazel-workspace", "cargo", "clojure-deps", "clojure-leiningen",
		"cmake", "dart-pub", "deno", "dotnet", "elixir-mix", "erlang-rebar", "go", "gradle",
		"haskell-cabal", "haskell-stack", "julia-project", "kbuild-kconfig", "maven", "meson", "npm",
		"perl-cpanfile", "perl-extutils", "php-composer", "python-uv", "r-package", "ruby-bundler",
		"ruby-gem", "scala-sbt", "swift-package", "zig-build":
		return true, true
	case "cargo-workspace", "go-workspace", "python-workspace", "configuration", "dotnet-configuration",
		"jvm-configuration", "kbuild-kconfig-marker", "ruby-rails-app", "solution":
		return false, true
	default:
		return false, false
	}
}

// assessmentManifestPopulationMatches reconciles two intentionally different
// omission boundaries. Assessment counts recognized selected paths even when
// bounded declaration parsing cannot retain an unusually long path; for an
// invalid UTF-8 path, declarations can count the recognized filename while
// assessment must exclude it from its representable population.
func assessmentManifestPopulationMatches(p profile.Report) bool {
	assessmentCount := p.Assessment.ManifestCandidatePopulation.Count
	declarationCount := p.Declarations.Coverage.ManifestCandidates
	if assessmentCount == declarationCount {
		return true
	}
	omitted := p.Declarations.Coverage.OmittedFiles
	if omitted <= 0 {
		return false
	}
	if assessmentCount > declarationCount {
		return assessmentCount-declarationCount <= omitted
	}
	// The reverse direction is valid only when assessment explicitly marks its
	// manifest population as a lower bound because invalid UTF-8 paths could
	// not be classified there. General partial status is not enough to excuse a
	// mismatch between the two populations.
	if p.Assessment.ManifestCandidatePopulation.Completeness != "lower_bound" ||
		!containsReason(p.Assessment.ManifestCandidatePopulation.Reasons, "invalid_utf8_path") {
		return false
	}
	return declarationCount-assessmentCount <= omitted
}

func containsReason(reasons []string, want string) bool {
	for _, reason := range reasons {
		if reason == want {
			return true
		}
	}
	return false
}

func validFocusIdentity(p profile.Report) bool {
	r := p.Focus
	if r.Provider != "dircue" || r.ProviderVersion != "1.0.0" || !sourceMode(r.Source) ||
		(r.Source == "git") != (r.Tree != "") || r.Scope.Algorithm != "sha256" || r.Scope.ID != expectedFocusScopeID(r) {
		return false
	}
	projects := map[string]bool{}
	if r.Scope.Role == "project" {
		if r.PrimaryProject == nil || r.Scope.PrimaryProject == "" || r.PrimaryProject.ID != r.Scope.PrimaryProject {
			return false
		}
		projects[r.PrimaryProject.ID] = true
	} else if r.Scope.Role != "affected-by" {
		return false
	}
	for _, related := range r.Related {
		id := related.Project.ID
		if id == "" || projects[id] {
			return false
		}
		projects[id] = true
		for _, f := range related.Files {
			if f.ProjectID != id {
				return false
			}
		}
	}
	if r.Scope.Role == "project" {
		if len(r.Related) != len(r.Scope.RelatedProjects) {
			return false
		}
		for _, id := range r.Scope.RelatedProjects {
			if !projects[id] || id == r.Scope.PrimaryProject {
				return false
			}
		}
		for _, f := range r.Primary {
			if f.ProjectID != r.Scope.PrimaryProject {
				return false
			}
		}
	}
	return true
}

func expectedFocusScopeID(r *focus.Report) string {
	data, _ := json.Marshal(struct {
		Version, Source, Tree, Rule, Role, Primary, AffectedBy string
		Related                                                []string
	}{r.ProviderVersion, r.Source, r.Tree, r.Scope.Rule, r.Scope.Role, r.Scope.PrimaryProject, r.Scope.AffectedBy, r.Scope.RelatedProjects})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
