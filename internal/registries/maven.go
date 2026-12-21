package registries

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"

	"github.com/war-and-code/dircue/internal/xmlencoding"
)

const (
	mavenSettingsNS10 = "http://maven.apache.org/SETTINGS/1.0.0"
	mavenSettingsNS11 = "http://maven.apache.org/SETTINGS/1.1.0"
	mavenSettingsNS12 = "http://maven.apache.org/SETTINGS/1.2.0"
	xsiNamespace      = "http://www.w3.org/2001/XMLSchema-instance"
)

type mavenEntry struct {
	fields       map[string]string
	counts       map[string]int
	duplicate    bool
	repositories []mavenRepositoryEntry
}

type mavenRepositoryEntry struct {
	section string
	entry   *mavenEntry
}

func newMavenEntry() *mavenEntry {
	return &mavenEntry{fields: map[string]string{}, counts: map[string]int{}}
}

type mavenFrame struct {
	name    string
	xmlName xml.Name
	entry   *mavenEntry
}

// parseMavenSettings retains only bounded, allowlisted declaration fields.
// It deliberately ignores servers, proxies, localRepository and properties.
func parseMavenSettings(c *Configuration, content []byte) { parseMavenXML(c, content, false) }

func parseMavenPOM(c *Configuration, content []byte) { parseMavenXML(c, content, true) }

