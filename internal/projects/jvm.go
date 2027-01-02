package projects

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/gradlelexer"
	"github.com/war-and-code/dircue/v2/internal/versiontext"
)

const jvmMavenNamespace = "http://maven.apache.org/POM/4.0.0"
const jvmMaven41Namespace = "http://maven.apache.org/POM/4.1.0"

func jvmKnownMavenNamespace(namespace string) bool {
	return namespace == "" || namespace == jvmMavenNamespace || namespace == jvmMaven41Namespace
}

// IsJVM reports manifests understood by the passive JVM declaration reader.
func IsJVM(name string) bool {
	switch path.Base(name) {
	case "pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts", "gradle.properties", "gradle-wrapper.properties", "toolchains.xml":
		return true
	}
	return false
}

// ParseJVM reads declarations without running Maven, Gradle, plugins, or wrappers.
// Values supplied by inheritance, profiles, and executable build code remain
// conditional or unresolved rather than being presented as an effective build.
func ParseJVM(name string, content []byte) Document {
	d := Document{Projects: []Project{}, Requirements: []Requirement{}, References: []Reference{}, Diagnostics: []Diagnostic{}}
	if !IsJVM(name) {
		return d
	}
	name = path.Clean(name)
	if int64(len(content)) > MaxManifestBytes {
		d.Diagnostics = append(d.Diagnostics, Diagnostic{Path: name, Code: "manifest-too-large", Message: "JVM manifest exceeds the 1 MiB declaration parser limit."})
		return d
	}
	switch path.Base(name) {
	case "pom.xml":
		jvmParseMaven(name, content, &d)
	case "toolchains.xml":
		jvmParseToolchains(name, content, &d)
	case "gradle.properties", "gradle-wrapper.properties":
		jvmParseProperties(name, content, &d)
	default:
		jvmParseGradle(name, content, &d)
	}
	return d
}

type jvmNode struct {
	name     xml.Name
	text     strings.Builder
	children []*jvmNode
}

func (n *jvmNode) child(name string) *jvmNode {
	if n == nil {
		return nil
	}
	for _, c := range n.children {
		if c.name.Local == name && (jvmKnownMavenNamespace(c.name.Space) && c.name.Space == n.name.Space) {
			return c
		}
	}
	return nil
}
func (n *jvmNode) value(name string) string {
	c := n.child(name)
	if c == nil {
		return ""
	}
	return strings.TrimSpace(c.text.String())
}
func (n *jvmNode) list(name string) []*jvmNode {
	out := []*jvmNode{}
	if n == nil {
		return out
	}
	for _, c := range n.children {
		if c.name.Local == name && (jvmKnownMavenNamespace(c.name.Space) && c.name.Space == n.name.Space) {
			out = append(out, c)
		}
	}
	return out
}
func jvmXML(content []byte) (*jvmNode, bool) {
	decoded, err := decodeBOMXML(content)
	if err != nil {
		return nil, false
	}
	decoder := xml.NewDecoder(bytes.NewReader(decoded))
	decoder.CharsetReader = func(label string, input io.Reader) (io.Reader, error) {
		if strings.EqualFold(label, "utf-8") || strings.EqualFold(label, "utf-16") {
			return input, nil
		}
		return nil, errors.New("unsupported XML encoding")
	}
	var root *jvmNode
	stack := []*jvmNode{}
	nodes := 0
	for {
		tok, err := decoder.Token()
		if err == io.EOF {
			return root, root != nil && len(stack) == 0
		}
		if err != nil {
			return nil, false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			nodes++
			if len(stack) >= 64 || nodes > 200000 {
				return nil, false
			}
			n := &jvmNode{name: t.Name}
			if len(stack) == 0 {
				if root != nil {
					return nil, false
				}
				root = n
			} else {
				parent := stack[len(stack)-1]
				parent.children = append(parent.children, n)
			}
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, false
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				n := stack[len(stack)-1]
				if n.text.Len()+len(t) > 1024*1024 {
					return nil, false
				}
				n.text.Write(t)
			} else if strings.TrimSpace(string(t)) != "" {
				return nil, false
			}
		case xml.Directive:
			return nil, false // DTDs and entity declarations are not accepted.
		}
	}
}
func jvmInvalid(d *Document, name string) {
	d.Diagnostics = append(d.Diagnostics, Diagnostic{Path: name, Code: "invalid_manifest", Message: "XML is malformed, declares an unsupported encoding, uses a DTD, or exceeds the parser limits."})
}
func jvmProject(name, kind string) Project {
	return Project{ID: name, Root: path.Dir(name), Kind: kind, Evidence: []string{name}, Requirements: []Requirement{}, References: []Reference{}}
}

var jvmProperty = regexp.MustCompile(`\$\{([^{}]+)\}`)

