package resolution

import (
	"bytes"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/ecosystems"
	"gopkg.in/yaml.v3"
)

// dependencyFact answers one question about a manifest: does it declare any
// dependency? Unknown is the zero value, so an unread manifest never turns
// into a claim.
type dependencyFact uint8

const (
	dependenciesUnknown dependencyFact = iota
	dependenciesNone
	dependenciesDeclared
)

// keyFact looks for a nonempty table or list at any of the dotted paths. A *
// segment matches every key or list item, and a trailing = expects a string.
// A value of an unexpected type is unknown. In a list, an object needs one of
// the fields, which name its package.
func keyFact(doc any, fields []string, keys ...string) dependencyFact {
	return entryFact(doc, isEntry, fields, keys...)
}

func isString(v any) bool { _, ok := v.(string); return ok }

// isEntry reports whether a named entry has a type that some manager accepts
// for a package. No manager accepts a number or a truth value.
func isEntry(v any) bool {
	switch v.(type) {
	case string, map[string]any, []any:
		return true
	}
	return false
}

// isItem reports whether a list entry names a package.
func isItem(v any, fields []string) bool {
	if object, ok := v.(map[string]any); ok {
		return slices.ContainsFunc(fields, func(field string) bool { return hasText(object[field]) })
	}
	return isString(v) && hasText(v)
}