func parseMavenXML(c *Configuration, content []byte, pom bool) {
	content, err := xmlencoding.Decode(content)
	if err != nil {
		c.fail("invalid_xml", "invalid")
		return
	}
	decoder := xml.NewDecoder(bytes.NewReader(content))
	stack := make([]mavenFrame, 0, 8)
	rootSeen, closed := false, false
	rootNS := ""
	tokens := 0
	var capture strings.Builder
	captureField := ""
	captureOverflow := false
	captureNested := false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			c.fail("invalid_xml", "invalid")
			return
		}
		tokens++
		if tokens > MaxXMLTokens {
			c.fail("xml_token_limit", "incomplete")
			return
		}
		switch node := token.(type) {
		case xml.Directive:
			c.fail("unsupported_xml_directive", "unsupported")
			return
		case xml.ProcInst:
			if node.Target != "xml" || rootSeen {
				c.fail("unsupported_xml_instruction", "unsupported")
				return
			}
			end := bytes.Index(content, []byte("?>"))
			if tokens != 1 || end < 0 || end > 512 || !xmlDeclaration.Match(content[:end+2]) {
				c.fail("unsupported_xml_declaration", "unsupported")
				return
			}
		case xml.StartElement:
			if captureField != "" {
				captureNested = true
			}
			if closed {
				c.fail("invalid_xml", "invalid")
				return
			}
			if len(stack) == 0 {
				if rootSeen || (!pom && (node.Name.Local != "settings" || !supportedMavenNamespace(node.Name.Space))) || (pom && (node.Name.Local != "project" || (node.Name.Space != "" && node.Name.Space != "http://maven.apache.org/POM/4.0.0" && node.Name.Space != "http://maven.apache.org/POM/4.1.0"))) {
					c.fail("unsupported_xml_root", "unsupported")
					return
				}
				rootSeen = true
				rootNS = node.Name.Space
			} else if node.Name.Space != rootNS && (!pom || mavenPOMRelevant(appendFrameNames(stack, node.Name.Local))) {
				c.fail("unsupported_xml_namespace", "unsupported")
				return
			}
			if len(stack)+1 > MaxXMLDepth {
				c.fail("xml_depth_limit", "incomplete")
				return
			}
			if len(node.Attr) > 0 {
				seenAttrs := make(map[xml.Name]bool, len(node.Attr))
				unsupportedAttr := false
				for _, attr := range node.Attr {
					if seenAttrs[attr.Name] {
						c.fail("invalid_xml", "invalid")
						return
					}
					seenAttrs[attr.Name] = true
					if attr.Name.Space != "xmlns" && attr.Name.Local != "xmlns" && !(attr.Name.Space == xsiNamespace && attr.Name.Local == "schemaLocation") {
						unsupportedAttr = true
					}
				}
				if unsupportedAttr && (!pom || mavenPOMRelevant(appendFrameNames(stack, node.Name.Local))) {
					c.omit("unsupported_xml_attribute")
				}
			}
			name := node.Name.Local
			if pom && node.Name.Space != rootNS {
				name = ""
			}
			frame := mavenFrame{name: name, xmlName: node.Name}
			pathNames := appendFrameNames(stack, name)
			switch strings.Join(pathNames, "/") {
			case "settings/mirrors/mirror", "settings/profiles/profile", "settings/profiles/profile/repositories/repository", "settings/profiles/profile/pluginRepositories/pluginRepository", "project/profiles/profile", "project/profiles/profile/repositories/repository", "project/profiles/profile/pluginRepositories/pluginRepository", "project/repositories/repository", "project/pluginRepositories/pluginRepository":
				frame.entry = newMavenEntry()
			}
			if isMavenCapturePath(pathNames) {
				capture.Reset()
				captureField = name
				captureOverflow = false
				captureNested = false
			}
			if !pom && len(stack) == 1 && name != "mirrors" && name != "profiles" && name != "activeProfiles" && name != "localRepository" && name != "interactiveMode" && name != "offline" && name != "pluginGroups" && name != "servers" && name != "proxies" {
				c.omit("unsupported_maven_section")
			}
			if !pom && len(stack) == 1 && (name == "servers" || name == "proxies" || name == "localRepository" || name == "pluginGroups") {
				c.omit("unsupported_maven_section")
			}
			if len(stack) == 2 && stack[1].name == "profiles" && name != "profile" {
				c.omit("unsupported_maven_profile_entry")
			}
			if !pom && len(stack) == 3 && stack[1].name == "profiles" && stack[2].name == "profile" && name != "id" && name != "activation" && name != "properties" && name != "repositories" && name != "pluginRepositories" {
				c.omit("unsupported_maven_profile_entry")
			}
			if len(stack) == 3 && stack[1].name == "profiles" && stack[2].name == "profile" && (name == "activation" || name == "properties") {
				c.omit("unsupported_maven_profile_entry")
			}
			if (len(stack) == 3 && stack[1].name == "mirrors" && stack[2].name == "mirror" && name != "id" && name != "mirrorOf" && name != "url") ||
				(len(stack) == 5 && stack[1].name == "profiles" && stack[4].name == "repository" && name != "id" && name != "url") ||
				(len(stack) == 5 && stack[1].name == "profiles" && stack[4].name == "pluginRepository" && name != "id" && name != "url") ||
				(pom && len(stack) == 3 && ((stack[1].name == "repositories" && stack[2].name == "repository") || (stack[1].name == "pluginRepositories" && stack[2].name == "pluginRepository")) && name != "id" && name != "url") {
				c.omit("unsupported_maven_registry_field")
			}
			stack = append(stack, frame)
		case xml.EndElement:
			if len(stack) == 0 || stack[len(stack)-1].xmlName != node.Name {
				c.fail("invalid_xml", "invalid")
				return
			}
			pathNames := frameNames(stack)
			if captureField == node.Name.Local && isMavenCapturePath(pathNames) {
				text := strings.TrimSpace(capture.String())
				if captureOverflow {
					c.omit("maven_text_limit")
					recordMavenField(&stack, node.Name.Local, "", false)
				} else if captureNested {
					c.omit("unsupported_maven_nested_field")
					recordMavenField(&stack, node.Name.Local, "", false)
				} else if !recordMavenField(&stack, node.Name.Local, text, true) && node.Name.Local == "activeProfile" {
					c.add(qualify(c, Declaration{Section: "activeProfiles", Operation: "add", Semantics: "declared", Applicability: "unresolved", Name: label(text, "name")}))
				}
				captureField = ""
			}
			frame := stack[len(stack)-1]
			if frame.entry != nil {
				switch {
				case len(pathNames) == 3 && pathNames[1] == "mirrors" && pathNames[2] == "mirror":
					emitMavenMirror(c, frame.entry)
				case len(pathNames) == 3 && pathNames[1] == "profiles" && pathNames[2] == "profile":
					if frame.entry.duplicate {
						c.omit("duplicate_maven_field")
					} else {
						id := frame.entry.fields["id"]
						c.add(qualify(c, Declaration{Section: "profiles", Operation: "add", Semantics: "declared", Applicability: "unresolved", Name: label(id, "name")}))
					}
					profileID := frame.entry.fields["id"]
					if frame.entry.duplicate {
						profileID = ""
					}
					for _, repo := range frame.entry.repositories {
						emitMavenRepository(c, repo.entry, repo.section, profileID, true)
					}
				case pom && len(pathNames) == 3 && pathNames[1] == "repositories" && pathNames[2] == "repository":
					emitMavenRepository(c, frame.entry, "repositories", "", false)
				case pom && len(pathNames) == 3 && pathNames[1] == "pluginRepositories" && pathNames[2] == "pluginRepository":
					emitMavenRepository(c, frame.entry, "pluginRepositories", "", false)
				case len(pathNames) == 5 && pathNames[1] == "profiles" && pathNames[2] == "profile" && pathNames[3] == "repositories":
					queueMavenRepository(c, stack, frame.entry, "repositories")
				case len(pathNames) == 5 && pathNames[1] == "profiles" && pathNames[2] == "profile" && pathNames[3] == "pluginRepositories":
					queueMavenRepository(c, stack, frame.entry, "pluginRepositories")
				}
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				closed = true
			}
		case xml.CharData:
			if len(stack) == 0 && strings.TrimSpace(string(node)) != "" {
				c.fail("invalid_xml", "invalid")
				return
			}
			if captureField != "" {
				if capture.Len()+len(node) > MaxMavenTextBytes {
					captureOverflow = true
				} else if !captureOverflow {
					capture.Write(node)
				}
			}
		}
	}
	if !rootSeen || !closed || len(stack) != 0 {
		c.fail("invalid_xml", "invalid")
	}
}