func jvmResolve(value string, props map[string]string) (string, bool) {
	const maxValueBytes = 65536
	if len(value) > maxValueBytes {
		return "", false
	}
	if !strings.Contains(value, "${") {
		return value, !strings.ContainsAny(value, "\r\n\x00")
	}
	for iteration := 0; iteration < 16; iteration++ {
		changed := false
		var result strings.Builder
		result.Grow(len(value))
		appendBounded := func(text string) bool {
			if len(text) > maxValueBytes-result.Len() {
				return false
			}
			result.WriteString(text)
			return true
		}
		position := 0
		for position < len(value) {
			match := jvmProperty.FindStringIndex(value[position:])
			if match == nil {
				if !appendBounded(value[position:]) {
					return "", false
				}
				break
			}
			start, end := position+match[0], position+match[1]
			if !appendBounded(value[position:start]) {
				return "", false
			}
			literal := value[start:end]
			replacement, found := props[value[start+2:end-1]]
			if !found {
				replacement = literal
			} else if replacement != literal {
				changed = true
			}
			// Check each replacement before copying: a small manifest can repeat
			// a large property thousands of times and otherwise expand to GiB.
			if !appendBounded(replacement) {
				return "", false
			}
			position = end
		}
		value = result.String()
		if !changed {
			break
		}
	}
	return value, !strings.Contains(value, "${") && !strings.ContainsAny(value, "\r\n\x00")
}
func jvmRequirement(kind, value, evidence, condition string, props map[string]string) Requirement {
	resolved, ok := jvmResolve(value, props)
	state := "declared"
	if condition != "" {
		state = "conditional"
	}
	if !ok || resolved == "" {
		state = "unresolved"
		resolved = value
	}
	return Requirement{Kind: kind, Value: resolved, State: state, Evidence: evidence, Condition: condition, unresolvedProperty: state == "unresolved" && strings.Contains(value, "${")}
}
func jvmReference(name, kind, value, condition string, props map[string]string) Reference {
	resolved, ok := jvmResolve(value, props)
	r := Reference{Kind: kind, Value: value, State: "declared", Evidence: name, Condition: condition}
	if condition != "" {
		r.State = "conditional"
	}
	// Maven paths are relative to this manifest. Never resolve outside the scan root.
	if !ok || resolved == "" || strings.ContainsAny(resolved, "\\:*?[]\x00") || strings.HasPrefix(resolved, "/") {
		r.State = "unresolved"
		return r
	}
	target := path.Clean(path.Join(path.Dir(name), resolved))
	if target == ".." || strings.HasPrefix(target, "../") {
		r.State = "unresolved"
		return r
	}
	if path.Ext(target) != ".xml" {
		target = path.Join(target, "pom.xml")
	}
	r.Target = target
	return r
}

// The budget covers the entire expanded POM report, not only an individual
// interpolated value. Input size alone cannot bound repeated substitutions.
type jvmObservationBudget struct {
	project             *Project
	document            *Document
	name                string
	bytes, observations int
	exceeded, withheld  bool
	withheldValue       bool
}

func (b *jvmObservationBudget) fail() {
	if !b.exceeded {
		b.document.Diagnostics = append(b.document.Diagnostics, Diagnostic{Path: b.name, Code: "declaration-budget-exceeded", Message: "JVM declarations exceed the 1 MiB text, 4096 observation, or 100000 Maven property-copy budget; remaining declarations were omitted."})
	}
	b.exceeded = true
}
func (b *jvmObservationBudget) accept(fields ...string) bool {
	if b.exceeded {
		return false
	}
	size := 0
	for _, field := range fields {
		size += len(field)
	}
	if size > (1<<20)-b.bytes || b.observations >= 4096 {
		b.fail()
		return false
	}
	b.bytes += size
	b.observations++
	return true
}

// screen replaces each value that can hold a credential.
func (b *jvmObservationBudget) screen(values ...*string) bool {
	found := false
	for _, s := range values {
		if s != nil && versiontext.Sensitive(*s) {
			*s, found = withheldText, true
		}
	}
	if found && !b.withheldValue {
		b.withheldValue = true
		b.document.Diagnostics = append(b.document.Diagnostics, withheldValueDiagnostic(b.name))
	}
	return found
}
func (b *jvmObservationBudget) requirement(r Requirement) {
	if b.accept(r.TextFields()...) {
		// Screen the resolved version, including property substitutions.
		version := r.Value
		switch r.Kind {
		case "maven-dependency", "maven-managed-dependency", "maven-plugin", "maven-managed-plugin", "maven-bom-import", "maven-parent", "code-generation":
			version = versiontext.JVMVersion(r.Value)
		case "maven-groupId", "maven-artifactId", "maven-packaging", "gradle-root-name":
			version = ""
		}
		if versiontext.Withhold(version) || versiontext.Withhold(r.MavenLiteralVersion) {
			r.Value, r.MavenLiteralVersion, r.State = withheldText, withheldText, "unresolved"
			if !b.withheld {
				b.withheld = true
				b.document.Diagnostics = append(b.document.Diagnostics, withheldVersionDiagnostic(b.name))
			}
		} else if b.screen(&r.Value, &r.MavenLiteralVersion) {
			r.Value, r.MavenLiteralVersion, r.State = withheldText, withheldText, "unresolved"
		}
		b.screen(&r.Condition)
		if r.Maven != nil {
			q := *r.Maven
			for _, field := range []**string{&q.Scope, &q.Optional, &q.Type, &q.Classifier} {
				if *field != nil {
					text := **field
					b.screen(&text)
					*field = &text
				}
			}
			r.Maven = &q
		}
		if b.project == nil {
			b.document.Requirements = append(b.document.Requirements, r)
		} else {
			b.project.Requirements = append(b.project.Requirements, r)
		}
	}
}
func (b *jvmObservationBudget) reference(r Reference) {
	if b.accept(r.Kind, r.Value, r.Target, r.State, r.Evidence, r.Condition) {
		if b.screen(&r.Value) {
			r.Target, r.State = "", "unresolved"
		}
		b.screen(&r.Condition)
		if b.project == nil {
			b.document.References = append(b.document.References, r)
		} else {
			b.project.References = append(b.project.References, r)
		}
	}
}

