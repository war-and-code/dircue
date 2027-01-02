package declarations

import (
	"bufio"
	"bytes"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/versiontext"
)

const pythonMatchBudget = 1 << 20

var pythonNamePattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?$`)
var pythonNameSeparators = regexp.MustCompile(`[-_.]+`)
var pythonDependencyName = regexp.MustCompile(`^([A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?)(.*)$`)
var pythonVersion = regexp.MustCompile(`^[A-Za-z0-9.!+_-]+$`)
var pythonRequires = regexp.MustCompile(`^[0-9<>=!~*., ()]+$`)

// Keep comparison operators but reject bare assignments in marker text.
var pythonMarkerText = regexp.MustCompile(`^(?:[A-Za-z0-9_ .'"<>!~()*+-]|[=<>!~]=|===)+$`)
var pythonScriptName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
var pythonEntrypoint = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*(?::[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*)?$`)

type pythonDependency struct{ name, condition string }
type pythonSource struct {
	kind, target, marker string
	editable, packaged   *bool
	invalid              bool
}
type pythonData struct {
	project                                      bool
	managed                                      bool
	workspace                                    bool
	overrides, constraints, excludesDependencies bool
	auxiliary                                    bool
	// buildSystemPresent preserves the table/key signal used to distinguish
	// package pyprojects from tool-only files, even when the table is empty and
	// therefore emits no backend or build-requirement observations.
	buildSystemPresent bool
	// includeOnly marks a document that exists only to be resolved via a -r include;
	// it never becomes a standalone component. Set for files inside requirements/.
	includeOnly        bool
	invalidPatterns    bool
	invalidMembers     bool
	patterns, excludes []string
	sources            map[string][]pythonSource
	dependencies       []pythonDependency
}

// ParsePython reads the documented pyproject and uv declaration subset. Values
// are observations, not an evaluated Python environment or dependency solution.
func ParsePython(name string, content []byte) *Document {
	base := path.Base(name)
	if base == "setup.py" {
		return parsePythonSetup(name, content)
	}
	if strings.HasPrefix(base, "requirements") && strings.HasSuffix(base, ".txt") {
		return ParsePythonRequirements(name, content)
	}
	// Any .txt file inside a requirements/ directory (e.g. requirements/prod.txt).
	if strings.HasSuffix(base, ".txt") && path.Base(path.Dir(name)) == "requirements" {
		return ParsePythonRequirements(name, content)
	}
	if base != "pyproject.toml" {
		return nil
	}
	d := NewDocument(name, "python")
	raw, err := ValidateTOML(content)
	if err != nil {
		d.Parsed = false
		AddDiagnostic(d, "invalid-python-manifest", "Python manifest could not be parsed within the TOML limits.")
		return d
	}
	// A pyproject.toml whose only content is tool configuration and/or dev
	// dependency groups — no [build-system], no runtime dependencies, no
	// entry-point scripts, no packaging layout — is a tool-configuration file
	// analogous to a setup.cfg with only [flake8]/[mypy] sections.  Return nil
	// to suppress a spurious Python component (gitea, for example, keeps a
	// root pyproject.toml with only [project.name] and [dependency-groups.dev]
	// for linting tools but is a Go project, not a Python distribution).
	if pyprojectIsToolOnly(raw) {
		return nil
	}
	_, hasBuildSystem := raw["build-system"]
	data := &pythonData{managed: true, buildSystemPresent: hasBuildSystem, sources: map[string][]pythonSource{}}
	d.Data = data
	AddRequirement(d, Requirement{Kind: "declaration-semantics", Value: "pyproject+uv-0.12.17", State: "declared", Evidence: name})
	project, hasProject := raw["project"]
	p, validProject := project.(map[string]any)
	data.project = hasProject && validProject
	if !hasProject {
		AddRequirement(d, Requirement{Kind: "python-project-table", Value: "absent", State: "missing", Evidence: name})
	}
	if hasProject && !validProject {
		AddDiagnostic(d, "invalid-python-project", "The project field must be a TOML table.")
	}
	dynamic := map[string]bool{}
	if data.project {
		for _, field := range pythonStrings(d, p, "dynamic") {
			if !pythonFieldName(field) {
				AddDiagnostic(d, "invalid-python-dynamic", "A dynamic metadata field is unsupported.")
				continue
			}
			dynamic[field] = true
			AddRequirement(d, Requirement{Kind: "python-dynamic-field", Value: field, State: "dynamic", Evidence: name})
		}

		conflicts := map[string]bool{}
		dynamicFields := make([]string, 0, len(dynamic))
		for field := range dynamic {
			dynamicFields = append(dynamicFields, field)
		}
		slices.Sort(dynamicFields)
		for _, field := range dynamicFields {
			if _, found := p[field]; found {
				conflicts[field] = true
				AddDiagnostic(d, "conflicting-python-metadata", "A metadata field is both static and dynamic.")
				AddRequirement(d, Requirement{Kind: "python-dynamic-conflict", Value: field, State: "unresolved", Evidence: name})
			}
		}
		for _, key := range []string{"name", "version", "requires-python"} {
			value, present := p[key]
			state := "missing"
			text := ""
			if dynamic[key] {
				state = "dynamic"
			}
			if present {
				s, ok := value.(string)
				if !ok || !pythonText(s) || (key == "name" && !pythonNamePattern.MatchString(s)) || (key == "version" && (!pythonVersion.MatchString(s) || versiontext.Withhold(s))) || (key == "requires-python" && !pythonRequires.MatchString(s)) {
					state = "unsupported"
					AddDiagnostic(d, "invalid-python-metadata", "A project identity or Python requirement has an unsupported value.")
				} else {
					text = s
					state = "declared"
				}
			}
			if dynamic[key] && present {
				state = "unresolved"
				AddDiagnostic(d, "conflicting-python-metadata", "A metadata field is both static and dynamic.")
			}
			if key == "name" && dynamic[key] {
				state = "unsupported"
				text = ""
				AddDiagnostic(d, "dynamic-python-name", "Python project names cannot be declared dynamic.")
			}
			AddRequirement(d, Requirement{Kind: "python-" + key, Value: text, State: state, Evidence: name})
			if state == "declared" {
				if key == "name" {
					d.Project.Name = text
				}
				if key == "version" {
					d.Project.Version = text
				}
			}
		}
		if d.Project.Name == "" {
			AddDiagnostic(d, "missing-python-name", "A project table needs a supported static distribution name.")
		}
		if !conflicts["dependencies"] {
			pythonDependencies(d, data, p, "dependencies", "")
		}
		if optional, ok := pythonTable(d, p, "optional-dependencies"); ok && !conflicts["optional-dependencies"] {
			for _, extra := range pythonKeys(optional) {
				if !pythonNamePattern.MatchString(extra) {
					AddDiagnostic(d, "invalid-python-extra", "An optional dependency group name is unsupported.")
					continue
				}
				pythonDependencies(d, data, optional, extra, "extra:"+pythonCanonical(extra))
			}
		}
		pythonScripts(d, p, "scripts", "python-console-script", conflicts["scripts"])
		pythonScripts(d, p, "gui-scripts", "python-gui-script", conflicts["gui-scripts"])
	}
	if build, ok := pythonTable(d, raw, "build-system"); ok {
		for _, req := range pythonStrings(d, build, "requires") {
			pythonRequirement(d, nil, req, "build-system", "python-build-requirement")
		}
		if value, found := build["build-backend"]; found {
			backend, ok := value.(string)
			if ok && len(backend) <= MaxStringBytes && pythonEntrypoint.MatchString(backend) {
				AddRequirement(d, Requirement{Kind: "python-build-backend", Value: backend, State: "declared", Evidence: name})
				AddInterface(d, Interface{Kind: "python-build-backend", Name: backend, Target: backend, State: "declared", Evidence: name})
			} else {
				AddDiagnostic(d, "unsupported-python-backend", "The build backend is not a supported module or object reference.")
			}
		}
		for _, rawPath := range pythonStrings(d, build, "backend-path") {
			target, ok := pythonLocalTarget(name, rawPath, "")
			_, withinProject := pythonRelative(d.Project.Root, target)
			ok = ok && withinProject
			ref := Reference{Kind: "python-backend-path", Value: "local-backend", State: "unresolved", Evidence: name}
			if ok {
				ref.Target = target
				ref.State = "declared"
			} else {
				AddDiagnostic(d, "external-python-backend", "A backend path is outside its own project directory or unsupported.")
			}
			AddReference(d, ref)
		}
	}
	if groups, ok := pythonTable(d, raw, "dependency-groups"); ok {
		for _, group := range pythonKeys(groups) {
			if !pythonNamePattern.MatchString(group) {
				AddDiagnostic(d, "invalid-python-group", "A dependency group name is unsupported.")
				continue
			}
			items, ok := groups[group].([]any)
			if !ok {
				AddDiagnostic(d, "invalid-python-group", "Dependency group entries must be arrays.")
				continue
			}
			for _, item := range items {
				if d.limited {
					break
				}
				if text, ok := item.(string); ok {
					pythonRequirement(d, data, text, "group:"+pythonCanonical(group), "python-dependency")
					continue
				}
				inc, ok := item.(map[string]any)
				if !ok || len(inc) != 1 {
					AddDiagnostic(d, "unsupported-python-group-item", "A dependency group item is neither a requirement nor a supported include.")
					continue
				}
				target, ok := inc["include-group"].(string)
				if !ok || !pythonNamePattern.MatchString(target) {
					AddDiagnostic(d, "unsupported-python-group-include", "A dependency group include is unsupported.")
					continue
				}
				AddRequirement(d, Requirement{Kind: "python-dependency-group-include", Value: pythonCanonical(target), State: "declared", Evidence: name, Condition: "group:" + pythonCanonical(group)})
			}
		}
	}
	tool, ok := pythonTable(d, raw, "tool")
	if !ok {
		return d
	}
	// Maturin's `bin` binding declares an installed command backed by the Rust
	// crate at manifest-path. Record only a literal in-project Cargo.toml path;
	// no build script or dynamic manifest value is evaluated.
	if maturin, ok := pythonTable(d, tool, "maturin"); ok {
		if bindings, _ := maturin["bindings"].(string); bindings == "bin" {
			manifest := "Cargo.toml"
			if value, present := maturin["manifest-path"]; present {
				var isString bool
				manifest, isString = value.(string)
				if !isString {
					manifest = ""
				}
			}
			if manifest != "" && !strings.ContainsAny(manifest, "$%{}") && path.Base(manifest) == "Cargo.toml" {
				if target, ok := pythonLocalTarget(name, path.Dir(manifest), path.Base(manifest)); ok {
					// The Python distribution name need not match Cargo's binary
					// target name. Resolve it against the selected Cargo manifest
					// after all manifests have been parsed; until then be explicit
					// that the executable name is unknown.
					AddInterface(d, Interface{Kind: "binary", Name: "unresolved", Target: target, State: "unresolved", Evidence: name, Condition: "maturin bindings=bin"})
				}
			}
		}
	}
	for _, name := range pythonKeys(tool) {
		if toolDeclaresDependencies(name, tool[name]) {
			AddRequirement(d, Requirement{Kind: "python-tool-dependencies", Value: name, State: "unresolved", Evidence: d.Project.ID})
		}
	}
	uv, ok := pythonTable(d, tool, "uv")
	if !ok {
		return d
	}
	d.Project.Kind = "python-uv"
	if value, found := uv["managed"]; found {
		managed, ok := value.(bool)
		data.managed = ok && managed
		if !ok {
			AddDiagnostic(d, "invalid-uv-managed", "The uv managed setting must be a boolean; uv relationships are not established.")
		} else {
			text := "false"
			if managed {
				text = "true"
			}
			AddRequirement(d, Requirement{Kind: "uv-managed", Value: text, State: "declared", Evidence: name})
		}
	}
	if ws, ok := pythonTable(d, uv, "workspace"); ok {
		data.workspace = true
		if !data.project {
			d.Project.Kind = "python-workspace"
		}
		before := len(d.Diagnostics)
		data.patterns = pythonPatterns(d, ws, "members")
		data.invalidMembers = len(d.Diagnostics) != before
		before = len(d.Diagnostics)
		data.excludes = pythonPatterns(d, ws, "exclude")
		data.invalidPatterns = len(d.Diagnostics) != before
		if len(data.patterns)+len(data.excludes) > MaxPatterns {
			data.invalidPatterns = true
			AddDiagnostic(d, "python-workspace-pattern-limit", "Workspace member and exclude patterns exceed the combined limit.")
		}
		AddRequirement(d, Requirement{Kind: "uv-workspace", Value: "declared", State: "declared", Evidence: name})
	}
	if value, present := uv["package"]; present {
		if b, ok := value.(bool); ok {
			text := "false"
			if b {
				text = "true"
			}
			AddRequirement(d, Requirement{Kind: "uv-package", Value: text, State: "declared", Evidence: name})
		} else {
			AddDiagnostic(d, "invalid-uv-package", "The uv package setting must be a boolean.")
		}
	}
	pythonDependencies(d, data, uv, "dev-dependencies", "legacy-dev")
	for _, rule := range []struct {
		name, kind string
		present    *bool
	}{
		{"override-dependencies", "uv-override-dependency", &data.overrides},
		{"constraint-dependencies", "uv-constraint-dependency", &data.constraints},
		{"exclude-dependencies", "uv-exclude-dependency", &data.excludesDependencies},
	} {
		for _, value := range pythonStrings(d, uv, rule.name) {
			if d.limited {
				break
			}
			*rule.present = true
			pythonRequirement(d, nil, value, "", rule.kind)
		}
	}
	if sources, ok := pythonTable(d, uv, "sources"); ok {
		for _, sourceName := range pythonKeys(sources) {
			if d.limited {
				break
			}
			if !pythonNamePattern.MatchString(sourceName) {
				AddDiagnostic(d, "invalid-uv-source-name", "A source name is not a supported Python distribution name.")
				continue
			}
			canonical := pythonCanonical(sourceName)
			if _, found := data.sources[canonical]; found {
				AddDiagnostic(d, "duplicate-uv-source-name", "Multiple source keys have the same normalized distribution name.")
				data.sources[canonical] = []pythonSource{{kind: "unsupported", invalid: true}}
				continue
			}
			// An empty or invalid member mapping still overrides the root mapping.
			data.sources[canonical] = []pythonSource{}
			entries, ok := sources[sourceName].([]any)
			if !ok {
				entries = []any{sources[sourceName]}
			}
			for _, entry := range entries {
				if d.limited {
					break
				}
				s := pythonParseSource(d, entry)
				if AddRequirement(d, Requirement{Kind: "uv-source-declaration", Value: canonical, State: pythonSourceState(s), Evidence: name, Condition: s.marker}) {
					data.sources[canonical] = append(data.sources[canonical], s)
					for _, flag := range []struct {
						kind  string
						value *bool
					}{{"editable", s.editable}, {"package", s.packaged}} {
						if flag.value != nil {
							value := "false"
							if *flag.value {
								value = "true"
							}
							AddRequirement(d, Requirement{Kind: "uv-source-" + flag.kind, Value: canonical + "=" + value, State: pythonSourceState(s), Evidence: name, Condition: s.marker})
						}
					}
				}
			}
			if len(entries) == 0 {
				AddDiagnostic(d, "empty-uv-source", "An empty source list cannot establish a local source.")
			}
		}
	}
	return d
}

func newPythonAuxDocument(name, semantics string) *Document {
	d := NewDocument(name, "python")
	d.Data = &pythonData{managed: false, auxiliary: true, sources: map[string][]pythonSource{}}
	AddRequirement(d, Requirement{Kind: "declaration-semantics", Value: semantics, State: "declared", Evidence: name})
	return d
}

// PythonRequirementsDirective recognizes include and constraint options for
// both declaration parsing and selection of resolution inputs.
func PythonRequirementsDirective(line string) (string, string) {
	for _, opt := range []struct{ short, long, kind string }{
		{"-r", "--requirement", "python-requirements-include"},
		{"-c", "--constraint", "python-constraint"},
	} {
		if raw, ok := strings.CutPrefix(line, opt.short); ok {
			return opt.kind, strings.TrimPrefix(raw, "=")
		}
		if raw, ok := strings.CutPrefix(line, opt.long); ok {
			if raw == "" {
				return opt.kind, ""
			}
			if raw[0] == ' ' || raw[0] == '\t' || raw[0] == '=' {
				return opt.kind, raw[1:]
			}
		}
	}
	return "", ""
}

// ParsePythonRequirements parses selected requirements bytes, including files
// whose names only identify them as requirements through a local include.
func ParsePythonRequirements(name string, content []byte) *Document {
	d := newPythonAuxDocument(name, "requirements-txt-static-v1")
	data := d.Data.(*pythonData)
	// Files inside a requirements/ directory (e.g. requirements/prod.txt) are
	// include targets only; they do not create standalone components.
	if path.Base(path.Dir(name)) == "requirements" {
		data.includeOnly = true
	}
	if len(content) > int(MaxManifestBytes) || !utf8.Valid(content) {
		d.Parsed = false
		AddDiagnostic(d, "invalid-python-requirements", "Requirements file exceeds the byte limit or is not valid UTF-8.")
		return d
	}
	scanner := bufio.NewScanner(bytes.NewReader(content))
	scanner.Buffer(make([]byte, 4096), MaxStringBytes+1)
	for line := 1; scanner.Scan(); line++ {
		text := strings.TrimSpace(scanner.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		kind, raw := PythonRequirementsDirective(text)
		switch kind {
		case "python-requirements-include":
			raw = strings.TrimSpace(raw)
			// Strip inline comment
			if i := strings.IndexByte(raw, '#'); i >= 0 {
				raw = strings.TrimSpace(raw[:i])
			}
			ref := Reference{Kind: kind, Value: "include", State: "unresolved", TargetStatus: "missing", Evidence: name}
			if target, ok := LocalTarget(name, raw, ""); ok {
				ref.Target = target
				ref.State = "declared"
			} else {
				AddDiagnostic(d, "unsupported-python-requirements-line", "A requirements include has an unsupported or unsafe path.")
			}
			AddReference(d, ref)
			continue
		case "python-constraint":
			AddDiagnostic(d, "python-requirements-constraint", "A constraint file reference is not followed; constraint files do not declare dependencies.")
			continue
		}
		if strings.HasPrefix(text, "-") || strings.HasPrefix(text, "\\") {
			AddDiagnostic(d, "unsupported-python-requirements-line", "A requirements line uses an include, option, or continuation that is not resolved.")
			continue
		}
		pythonRequirement(d, data, text, "", "python-dependency")
	}
	if scanner.Err() != nil {
		d.limited = true
		AddDiagnostic(d, "python-requirements-line-limit", "A requirements line exceeds the supported text limit.")
	}
	return d
}

// ParsePipfile reads a Pipfile (TOML format). [packages] become runtime
// requirements; [dev-packages] become dev requirements using the
// "dev_dependencies" condition so the capability engine skips them for
// production-capability inference. The document is auxiliary and participates
// in the same per-root deduplication as requirements.txt.
func ParsePipfile(name string, content []byte) *Document {
	d := newPythonAuxDocument(name, "pipfile-v1")
	if len(content) > int(MaxManifestBytes) || !utf8.Valid(content) {
		d.Parsed = false
		AddDiagnostic(d, "invalid-python-manifest", "Pipfile could not be parsed within the TOML limits.")
		return d
	}
	raw, err := ValidateTOML(content)
	if err != nil {
		d.Parsed = false
		AddDiagnostic(d, "invalid-python-manifest", "Pipfile could not be parsed within the TOML limits.")
		return d
	}
	data := d.Data.(*pythonData)
	if packages, ok := raw["packages"].(map[string]any); ok {
		for _, k := range pythonKeys(packages) {
			if d.limited {
				break
			}
			if pythonNamePattern.MatchString(k) {
				pythonRequirement(d, data, k, "", "python-dependency")
			}
		}
	}
	if devPackages, ok := raw["dev-packages"].(map[string]any); ok {
		for _, k := range pythonKeys(devPackages) {
			if d.limited {
				break
			}
			if pythonNamePattern.MatchString(k) {
				pythonRequirement(d, data, k, "dev_dependencies", "python-dependency")
			}
		}
	}
	if requires, ok := raw["requires"].(map[string]any); ok {
		if pv, ok := requires["python_version"].(string); ok && pythonVersion.MatchString(pv) {
			if versiontext.Withhold(pv) {
				AddDiagnostic(d, "version-withheld", "A Python version contains credential-like text and was withheld.")
			} else {
				AddRequirement(d, Requirement{Kind: "python-requires-python", Value: pv, State: "declared", Evidence: name})
			}
		}
	}
	return d
}

var setupCallStart = regexp.MustCompile(`(?m)^[ \t]*(?:[A-Za-z_][A-Za-z0-9_]*\.)?setup[ \t]*\(`)

func parsePythonSetup(name string, content []byte) *Document {
	d := newPythonAuxDocument(name, "setup-py-literal-subset-v1")
	if len(content) > int(MaxManifestBytes) || !utf8.Valid(content) {
		d.Parsed = false
		AddDiagnostic(d, "invalid-python-setup", "setup.py exceeds the byte limit or is not valid UTF-8.")
		return d
	}
	match := setupCallStart.FindIndex(content)
	if match == nil {
		AddDiagnostic(d, "unsupported-python-setup", "No statically recognizable setup(...) call was found; setup.py was not executed.")
		return d
	}
	open := bytes.IndexByte(content[match[0]:match[1]], '(') + match[0]
	close := pythonBalancedEnd(content, open, '(', ')')
	if close < 0 {
		AddDiagnostic(d, "unsupported-python-setup", "The setup(...) arguments are dynamic or malformed; setup.py was not executed.")
		return d
	}
	args := splitPythonTopLevel(string(content[open+1 : close]))
	seen := map[string]bool{}
	for _, arg := range args {
		key, value, ok := strings.Cut(strings.TrimSpace(arg), "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key != "name" && key != "version" && key != "install_requires" {
			continue
		}
		if seen[key] {
			AddDiagnostic(d, "ambiguous-python-setup", "A setup(...) field is declared more than once; that field is unresolved.")
			continue
		}
		seen[key] = true
		switch key {
		case "name", "version":
			literal, ok := pythonLiteralString(value)
			if !ok || (key == "name" && !pythonNamePattern.MatchString(literal)) || (key == "version" && (!pythonVersion.MatchString(literal) || versiontext.Withhold(literal))) {
				AddDiagnostic(d, "dynamic-python-setup-metadata", "setup.py has a non-literal or unsupported project identity; the expression was not evaluated.")
				continue
			}
			if key == "name" {
				d.Project.Name = literal
			} else {
				d.Project.Version = literal
			}
			AddRequirement(d, Requirement{Kind: "python-" + key, Value: literal, State: "declared", Evidence: name})
		case "install_requires":
			items, static := pythonLiteralList(value)
			for _, item := range items {
				pythonRequirement(d, d.Data.(*pythonData), item, "", "python-dependency")
			}
			if !static {
				AddDiagnostic(d, "dynamic-python-requirements", "Some setup.py install_requires entries are dynamic or unsupported and were not evaluated.")
			}
		}
	}
	if !seen["install_requires"] {
		AddDiagnostic(d, "missing-static-python-requirements", "setup.py does not declare a statically readable install_requires list.")
	}
	return d
}

func pythonBalancedEnd(src []byte, open int, left, right byte) int {
	depth := 0
	quote, escaped, comment := byte(0), false, false
	for i := open; i < len(src); i++ {
		c := src[i]
		if comment {
			if c == '\n' {
				comment = false
			}
			continue
		}
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '#' {
			comment = true
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == left {
			depth++
		} else if c == right {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func splitPythonTopLevel(text string) []string {
	var out []string
	start, depth := 0, 0
	quote, escaped, comment := byte(0), false, false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if comment {
			if c == '\n' {
				comment = false
			}
			continue
		}
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '#' {
			comment = true
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == '[' || c == '(' || c == '{' {
			depth++
		} else if c == ']' || c == ')' || c == '}' {
			depth--
		} else if c == ',' && depth == 0 {
			out = append(out, text[start:i])
			start = i + 1
		}
	}
	if strings.TrimSpace(text[start:]) != "" {
		out = append(out, text[start:])
	}
	return out
}

func pythonLiteralString(text string) (string, bool) {
	text = strings.TrimSpace(text)
	if len(text) < 2 || (text[0] != '\'' && text[0] != '"') || text[len(text)-1] != text[0] {
		return "", false
	}
	if text[0] == '\'' {
		value := text[1 : len(text)-1]
		if strings.ContainsAny(value, "'\\") || !pythonText(value) {
			return "", false
		}
		return value, true
	}
	value, err := strconv.Unquote(text)
	if err != nil || !pythonText(value) {
		return "", false
	}
	return value, true
}

func pythonLiteralList(text string) ([]string, bool) {
	text = strings.TrimSpace(text)
	if len(text) < 2 || text[0] != '[' {
		return nil, false
	}
	end := pythonBalancedEnd([]byte(text), 0, '[', ']')
	if end != len(text)-1 {
		return nil, false
	}
	items := splitPythonTopLevel(text[1:end])
	out := []string{}
	static := true
	for _, item := range items {
		value, ok := pythonLiteralString(item)
		if !ok {
			static = false
			continue
		}
		out = append(out, value)
		if len(out) > MaxObservationsPerManifest {
			return out[:MaxObservationsPerManifest], false
		}
	}
	return out, static
}

func pythonCanonical(s string) string {
	return pythonNameSeparators.ReplaceAllString(strings.ToLower(s), "-")
}
func pythonText(s string) bool {
	if s == "" || len(s) > MaxStringBytes {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
func pythonFieldName(s string) bool {
	if !pythonText(s) {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z') && r != '-' {
			return false
		}
	}
	return true
}
func pythonKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
func pythonTable(d *Document, m map[string]any, key string) (map[string]any, bool) {
	v, found := m[key]
	if !found {
		return nil, false
	}
	table, ok := v.(map[string]any)
	if !ok {
		AddDiagnostic(d, "invalid-python-table", "A recognized Python declaration must be a TOML table.")
	}
	return table, ok
}
func pythonStrings(d *Document, m map[string]any, key string) []string {
	v, found := m[key]
	if !found {
		return nil
	}
	items, ok := v.([]any)
	if !ok {
		AddDiagnostic(d, "invalid-python-array", "A recognized Python declaration must be an array of strings.")
		return nil
	}
	out := make([]string, 0, min(len(items), MaxObservationsPerManifest))
	for _, item := range items {
		if len(out) >= MaxObservationsPerManifest {
			AddDiagnostic(d, "python-array-limit", "A Python declaration array exceeds the observation limit.")
			break
		}
		s, ok := item.(string)
		if !ok || !pythonText(s) {
			AddDiagnostic(d, "invalid-python-array-item", "A declaration array contains an unsupported string value.")
			continue
		}
		out = append(out, s)
	}
	return out
}
func pythonDependencies(d *Document, data *pythonData, m map[string]any, key, scope string) {
	for _, s := range pythonStrings(d, m, key) {
		if d.limited {
			break
		}
		pythonRequirement(d, data, s, scope, "python-dependency")
	}
}
func pythonRequirement(d *Document, data *pythonData, raw, scope, kind string) {
	if !pythonText(raw) {
		AddDiagnostic(d, "invalid-python-requirement", "A Python requirement is empty, oversized, or contains control characters.")
		return
	}
	value, marker, _ := strings.Cut(raw, ";")
	parts := pythonDependencyName.FindStringSubmatch(strings.TrimSpace(value))
	if len(parts) != 3 {
		AddDiagnostic(d, "unsupported-python-requirement", "A dependency does not begin with a supported distribution name.")
		return
	}
	name := pythonCanonical(parts[1])
	rest := strings.TrimSpace(parts[2])
	if rest != "" && !strings.ContainsAny(rest[:1], "[<>=!~(@") {
		AddDiagnostic(d, "unsupported-python-requirement", "A dependency uses an unsupported requirement form.")
		return
	}
	if kind == "uv-override-dependency" || kind == "uv-constraint-dependency" || kind == "uv-exclude-dependency" {
		// Resolution rules do not add direct dependencies. Retain
		// only the affected distribution name, never a URL or marker body.
		AddRequirement(d, Requirement{Kind: kind, Value: name, State: "declared", Evidence: d.Project.ID})
		return
	}
	if marker != "" && !pythonMarkerText.MatchString(marker) {
		AddDiagnostic(d, "unsupported-python-marker", "A dependency marker uses unsupported syntax; its value is omitted.")
		return
	}
	condition := scope
	if marker = strings.TrimSpace(marker); marker != "" {
		if versiontext.Credential(marker) {
			marker = "[value-withheld]"
			AddDiagnostic(d, "version-withheld", "A dependency marker contains credential-like text and was withheld.")
		}
		condition = pythonCondition(condition, "marker:"+marker)
	}
	state := "declared"
	if condition != "" {
		state = "conditional"
	}
	display := strings.TrimSpace(value)
	if versiontext.Withhold(rest) {
		display, state = name, "unresolved"
		AddDiagnostic(d, "version-withheld", "A dependency version contains an assignment or credential-like text and was withheld.")
	} else if strings.Contains(rest, "@") || strings.ContainsAny(display, "/\\:") {
		display = name
		AddDiagnostic(d, "python-requirement-source-withheld", "A direct dependency source is omitted; its distribution name is retained.")
	}
	if AddRequirement(d, Requirement{Kind: kind, Value: display, State: state, Evidence: d.Project.ID, Condition: condition}) && data != nil {
		data.dependencies = append(data.dependencies, pythonDependency{name, condition})
	}
}
func pythonScripts(d *Document, m map[string]any, key, kind string, conflict bool) {
	scripts, ok := pythonTable(d, m, key)
	if !ok {
		return
	}
	for _, name := range pythonKeys(scripts) {
		if d.limited {
			break
		}
		if !pythonText(name) || !pythonScriptName.MatchString(name) {
			AddDiagnostic(d, "invalid-python-script-name", "A script name is empty, oversized, or contains control characters.")
			continue
		}
		target, ok := scripts[name].(string)
		entry := Interface{Kind: kind, Name: name, State: "unresolved", Evidence: d.Project.ID}
		if !conflict && ok && len(target) <= MaxStringBytes && strings.Contains(target, ":") && pythonEntrypoint.MatchString(target) {
			entry.Target = target
			entry.State = "declared"
		} else if !conflict {
			AddDiagnostic(d, "unsupported-python-script-target", "A script target is not a supported module:object entrypoint; the raw value is omitted.")
		}
		AddInterface(d, entry)
	}
}
func pythonPatterns(d *Document, m map[string]any, key string) []string {
	all := pythonStrings(d, m, key)
	out := make([]string, 0, min(len(all), MaxPatterns))
	for _, s := range all {
		if len(out) >= MaxPatterns {
			AddDiagnostic(d, "python-workspace-pattern-limit", "Workspace patterns exceed the supported limit.")
			break
		}
		if _, err := MatchPattern(s, ""); err != nil {
			AddDiagnostic(d, "unsupported-python-workspace-pattern", "A workspace pattern is outside the supported root-relative glob subset.")
			continue
		}
		out = append(out, s)
	}
	return out
}
func pythonParseSource(d *Document, raw any) pythonSource {
	source, ok := raw.(map[string]any)
	if !ok {
		AddDiagnostic(d, "invalid-uv-source", "A source declaration must be a table or list of tables.")
		return pythonSource{kind: "unsupported", invalid: true}
	}
	s := pythonSource{}
	for _, key := range pythonKeys(source) {
		switch key {
		case "marker", "extra", "group":
			value, ok := source[key].(string)
			if !ok || !pythonText(value) || !pythonMarkerText.MatchString(value) || versiontext.Credential(value) || (key != "marker" && !pythonNamePattern.MatchString(value)) {
				s.invalid = true
				continue
			}
			s.marker = pythonCondition(s.marker, key+":"+value)
		case "editable", "package":
			if b, ok := source[key].(bool); !ok {
				s.invalid = true
			} else if key == "editable" {
				s.editable = &b
			} else {
				s.packaged = &b
			}
		case "path":
			if s.kind != "" {
				s.invalid = true
			}
			s.kind = "path"
			value, ok := source[key].(string)
			if !ok {
				s.invalid = true
				continue
			}
			if pythonArchiveSource(value) {
				s.kind = "archive"
				s.invalid = true
				AddDiagnostic(d, "unsupported-uv-archive-source", "Local wheel and source-archive dependencies are not project-manifest references; their raw paths are omitted.")
				continue
			}
			target, ok := pythonLocalTarget(d.Project.ID, value, "pyproject.toml")
			if !ok {
				s.invalid = true
			} else {
				s.target = target
			}
		case "workspace":
			if s.kind != "" {
				s.invalid = true
			}
			s.kind = "workspace"
			switch value := source[key].(type) {
			case bool:
				if !value {
					s.invalid = true
				}
			case string:
				target, ok := pythonLocalTarget(d.Project.ID, value, "pyproject.toml")
				if !ok {
					s.invalid = true
				} else {
					s.target = target
				}
			default:
				s.invalid = true
			}
		case "git", "url", "index":
			if s.kind != "" {
				s.invalid = true
			}
			s.kind = "remote"
			if value, ok := source[key].(string); !ok || !pythonText(value) {
				s.invalid = true
			}
		case "rev", "tag", "branch", "subdirectory":
			if value, ok := source[key].(string); !ok || !pythonText(value) {
				s.invalid = true
			}
		default:
			s.invalid = true
		}
	}
	if s.kind == "" {
		s.invalid = true
	}
	if s.invalid {
		s.target = ""
		AddDiagnostic(d, "unsupported-uv-source", "A source declaration is unsupported, conflicting, or outside the selected root; raw source values are omitted.")
	}
	return s
}
func pythonSourceState(s pythonSource) string {
	if s.invalid || s.kind == "remote" {
		return "unresolved"
	}
	if s.marker != "" {
		return "conditional"
	}
	return "declared"
}
func pythonCondition(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "; " + b
}

// uv source paths follow their declared spelling; backslashes are not silently
// translated into separators because that changes POSIX path semantics.
func pythonLocalTarget(manifest, rawDir, basename string) (string, bool) {
	if strings.Contains(rawDir, `\`) {
		return "", false
	}
	return LocalTarget(manifest, rawDir, basename)
}
func pythonArchiveSource(raw string) bool {
	lower := strings.ToLower(raw)
	for _, suffix := range []string{".whl", ".zip", ".tar", ".tar.gz", ".tgz", ".tar.bz2", ".tbz2", ".tar.xz", ".txz", ".tar.zst", ".egg"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// toolDeclaresDependencies reports a dependency table that this reader leaves
// unread. Only the tool's name is retained, so a consumer can qualify coverage.
func toolDeclaresDependencies(tool string, value any) bool {
	table, ok := value.(map[string]any)
	if !ok {
		return false
	}
	filled := func(table map[string]any, keys ...string) bool {
		for _, key := range keys {
			switch v := table[key].(type) {
			case map[string]any:
				// Poetry lists its interpreter constraint as a dependency.
				if _, python := v["python"]; len(v) > 1 || len(v) == 1 && !python {
					return true
				}
			case []any:
				if len(v) != 0 {
					return true
				}
			}
		}
		return false
	}
	switch tool {
	case "poetry":
		return filled(table, "dependencies", "dev-dependencies", "group")
	case "pdm", "rye":
		return filled(table, "dev-dependencies")
	case "pixi":
		return filled(table, "dependencies", "pypi-dependencies", "feature")
	case "flit":
		metadata, _ := table["metadata"].(map[string]any)
		return filled(metadata, "requires", "dev-requires", "requires-extra")
	case "hatch":
		envs, _ := table["envs"].(map[string]any)
		for _, env := range envs {
			if settings, ok := env.(map[string]any); ok && filled(settings, "dependencies", "extra-dependencies") {
				return true
			}
		}
	}
	return false
}