// recordMavenField reserves every recognized occurrence, including a value
// that could not be retained. Otherwise a later duplicate could be silently
// ignored and an earlier value would be presented as unambiguous.
func recordMavenField(stack *[]mavenFrame, name, value string, valid bool) bool {
	if len(*stack) < 2 {
		return false
	}
	parent := &(*stack)[len(*stack)-2]
	if parent.entry == nil {
		return false
	}
	parent.entry.counts[name]++
	if parent.entry.counts[name] > 1 {
		parent.entry.duplicate = true
	} else if valid {
		parent.entry.fields[name] = value
	}
	return true
}

func supportedMavenNamespace(uri string) bool {
	return uri == "" || uri == mavenSettingsNS10 || uri == mavenSettingsNS11 || uri == mavenSettingsNS12
}

func appendFrameNames(stack []mavenFrame, name string) []string {
	names := make([]string, 0, len(stack)+1)
	for _, frame := range stack {
		names = append(names, frame.name)
	}
	return append(names, name)
}

func frameNames(stack []mavenFrame) []string {
	names := make([]string, 0, len(stack))
	for _, frame := range stack {
		names = append(names, frame.name)
	}
	return names
}

func isMavenCapturePath(p []string) bool {
	joined := strings.Join(p, "/")
	switch joined {
	case "settings/mirrors/mirror/id", "settings/mirrors/mirror/mirrorOf", "settings/mirrors/mirror/url",
		"settings/profiles/profile/id", "settings/profiles/profile/repositories/repository/id", "settings/profiles/profile/repositories/repository/url",
		"settings/profiles/profile/pluginRepositories/pluginRepository/id", "settings/profiles/profile/pluginRepositories/pluginRepository/url",
		"settings/activeProfiles/activeProfile",
		"project/profiles/profile/id", "project/profiles/profile/repositories/repository/id", "project/profiles/profile/repositories/repository/url",
		"project/profiles/profile/pluginRepositories/pluginRepository/id", "project/profiles/profile/pluginRepositories/pluginRepository/url",
		"project/repositories/repository/id", "project/repositories/repository/url", "project/pluginRepositories/pluginRepository/id", "project/pluginRepositories/pluginRepository/url":
		return true
	default:
		return false
	}
}

func emitMavenMirror(c *Configuration, entry *mavenEntry) {
	if entry.duplicate {
		c.omit("duplicate_maven_field")
		return
	}
	d := Declaration{Section: "mirrors", Operation: "add", Semantics: "declared", Applicability: "unresolved", Name: label(entry.fields["id"], "name"), Pattern: label(entry.fields["mirrorOf"], "pattern"), Endpoint: endpoint(entry.fields["url"])}
	c.add(qualify(c, d))
}

func queueMavenRepository(c *Configuration, stack []mavenFrame, entry *mavenEntry, section string) {
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i].name == "profile" && stack[i].entry != nil {
			stack[i].entry.repositories = append(stack[i].entry.repositories, mavenRepositoryEntry{section: section, entry: entry})
			return
		}
	}
	c.omit("unsupported_maven_repository_scope")
}

func emitMavenRepository(c *Configuration, entry *mavenEntry, section, profileID string, profile bool) {
	if entry.duplicate {
		c.omit("duplicate_maven_field")
		return
	}
	d := Declaration{Section: section, Operation: "add", Semantics: "declared", Applicability: "unresolved", Name: label(entry.fields["id"], "name"), Endpoint: endpoint(entry.fields["url"])}
	if profile && profileID != "" {
		d.Scope = label(profileID, "name")
	} else if profile {
		c.omit("unresolved_maven_profile_scope")
	}
	c.add(qualify(c, d))
}

// POM plugin and dependency configuration is opaque to registry extraction.
func mavenPOMRelevant(p []string) bool {
	if len(p) <= 1 {
		return true
	}
	switch p[1] {
	case "repositories", "pluginRepositories":
		return true
	case "profiles":
		if len(p) <= 3 {
			return true
		}
		switch p[3] {
		case "id", "activation", "repositories", "pluginRepositories":
			return true
		}
	}
	return false
}