func jvmParseMaven(name string, content []byte, d *Document) {
	root, ok := jvmXML(content)
	if !ok {
		jvmInvalid(d, name)
		return
	}
	if root.name.Local != "project" || !jvmKnownMavenNamespace(root.name.Space) {
		d.Diagnostics = append(d.Diagnostics, Diagnostic{Path: name, Code: "unsupported_manifest", Message: "Expected a Maven project element in the Maven namespace."})
		return
	}
	if jvmMavenDuplicates(root) {
		d.Diagnostics = append(d.Diagnostics, Diagnostic{Path: name, Code: "duplicate-maven-field", Message: "Duplicate Maven sections or fields make the model ambiguous."})
	}
	p := jvmProject(name, "maven")
	// Preserve explicit aggregator presence even when the modules list is empty.
	// This is internal structural metadata; module references remain the public
	// declaration evidence when values are present.
	d.WorkspaceDeclared = root.child("modules") != nil || root.child("subprojects") != nil
	budget := &jvmObservationBudget{project: &p, document: d, name: name}
	props := map[string]string{}
	if properties := root.child("properties"); properties != nil {
		for _, c := range properties.children {
			if jvmKnownMavenNamespace(c.name.Space) && c.name.Space == properties.name.Space {
				props[c.name.Local] = strings.TrimSpace(c.text.String())
			}
		}
	}
	// Only declarations in this POM are substituted; profile activation and
	// cross-file inheritance still require Maven evaluation.
	parent := root.child("parent")
	coordinateKeys := [...]string{"groupId", "artifactId", "version"}
	// An extra separator makes the whole parent coordinate ambiguous, including
	// aliases such as project.groupId and project.parent.version.
	var parentParts [len(coordinateKeys)]string
	validParent := true
	for i, key := range coordinateKeys {
		parentParts[i] = parent.value(key)
		if strings.Contains(parentParts[i], ":") {
			validParent = false
		}
	}
	for i, key := range coordinateKeys {
		inherited := parentParts[i]
		if !validParent || strings.Contains(inherited, "${") {
			inherited = ""
		}
		if inherited != "" {
			props["project.parent."+key] = inherited
			props["pom.parent."+key] = inherited
		}
		value := ""
		if field := root.child(key); field != nil {
			value = strings.TrimSpace(field.text.String())
		} else if key != "artifactId" {
			value = inherited
		}
		if value != "" {
			props["project."+key] = value
			props["pom."+key] = value
		}
	}
	// A profile can override a root property even when the declaration using it
	// is outside that profile. Keep coordinate text behavior, but do not use
	// such values to assert scope, BOM identity, or a local path.
	ambiguous := map[string]bool{}
	profileValues := map[string]string{}
	profiles := root.child("profiles").list("profile")
	for _, profile := range profiles {
		if properties := profile.child("properties"); properties != nil {
			for _, c := range properties.children {
				if c.name.Space == properties.name.Space {
					key, value := c.name.Local, strings.TrimSpace(c.text.String())
					if v, ok := props[key]; ok && v != value {
						ambiguous[key] = true
					}
					if v, ok := profileValues[key]; ok && v != value {
						ambiguous[key] = true
					}
					profileValues[key] = value
				}
			}
		}
	}
	safeProperties := func(source map[string]string) map[string]string {
		if len(ambiguous) == 0 {
			return source
		}
		result := make(map[string]string, len(source))
		for k, v := range source {
			if !ambiguous[k] {
				result[k] = v
			}
		}
		return result
	}
	safeProps := safeProperties(props)
	jvmMavenSection(name, root, "", props, safeProps, d, budget)
	if parent != nil && !budget.exceeded {
		coords := strings.Join(parentParts[:], ":")
		budget.requirement(jvmMavenRequirement("maven-parent", coords, name, "", props, safeProps))
		relative := parent.child("relativePath")
		if relative == nil {
			condition := ""
			if root.name.Space == jvmMaven41Namespace || root.value("modelVersion") == "4.1.0" {
				condition = "Maven default parent lookup; reactor and repository resolution not evaluated"
			}
			ref := jvmReference(name, "parent", "../pom.xml", condition, safeProps)
			ref.ImplicitParent = true
			budget.reference(ref)
		} else if value := strings.TrimSpace(relative.text.String()); value != "" {
			budget.reference(jvmReference(name, "parent", value, "", safeProps))
		} else {
			budget.requirement(Requirement{Kind: "maven-parent-lookup", Value: "repository_only", State: "declared", Evidence: name})
		}
	}
	propertyCopies := 0
	for _, profile := range profiles {
		if budget.exceeded {
			break
		}
		propertyCopies += len(props)
		if propertyCopies > 100000 {
			budget.fail()
			break
		}
		id := profile.value("id")
		if versiontext.Withhold(id) {
			id = "[value-withheld]"
		}
		condition := "Maven profile " + id
		profileProps := map[string]string{}
		for k, v := range props {
			profileProps[k] = v
		}
		if properties := profile.child("properties"); properties != nil {
			for _, c := range properties.children {
				if jvmKnownMavenNamespace(c.name.Space) && c.name.Space == properties.name.Space {
					profileProps[c.name.Local] = strings.TrimSpace(c.text.String())
				}
			}
		}
		jvmMavenSection(name, profile, condition, profileProps, safeProperties(profileProps), d, budget)
	}
	p.MavenConditions = mavenConditions(root, p)
	d.Projects = append(d.Projects, p)
}