// hasText reports whether any text is in a value.
func hasText(v any) bool {
	switch v := v.(type) {
	case string:
		return strings.TrimSpace(v) != ""
	case map[string]any:
		for _, next := range v {
			if hasText(next) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(v, hasText)
	}
	return false
}

// stringFact is keyFact for the JSON formats that map each package name to one
// string. A list has no names, so only an empty one says something.
func stringFact(doc map[string]any, emptyList dependencyFact, sections ...string) dependencyFact {
	fact := dependenciesNone
	for _, section := range sections {
		value, present := doc[section]
		switch v := value.(type) {
		case map[string]any:
			fact = widen(fact, entryFact(doc, isString, nil, section))
		case []any:
			if len(v) == 0 {
				fact = widen(fact, emptyList)
				continue
			}
			fact = widen(fact, dependenciesUnknown)
		default:
			if present {
				fact = widen(fact, dependenciesUnknown)
			}
		}
	}
	return fact
}

// entryFact counts only the table entries that accept allows. A table or list
// that has no such entry, but is not empty either, is unknown.
func entryFact(doc any, accept func(any) bool, fields []string, keys ...string) dependencyFact {
	fact := dependenciesNone
	for _, key := range keys {
		name, scalar := strings.CutSuffix(key, "=")
		switch valueFact(doc, accept, fields, strings.Split(name, "."), scalar) {
		case dependenciesDeclared:
			return dependenciesDeclared
		case dependenciesUnknown:
			fact = dependenciesUnknown
		}
	}
	return fact
}

func valueFact(value any, accept func(any) bool, fields, keys []string, scalar bool) dependencyFact {
	if len(keys) == 0 {
		switch v := value.(type) {
		case nil:
			return dependenciesNone
		case map[string]any:
			if len(v) == 0 {
				return dependenciesNone
			}
			for _, entry := range v {
				if accept(entry) {
					return dependenciesDeclared
				}
			}
		case []any:
			if len(v) == 0 {
				return dependenciesNone
			}
			if slices.ContainsFunc(v, func(entry any) bool { return isItem(entry, fields) }) {
				return dependenciesDeclared
			}
		case string:
			if scalar && strings.TrimSpace(v) != "" {
				return dependenciesDeclared
			}
		}
		return dependenciesUnknown
	}
	switch v := value.(type) {
	case nil:
		return dependenciesNone
	case map[string]any:
		if keys[0] != "*" {
			next, ok := v[keys[0]]
			if !ok {
				return dependenciesNone
			}
			return valueFact(next, accept, fields, keys[1:], scalar)
		}
		fact := dependenciesNone
		for _, next := range v {
			fact = widen(fact, valueFact(next, accept, fields, keys[1:], scalar))
		}
		return fact
	case []any:
		if keys[0] != "*" {
			return dependenciesUnknown
		}
		fact := dependenciesNone
		for _, next := range v {
			fact = widen(fact, valueFact(next, accept, fields, keys[1:], scalar))
		}
		return fact
	}
	return dependenciesUnknown
}

// widen keeps the strongest answer. Unknown outranks none because one
// unreadable branch could hold a dependency.
func widen(f, g dependencyFact) dependencyFact {
	if f == dependenciesDeclared || g == dependenciesDeclared {
		return dependenciesDeclared
	}
	if f == dependenciesUnknown || g == dependenciesUnknown {
		return dependenciesUnknown
	}
	return dependenciesNone
}

// without drops keys that name a platform or language, not a package.
func without(doc map[string]any, section string, platform func(string) bool) map[string]any {
	deps, ok := doc[section].(map[string]any)
	if !ok {
		return doc
	}
	kept := make(map[string]any, len(deps))
	for name, v := range deps {
		if !platform(name) {
			kept[name] = v
		}
	}
	return map[string]any{section: kept}
}

func trimBOM(data []byte) []byte { return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")) }

// codeFact scans source text without evaluating it. Code that declares a
// dependency is evidence. Its absence is not, because a program can build the
// list in any other way.
func codeFact(code ecosystems.Code, declares *regexp.Regexp, accept func([]byte) bool) dependencyFact {
	if declares != nil && code.Find(declares, accept) {
		return dependenciesDeclared
	}
	return dependenciesUnknown
}

// catalogManifest is what one manifest of a shared-reader manager shows.
type catalogManifest struct {
	// unrelated means that another tool owns this file name here. unconfirmed
	// means that the content could not settle it.
	unrelated, unconfirmed bool
	needs                  dependencyFact
	// moved means that a setting names another location, and movable that one
	// might.
	off, moved, movable, unresolved bool
}

// readCatalog applies a catalog entry to one complete manifest.
func readCatalog(m *ecosystems.Manager, name string, data []byte) catalogManifest {
	format := m.Format
	switch ext := path.Ext(name); format {
	case ecosystems.JSON, ecosystems.JSONC, ecosystems.TOML, ecosystems.YAML:
		// Some managers accept a second manifest that is a program.
		if ext != ".json" && ext != ".jsonc" && ext != ".toml" && ext != ".yaml" && ext != ".yml" {
			format = ecosystems.Program
		}
	}
	var doc map[string]any
	var items []any
	var err error
	if m.Templated {
		doc, err = readTemplate(data)
		c := readCatalogDocument(m, name, data, doc)
		if err != nil || len(doc) == 0 {
			c.needs = dependenciesUnknown
		}
		for _, s := range m.Settings {
			// Only a part that might not apply, or that was not read, has it.
			if _, present := doc[s.Key]; !present && bytes.Contains(data, []byte(s.Key)) {
				c.unresolved = true
			}
		}
		return c
	}
	switch format {
	case ecosystems.JSON:
		doc, err = declarations.ValidateJSON(data)
	case ecosystems.JSONC:
		doc, err = declarations.ValidateJSONC(data)
	case ecosystems.TOML:
		doc, err = declarations.ValidateTOML(data)
	case ecosystems.YAML:
		doc, items, err = decodeYAMLDocument(data)
	default:
		return readCatalogText(m, name, data, format == ecosystems.Lines && !m.Open)
	}
	if err != nil {
		if !m.Ambiguous() || m.Confirm != nil && m.Confirm.Match(data) {
			return catalogManifest{unresolved: mentionsSetting(m, data)}
		}
		// Without the name of an identifying field, the file is something else.
		named := slices.ContainsFunc(slices.Concat(m.ConfirmKeys, m.ConfirmItems), func(key string) bool { return bytes.Contains(data, []byte(key)) })
		return catalogManifest{unrelated: !named, unconfirmed: named}
	}
	if m.Ambiguous() && !confirmed(m, doc, items) {
		return catalogManifest{unrelated: true}
	}
	var c catalogManifest
	if len(items) > 0 {
		// Only a manager whose list entries have known fields reads a list.
		if len(m.ConfirmItems) > 0 && slices.ContainsFunc(items, func(item any) bool { return isItem(item, m.ConfirmItems) }) {
			c.needs = dependenciesDeclared
		}
		return c
	}
	return readCatalogDocument(m, name, data, doc)
}

func readCatalogDocument(m *ecosystems.Manager, name string, data []byte, doc map[string]any) catalogManifest {
	c := catalogManifest{needs: keyFact(doc, m.Fields, m.Keys...)}
	whole := false
	if m.Declared != nil {
		found := false
		found, whole = m.Declared(doc)
		// An expression could stand for more than one value.
		whole = whole && !bytes.Contains(data, []byte("{{"))
		if found {
			c.needs = dependenciesDeclared
		}
	}
	if c.needs == dependenciesDeclared && m.Remote != nil && !anyValue(doc, m.Keys, m.Remote.MatchString) {
		c.needs = dependenciesUnknown
	}
	if c.needs == dependenciesNone && m.Open && !whole {
		c.needs = dependenciesUnknown
	}
	for _, s := range m.Settings {
		if s.Key != "" {
			value, present := doc[s.Key]
			c.setting(value, present, ecosystems.LockPath(firstLock(m), name), name)
		} else if s.File == "" && s.Match.Match(data) {
			c.off, c.movable = c.off || s.Off, c.movable || !s.Off
		}
	}
	return c
}

// mentionsSetting reports whether a manifest that cannot be read as a structure
// has the name of a lockfile setting.
func mentionsSetting(m *ecosystems.Manager, data []byte) bool {
	return slices.ContainsFunc(m.Settings, func(s ecosystems.Setting) bool { return s.Key != "" && bytes.Contains(data, []byte(s.Key)) })
}

func readCatalogText(m *ecosystems.Manager, name string, data []byte, whole bool) catalogManifest {
	var c catalogManifest
	code := m.SyntaxOf(name).Scan(data)
	if m.Confirm != nil && !code.Find(m.Confirm, nil) && !(m.ConfirmBlank && code.Blank()) {
		// An unfinished string or comment could hide the evidence.
		return catalogManifest{unrelated: code.Whole, unconfirmed: !code.Whole}
	}
	c.needs = codeFact(code, m.Declares, nil)
	if c.needs == dependenciesUnknown && whole && code.Whole {
		c.needs = dependenciesNone
	}
	for _, s := range m.Settings {
		if s.File == "" && s.Match != nil && code.Find(s.Match, nil) {
			c.off, c.movable = c.off || s.Off, c.movable || !s.Off
		}
	}
	return c
}

func firstLock(m *ecosystems.Manager) ecosystems.Lock {
	for _, l := range m.Locks {
		if l.Expected {
			return l
		}
	}
	return ecosystems.Lock{}
}

// setting applies a lockfile field that is false, a path, or an object with one.
func (c *catalogManifest) setting(value any, present bool, usual, manifest string) {
	if object, ok := value.(map[string]any); ok {
		if value, present = object["path"]; !present {
			return
		}
	}
	switch v := value.(type) {
	case nil:
		c.unresolved = c.unresolved || present
	case bool:
		c.off = c.off || !v
	case string:
		if strings.ContainsRune(v, templateMark) {
			c.unresolved = true
			return
		}
		// Joining would fold an absolute path into the directory.
		c.moved = c.moved || path.IsAbs(v) || path.Join(path.Dir(manifest), v) != usual
	default:
		c.unresolved = true
	}
}

func confirmed(m *ecosystems.Manager, doc map[string]any, items []any) bool {
	for _, key := range m.ConfirmKeys {
		if value, ok := doc[key]; ok && (!m.ConfirmEntries || listsNames(value, m.Fields)) {
			return true
		}
	}
	for _, item := range items {
		entry, _ := item.(map[string]any)
		for _, key := range m.ConfirmItems {
			if _, ok := entry[key]; ok {
				return true
			}
		}
	}
	return false
}

// listsNames reports whether a value is empty or a list with a plain name or an
// object that has one of the fields.
func listsNames(value any, fields []string) bool {
	entries, isList := value.([]any)
	if !isList || len(entries) == 0 {
		return isList || value == nil
	}
	return slices.ContainsFunc(entries, func(entry any) bool {
		object, _ := entry.(map[string]any)
		_, name := entry.(string)
		return name || slices.ContainsFunc(fields, func(field string) bool { return object[field] != nil })
	})
}

// decodeYAMLDocument reads one bounded mapping or one list.
func decodeYAMLDocument(data []byte) (doc map[string]any, items []any, err error) {
	if err = decodeAdapterYAML(data, &doc); err == nil {
		return doc, nil, nil
	}
	root, listErr := parseBoundedYAMLKind(data, 8192, yaml.SequenceNode)
	if listErr != nil {
		return nil, nil, err
	}
	err = root.Decode(&items)
	return nil, items, err
}

// anyValue reports whether a string below one of the top-level keys matches.
func anyValue(doc map[string]any, keys []string, match func(string) bool) bool {
	var walk func(any) bool
	walk = func(value any) bool {
		switch v := value.(type) {
		case string:
			return match(v)
		case map[string]any:
			for _, next := range v {
				if walk(next) {
					return true
				}
			}
		case []any:
			return slices.ContainsFunc(v, walk)
		}
		return false
	}
	return slices.ContainsFunc(keys, func(key string) bool { return walk(doc[key]) })
}

// yamlMapping decodes an optional mapping. A missing file is an empty mapping.
func (a *adapterInventory) yamlMapping(name string) (map[string]any, bool) {
	f, ok := a.files[name]
	if !ok {
		return nil, true
	}
	var doc map[string]any
	if f.Status != "complete" || !blankYAML(f.Data) && decodeAdapterYAML(f.Data, &doc) != nil {
		return nil, false
	}
	return doc, true
}

// blankYAML reports whether a file has nothing but space and comments. The YAML
// reader finds no document in it.
func blankYAML(data []byte) bool {
	for line := range bytes.Lines(data) {
		if line = bytes.TrimSpace(line); len(line) > 0 && line[0] != '#' {
			return false
		}
	}
	return true
}

// setting is one option of a settings file.
type setting struct {
	value string
	set   bool
	// unresolved means that the value depends on a variable, or that two
	// spellings of the option disagree.
	unresolved bool
}

// flag reads a boolean option. Any other text is unresolved.
func (s setting) flag() (value, known bool) {
	if !s.set {
		return false, true
	}
	value = s.value == "true"
	return value, !s.unresolved && (value || s.value == "false")
}

func newSetting(value string) setting {
	return setting{value: value, set: value != "" && value != "null", unresolved: strings.Contains(value, "${")}
}

// iniSetting returns the last value of a key in an .npmrc style file, before the
// first section. Keys are compared without case, hyphens or underscores because
// pnpm accepts both spellings. A value can have quotes and a trailing comment.
func iniSetting(data []byte, key string) setting {
	var s setting
	for _, line := range strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' || r == '\r' }) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' && strings.HasSuffix(line, "]") {
			break
		}
		k, v, ok := strings.Cut(line, "=")
		if settingKey(iniValue(k)) == key {
			if !ok {
				v = "true"
			}
			s = newSetting(iniValue(v))
		}
	}
	return s
}

// iniValue unquotes a value or ends it at an unescaped comment mark.
func iniValue(v string) string {
	v = strings.TrimSpace(v)
	if len(v) > 1 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		return v[1 : len(v)-1]
	}
	for i := 0; i < len(v); i++ {
		switch v[i] {
		case '\\':
			i++
		case ';', '#':
			return strings.TrimSpace(v[:i])
		}
	}
	return v
}

var settingSeparators = strings.NewReplacer("-", "", "_", "")

func settingKey(k string) string {
	return strings.ToLower(settingSeparators.Replace(strings.TrimSpace(k)))
}

// yamlSetting reads one scalar option of pnpm-workspace.yaml. Releases differ in
// whether they accept a spelling with hyphens, so its effect is unresolved.
func yamlSetting(doc map[string]any, key string) setting {
	var s setting
	for k, v := range doc {
		if settingKey(k) != key || v == nil {
			continue
		}
		next := setting{set: true, unresolved: true}
		switch v := v.(type) {
		case string:
			// A quoted "null" is text. Only an INI file spells null that way.
			next = newSetting(v)
			next.set = v != ""
		case bool:
			next = newSetting(strconv.FormatBool(v))
		}
		next.unresolved = next.unresolved || strings.ContainsAny(k, "-_")
		if s.set && next.set && s.value != next.value {
			return setting{set: true, unresolved: true}
		}
		if next.set {
			next.unresolved = next.unresolved || s.unresolved
			s = next
		}
	}
	return s
}