var mavenSingletons = map[string]map[string]bool{
	"project":              {"groupId": true, "artifactId": true, "version": true, "packaging": true, "parent": true, "properties": true, "modules": true, "subprojects": true, "profiles": true, "dependencies": true, "dependencyManagement": true, "build": true},
	"profile":              {"id": true, "properties": true, "modules": true, "subprojects": true, "dependencies": true, "dependencyManagement": true, "build": true},
	"dependencyManagement": {"dependencies": true},
	"dependency":           {"groupId": true, "artifactId": true, "version": true, "scope": true, "type": true, "optional": true, "classifier": true, "systemPath": true},
	"parent":               {"groupId": true, "artifactId": true, "version": true, "relativePath": true},
	"build":                {"plugins": true, "pluginManagement": true, "extensions": true},
	"pluginManagement":     {"plugins": true},
	"plugin":               {"groupId": true, "artifactId": true, "version": true, "dependencies": true, "extensions": true},
}

// Maven model fields and containers are singletons except for explicit lists.
// Report ambiguity instead of silently treating the first occurrence as complete.
func jvmMavenDuplicates(root *jvmNode) bool {
	var visit func(*jvmNode) bool
	visit = func(n *jvmNode) bool {
		seen := map[string]bool{}
		for _, c := range n.children {
			if c.name.Space != n.name.Space || !jvmKnownMavenNamespace(c.name.Space) {
				continue
			}
			if n.name.Local == "properties" || mavenSingletons[n.name.Local][c.name.Local] {
				if seen[c.name.Local] {
					return true
				}
				seen[c.name.Local] = true
			}
			switch n.name.Local {
			case "project", "profile", "profiles", "dependencyManagement", "dependencies", "build", "pluginManagement", "plugins", "plugin", "parent":
				// Plugin configuration is arbitrary XML, not a Maven model subtree.
				if c.name.Local != "configuration" && visit(c) {
					return true
				}
			}
		}
		return false
	}
	return visit(root)
}

func jvmMavenQualifiers(dep *jvmNode) *MavenDependencyQualifiers {
	value := func(name string) *string {
		n := dep.child(name)
		if n == nil {
			return nil
		}
		v := strings.TrimSpace(n.text.String())
		if versiontext.Withhold(v) {
			v = "[value-withheld]"
		}
		return &v
	}
	q := &MavenDependencyQualifiers{Scope: value("scope"), Optional: value("optional"), Type: value("type"), Classifier: value("classifier")}
	if q.Scope == nil && q.Optional == nil && q.Type == nil && q.Classifier == nil {
		return nil
	}
	return q
}

func jvmMavenRequirement(kind, value, evidence, condition string, props, safeProps map[string]string) Requirement {
	r := jvmRequirement(kind, value, evidence, condition, safeProps)
	if r.State == "unresolved" {
		// The display value below can contain a root property overridden by
		// a profile. Do not treat that fallback as a definite namespace.
		if group, _, found := strings.Cut(value, ":"); found {
			_, known := jvmResolve(group, safeProps)
			r.MavenGroupUncertain = !known
		}
	}
	if r.State == "unresolved" && len(safeProps) != len(props) {
		if resolved, ok := jvmResolve(value, props); ok && resolved != "" {
			r.Value = resolved
		}
	}
	return r
}

func jvmMavenSection(name string, n *jvmNode, condition string, props, safeProps map[string]string, d *Document, budget *jvmObservationBudget) {
	if budget.exceeded {
		return
	}
	for _, key := range []string{"groupId", "artifactId", "version", "packaging"} {
		if budget.exceeded {
			return
		}
		if field := n.child(key); field != nil {
			value := strings.TrimSpace(field.text.String())
			if value != "" {
				budget.requirement(jvmMavenRequirement("maven-"+key, value, name, condition, props, safeProps))
			} else if key == "groupId" || key == "version" {
				budget.requirement(Requirement{Kind: "maven-" + key, Value: "", State: "unresolved", Evidence: name, Condition: condition})
			}
		}
	}
	modules := n.child("modules").list("module")
	// Maven 4.1 calls these subprojects; they remain literal directory
	// declarations. Source models and inherited reactor membership are not evaluated.
	modules = append(modules, n.child("subprojects").list("subproject")...)
	for _, module := range modules {
		if budget.exceeded {
			return
		}
		value := strings.TrimSpace(module.text.String())
		if value == "" {
			d.Diagnostics = append(d.Diagnostics, Diagnostic{Path: name, Code: "invalid-module", Message: "Maven module declaration is empty."})
			continue
		}
		budget.reference(jvmReference(name, "module", value, condition, safeProps))
	}
	if properties := n.child("properties"); properties != nil {
		for _, key := range []string{"release", "source", "target"} {
			if budget.exceeded {
				return
			}
			if value := properties.value("maven.compiler." + key); value != "" {
				budget.requirement(jvmRequirement("java-"+key, value, name, condition, props))
			}
		}
	}
	parseDependency := func(dep *jvmNode, managed bool) {
		value := dep.value("groupId") + ":" + dep.value("artifactId")
		separators := 1
		if version := dep.value("version"); version != "" {
			separators++
			value += ":" + version
		}
		q := jvmMavenQualifiers(dep)
		scope, scopeOK := jvmResolve(dep.value("scope"), safeProps)
		kind := "maven-dependency"
		potentialBOM := false
		if managed {
			typ, typeOK := jvmResolve(dep.value("type"), safeProps)
			kind = "maven-managed-dependency"
			if scopeOK && typeOK && scope == "import" && typ == "pom" {
				kind = "maven-bom-import"
			} else if (!scopeOK || scope == "import") && (!typeOK || typ == "pom") {
				potentialBOM = true
			}
		}
		requirement := jvmMavenRequirement(kind, value, name, condition, props, safeProps)
		requirement.MavenVersionPresent = dep.child("version") != nil
		requirement.MavenIdentityProperty = strings.Contains(dep.value("groupId")+dep.value("artifactId"), "${")
		literalVersion := dep.value("version")
		if len(literalVersion) <= 256 && strings.IndexFunc(literalVersion, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-+${}[],()", r))
		}) < 0 {
			// An unchanged version is already retained in the coordinate.
			if !strings.HasSuffix(requirement.Value, ":"+literalVersion) {
				requirement.MavenLiteralVersion = literalVersion
			}
		} else {
			requirement.MavenLiteralVersion = "[value-withheld]"
		}
		// A colon inside a coordinate field can turn an unversioned
		// declaration into an apparent three-part identity after joining.
		if strings.Count(requirement.Value, ":") != separators {
			requirement.State = "unresolved"
			requirement.MavenGroupUncertain = true
		}
		requirement.Maven = q
		if q != nil {
			for _, field := range []*string{q.Scope, q.Type, q.Optional, q.Classifier} {
				if field != nil && strings.Contains(*field, "${") {
					if _, ok := jvmResolve(*field, safeProps); !ok {
						requirement.unresolvedProperty = true
						break
					}
				}
			}
		}
		requirement.PotentialBOM = potentialBOM
		requirement.TestOnly = !managed && scopeOK && strings.EqualFold(scope, "test")
		requirement.ScopeUncertain = !scopeOK
		requirement.SystemScope = scopeOK && strings.EqualFold(scope, "system")
		requirement.PotentialSystem = !scopeOK || requirement.SystemScope || dep.child("systemPath") != nil
		budget.requirement(requirement)
		if requirement.PotentialSystem {
			if ref := jvmArtifactReference(name, dep.value("systemPath"), condition, safeProps); ref.Kind != "" {
				budget.reference(ref)
			}
		}
	}
	for _, dep := range n.child("dependencies").list("dependency") {
		if budget.exceeded {
			return
		}
		parseDependency(dep, false)
	}
	for _, dep := range n.child("dependencyManagement").child("dependencies").list("dependency") {
		if budget.exceeded {
			return
		}
		parseDependency(dep, true)
	}
	build := n.child("build")
	if build.child("extensions").child("extension") != nil {
		budget.project.MavenExtensions = true
		budget.project.MavenConditions = append(budget.project.MavenConditions, "maven_build_extensions")
	}
	plugins := build.child("plugins").list("plugin")
	directCount := len(plugins)
	plugins = append(plugins, build.child("pluginManagement").child("plugins").list("plugin")...)
	for i, plugin := range plugins {
		if budget.exceeded {
			return
		}
		// A duplicate flag can enable extensions even if the first says false.
		for _, extension := range plugin.list("extensions") {
			value, resolved := jvmResolve(strings.TrimSpace(extension.text.String()), safeProps)
			if !resolved || !strings.EqualFold(value, "false") {
				budget.project.MavenExtensions = true
				code := "maven_plugin_extensions_unresolved"
				if resolved && strings.EqualFold(value, "true") {
					code = "maven_plugin_extensions"
				}
				budget.project.MavenConditions = append(budget.project.MavenConditions, code)
				break
			}
		}
		managedPlugin := i >= directCount
		// Maven plugin dependencies can also declare system-scoped local
		// artifacts. They are build inputs even though they are not application
		// dependencies, so retain only the local-artifact relationship here.
		potentialSystem := false
		for _, dep := range plugin.child("dependencies").list("dependency") {
			if budget.exceeded {
				return
			}
			scope, resolved := jvmResolve(dep.value("scope"), safeProps)
			if !resolved || strings.EqualFold(scope, "system") || dep.child("systemPath") != nil {
				potentialSystem = true
				if ref := jvmArtifactReference(name, dep.value("systemPath"), condition, safeProps); ref.Kind != "" {
					budget.reference(ref)
				}
			}
		}
		artifact := plugin.value("artifactId")
		group := plugin.value("groupId")
		if group == "" {
			group = "org.apache.maven.plugins"
		}
		value := group + ":" + artifact
		if v := plugin.value("version"); v != "" {
			value += ":" + v
		}
		kind := "maven-plugin"
		if managedPlugin {
			kind = "maven-managed-plugin"
		}
		requirement := jvmMavenRequirement(kind, value, name, condition, props, safeProps)
		requirement.PotentialSystem = potentialSystem
		budget.requirement(requirement)
		if managedPlugin {
			continue
		}
		if artifact == "maven-compiler-plugin" {
			for _, key := range []string{"release", "source", "target"} {
				if budget.exceeded {
					return
				}
				if v := plugin.child("configuration").value(key); v != "" {
					budget.requirement(jvmRequirement("java-"+key, v, name, condition, props))
				}
			}
			if v := plugin.child("configuration").child("jdkToolchain").value("version"); v != "" {
				budget.requirement(jvmRequirement("java-toolchain", v, name, condition, props))
			}
		}
		if artifact == "maven-toolchains-plugin" {
			budget.requirement(jvmRequirement("java-toolchain", "Maven toolchains plugin declared", name, condition, props))
		}
		generators := map[string]bool{"protobuf-maven-plugin": true, "jaxb2-maven-plugin": true, "maven-jaxb2-plugin": true, "openapi-generator-maven-plugin": true, "swagger-codegen-maven-plugin": true, "antlr4-maven-plugin": true, "avro-maven-plugin": true}
		if generators[artifact] {
			budget.requirement(jvmRequirement("code-generation", value, name, condition, props))
		}
	}
}

func jvmArtifactReference(name, value, condition string, props map[string]string) Reference {
	ref := Reference{Kind: "local-artifact", Value: value, State: "declared", Evidence: name, Condition: condition}
	if condition != "" {
		ref.State = "conditional"
	}
	if value == "" {
		return Reference{}
	}
	// Maven's basedir is represented in the selected-source namespace, not by
	// expanding to an absolute host path. Other properties must come from this
	// POM; inherited or command-line values remain unresolved.
	value = strings.ReplaceAll(value, "${basedir}", ".")
	resolved, ok := jvmResolve(value, props)
	if !ok || resolved == "" || strings.ContainsAny(resolved, "\\:*?[]\x00") || strings.HasPrefix(resolved, "/") || !strings.EqualFold(path.Ext(resolved), ".jar") {
		ref.State = "unresolved"
		return ref
	}
	target := path.Clean(path.Join(path.Dir(name), resolved))
	if target == ".." || strings.HasPrefix(target, "../") {
		ref.State = "unresolved"
		return ref
	}
	ref.Target = target
	return ref
}
func jvmParseToolchains(name string, content []byte, d *Document) {
	budget := &jvmObservationBudget{document: d, name: name}
	n, ok := jvmXML(content)
	if !ok {
		jvmInvalid(d, name)
		return
	}
	if n.name.Local != "toolchains" || (n.name.Space != "" && n.name.Space != "http://maven.apache.org/TOOLCHAINS/1.1.0" && n.name.Space != "http://maven.apache.org/TOOLCHAINS/1.0.0") {
		d.Diagnostics = append(d.Diagnostics, Diagnostic{Path: name, Code: "unsupported_manifest", Message: "Expected Maven toolchains XML."})
		return
	}
	// Toolchain XML has its own namespace, so match descendants against the root.
	for _, t := range n.children {
		if budget.exceeded {
			return
		}
		if t.name.Local != "toolchain" || t.name.Space != n.name.Space {
			continue
		}
		for _, provides := range t.children {
			if budget.exceeded {
				return
			}
			if provides.name.Local != "provides" || provides.name.Space != n.name.Space {
				continue
			}
			for _, v := range provides.children {
				if budget.exceeded {
					return
				}
				if v.name.Local == "version" && v.name.Space == n.name.Space && strings.TrimSpace(v.text.String()) != "" {
					budget.requirement(jvmRequirement("java-toolchain", strings.TrimSpace(v.text.String()), name, "", nil))
				}
			}
		}
	}
}

func jvmParseProperties(name string, content []byte, d *Document) {
	budget := &jvmObservationBudget{document: d, name: name}
	// Property files can contain credentials. Read only explicitly selected keys;
	// never report registry URLs, arbitrary values, or JVM command-line arguments.
	for _, line := range strings.Split(string(content), "\n") {
		if budget.exceeded {
			return
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if strings.HasSuffix(value, "\\") {
			continue
		}
		switch key {
		case "distributionUrl":
			if path.Base(name) != "gradle-wrapper.properties" {
				continue
			}
			match := jvmGradleDistribution.FindStringSubmatch(value)
			if len(match) == 2 {
				budget.requirement(Requirement{Kind: "gradle-wrapper", Value: match[1], State: "declared", Evidence: name})
			} else {
				budget.requirement(Requirement{Kind: "gradle-wrapper", Value: "custom distribution", State: "unresolved", Evidence: name})
			}
		case "org.gradle.java.installations.auto-download":
			if value == "true" || value == "false" {
				budget.requirement(Requirement{Kind: "java-toolchain-auto-download", Value: value, State: "declared", Evidence: name})
			}
		}
	}
}

var jvmGradleDistribution = regexp.MustCompile(`/gradle-([0-9][0-9A-Za-z.\-]*)-(?:bin|all)\.zip(?:[?#].*)?$`)

// ParseGradleTokens reuses the same script tokens for settings membership
// and the more conservative resolution inventory.
func ParseGradleTokens(name string, tokens []gradlelexer.ScriptToken) Document {
	d := Document{Projects: []Project{}, Requirements: []Requirement{}, References: []Reference{}, Diagnostics: []Diagnostic{}}
	jvmParseGradleTokens(path.Clean(name), tokens, true, &d)
	return d
}

func jvmParseGradle(name string, content []byte, d *Document) {
	tokens, ok := gradlelexer.Script(content, strings.HasSuffix(name, ".kts"))
	jvmParseGradleTokens(name, tokens, ok, d)
}

func jvmParseGradleTokens(name string, tokens []gradlelexer.ScriptToken, ok bool, d *Document) {
	req := Requirement{Kind: "build-evaluation", Value: "Gradle declarations require build evaluation to resolve", State: "unresolved", Evidence: name}
	var p *Project
	if strings.HasPrefix(path.Base(name), "build.gradle") {
		project := jvmProject(name, "gradle")
		d.Projects = append(d.Projects, project)
		p = &d.Projects[len(d.Projects)-1]
		p.Requirements = append(p.Requirements, req)
	} else {
		d.Requirements = append(d.Requirements, req)
	}
	budget := &jvmObservationBudget{document: d, project: p, name: name, observations: 1, bytes: len(req.Kind) + len(req.Value) + len(req.State) + len(req.Evidence)}
	if !ok {
		d.Diagnostics = append(d.Diagnostics, Diagnostic{Path: name, Code: "unresolved_build_script", Message: "Gradle script contains syntax outside the passive declaration reader."})
		return
	}
	depth := 0
	overrides := map[string]string{}
	unresolvedLayout := false
	for i := 0; i < len(tokens); {
		start := i
		line := tokens[i].Line
		for i < len(tokens) && tokens[i].Line == line {
			i++
		}
		// Include calls may span lines while their parentheses remain open.
		if depth == 0 && !tokens[start].Literal && tokens[start].Value == "include" && i < len(tokens) && start+1 < len(tokens) && !tokens[start+1].Literal && tokens[start+1].Value == "(" {
			balance := 0
			for _, t := range tokens[start:i] {
				if !t.Literal && t.Value == "(" {
					balance++
				}
				if !t.Literal && t.Value == ")" {
					balance--
				}
			}
			for i < len(tokens) && balance > 0 {
				t := tokens[i]
				i++
				if !t.Literal && t.Value == "(" {
					balance++
				}
				if !t.Literal && t.Value == ")" {
					balance--
				}
			}
			if i > start {
				closingLine := tokens[i-1].Line
				for i < len(tokens) && tokens[i].Line == closingLine {
					i++
				}
			}
		}
		row := tokens[start:i]
		// Only complete top-level statements are interpreted. A declaration in
		// a closure, multiline call, or conditional is not a root declaration.
		if depth == 0 && len(row) > 0 && !row[0].Literal && row[0].Value == "include" && strings.HasPrefix(path.Base(name), "settings.gradle") {
			values, valid := jvmInclude(row)
			if valid {
				for _, value := range values {
					if budget.exceeded {
						break
					}
					if value == "" {
						d.Diagnostics = append(d.Diagnostics, Diagnostic{Path: name, Code: "invalid-module", Message: "Gradle module declaration is empty."})
						continue
					}
					r := Reference{Kind: "gradle-module", Value: value, State: "conditional", Evidence: name, Condition: "Gradle script evaluation"}
					trimmed := strings.TrimPrefix(value, ":")
					parts := strings.Split(trimmed, ":")
					safe := trimmed != ""
					for _, part := range parts {
						if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "/\\$*?[]") {
							safe = false
						}
					}
					if safe {
						r.Target = path.Join(path.Dir(name), strings.Join(parts, "/"))
					} else {
						r.State = "unresolved"
					}
					budget.reference(r)
				}
			}
		}
		if depth == 0 && strings.HasPrefix(path.Base(name), "settings.gradle") {
			if rootName, valid := jvmRootProjectName(row); valid && !budget.exceeded {
				budget.requirement(Requirement{Kind: "gradle-root-name", Value: rootName, State: "declared", Evidence: name})
			}
		}
		if depth == 0 {
			if id, target, valid := jvmProjectDir(row); valid {
				id = ":" + strings.TrimPrefix(id, ":")
				if _, exists := overrides[id]; exists {
					unresolvedLayout = true
				}
				overrides[id] = target
			} else {
				for _, token := range row {
					if !token.Literal && token.Value == "projectDir" {
						unresolvedLayout = true
					}
				}
			}
		} else {
			for _, token := range row {
				if !token.Literal && token.Value == "projectDir" {
					unresolvedLayout = true
				}
			}
		}
		if depth == 0 && p != nil && len(row) == 3 && !row[0].Literal && row[1].Value == "=" && (row[0].Value == "sourceCompatibility" || row[0].Value == "targetCompatibility") {
			value := row[2].Value
			if value != "" && (row[2].Literal || jvmDigits(value)) {
				kind := "java-source"
				if row[0].Value == "targetCompatibility" {
					kind = "java-target"
				}
				budget.requirement(Requirement{Kind: kind, Value: value, State: "conditional", Evidence: name, Condition: "Gradle script evaluation"})
			}
		}
		for _, t := range row {
			if !t.Literal {
				if t.Value == "{" || t.Value == "(" || t.Value == "[" {
					depth++
				}
				if t.Value == "}" || t.Value == ")" || t.Value == "]" {
					depth--
				}
			}
		}
	}
	for i := range d.References {
		r := &d.References[i]
		if r.Kind != "gradle-module" {
			continue
		}
		if unresolvedLayout {
			r.Target = ""
			r.State = "unresolved"
			continue
		}
		if value, exists := overrides[":"+strings.TrimPrefix(r.Value, ":")]; exists {
			target := path.Clean(path.Join(path.Dir(name), value))
			if value == "" || strings.HasPrefix(value, "/") || strings.ContainsAny(value, "\\:$*?[]") || target == ".." || strings.HasPrefix(target, "../") {
				r.Target = ""
				r.State = "unresolved"
			} else {
				if growth := len(target) - len(r.Target); growth > (1<<20)-budget.bytes {
					budget.fail()
					r.Target = ""
					r.State = "unresolved"
				} else {
					budget.bytes += growth
					r.Target = target
				}
			}
		}
	}
	if p != nil {
		jvmGradleToolchains(name, tokens, p, budget)
	}
}

// jvmRootProjectName recognizes rootProject.name = "name" or rootProject.name = 'name'.
func jvmRootProjectName(row []gradlelexer.ScriptToken) (string, bool) {
	if len(row) != 5 {
		return "", false
	}
	if row[0].Literal || row[0].Value != "rootProject" {
		return "", false
	}
	if row[1].Literal || row[1].Value != "." {
		return "", false
	}
	if row[2].Literal || row[2].Value != "name" {
		return "", false
	}
	if row[3].Literal || row[3].Value != "=" {
		return "", false
	}
	if !row[4].Literal || row[4].Value == "" || row[4].Value == "<dynamic>" {
		return "", false
	}
	return row[4].Value, true
}

// jvmProjectDir recognizes the literal form project(":id").projectDir = file("dir").
func jvmProjectDir(row []gradlelexer.ScriptToken) (string, string, bool) {
	if len(row) == 12 && row[11].Value == ";" && !row[11].Literal {
		row = row[:11]
	}
	pattern := []string{"project", "(", "", ")", ".", "projectDir", "=", "file", "(", "", ")"}
	if len(row) != len(pattern) {
		return "", "", false
	}
	for i, expected := range pattern {
		if i == 2 || i == 9 {
			if !row[i].Literal {
				return "", "", false
			}
		} else if row[i].Literal || row[i].Value != expected {
			return "", "", false
		}
	}
	return row[2].Value, row[9].Value, true
}

func jvmGradleToolchains(name string, tokens []gradlelexer.ScriptToken, p *Project, budget *jvmObservationBudget) {
	scopes := []string{}
	for i, token := range tokens {
		if budget.exceeded {
			return
		}
		if token.Literal {
			continue
		}
		if token.Value == "{" {
			label := ""
			if i > 0 && !tokens[i-1].Literal {
				label = tokens[i-1].Value
			}
			scopes = append(scopes, label)
		} else if token.Value == "}" {
			if len(scopes) > 0 {
				scopes = scopes[:len(scopes)-1]
			}
		}
		if token.Value != "languageVersion" || len(scopes) < 2 || scopes[len(scopes)-1] != "toolchain" || scopes[len(scopes)-2] != "java" {
			continue
		}
		pattern := []string{"languageVersion", "=", "JavaLanguageVersion", ".", "of", "(", "", ")"}
		if i+len(pattern) > len(tokens) {
			continue
		}
		valid := true
		for j, expected := range pattern {
			if j == 6 {
				valid = valid && !tokens[i+j].Literal && jvmDigits(tokens[i+j].Value)
			} else {
				valid = valid && !tokens[i+j].Literal && tokens[i+j].Value == expected
			}
		}
		if valid {
			next := i + len(pattern)
			if next < len(tokens) && tokens[next].Line == tokens[next-1].Line && tokens[next].Value != "}" && tokens[next].Value != ";" {
				continue
			}
			budget.requirement(Requirement{Kind: "java-toolchain", Value: tokens[i+6].Value, State: "conditional", Evidence: name, Condition: "Gradle script evaluation"})
		}
	}
}

func jvmInclude(row []gradlelexer.ScriptToken) ([]string, bool) {
	row = row[1:]
	if len(row) > 0 && row[len(row)-1].Value == ";" && !row[len(row)-1].Literal {
		row = row[:len(row)-1]
	}
	if len(row) > 0 && row[0].Value == "(" && !row[0].Literal {
		if len(row) < 2 || row[len(row)-1].Value != ")" || row[len(row)-1].Literal {
			return nil, false
		}
		row = row[1 : len(row)-1]
	}
	if len(row) > 0 && row[len(row)-1].Value == "," && !row[len(row)-1].Literal {
		row = row[:len(row)-1]
	}
	values := []string{}
	for i, t := range row {
		if i%2 == 0 {
			if !t.Literal {
				return nil, false
			}
			values = append(values, t.Value)
		} else if t.Value != "," || t.Literal {
			return nil, false
		}
	}
	return values, len(values) > 0 && len(row)%2 == 1
}
func jvmDigits(s string) bool { _, err := strconv.ParseUint(s, 10, 16); return err == nil }
