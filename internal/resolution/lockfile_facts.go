package resolution

import (
	"bytes"
	"path"
	"regexp"
	"slices"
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
// A value of an unexpected type is unknown.
func keyFact(doc any, keys ...string) dependencyFact {
	fact := dependenciesNone
	for _, key := range keys {
		name, scalar := strings.CutSuffix(key, "=")
		switch valueFact(doc, strings.Split(name, "."), scalar) {
		case dependenciesDeclared:
			return dependenciesDeclared
		case dependenciesUnknown:
			fact = dependenciesUnknown
		}
	}
	return fact
}

func valueFact(value any, keys []string, scalar bool) dependencyFact {
	if len(keys) == 0 {
		switch v := value.(type) {
		case nil:
			return dependenciesNone
		case map[string]any:
			if len(v) == 0 {
				return dependenciesNone
			}
			return dependenciesDeclared
		case []any:
			if len(v) == 0 {
				return dependenciesNone
			}
			return dependenciesDeclared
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
			return valueFact(next, keys[1:], scalar)
		}
		fact := dependenciesNone
		for _, next := range v {
			fact = widen(fact, valueFact(next, keys[1:], scalar))
		}
		return fact
	case []any:
		if keys[0] != "*" {
			return dependenciesUnknown
		}
		fact := dependenciesNone
		for _, next := range v {
			fact = widen(fact, valueFact(next, keys[1:], scalar))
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

// uncommented blanks the lines that only hold a comment.
func uncommented(text, comment string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), comment) {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}

// uncommentedXML drops comments. Comment markers inside CDATA are plain text,
// so a document with a CDATA section keeps only the part before the first one.
func uncommentedXML(text string) string {
	if strings.Contains(text, "<![CDATA[") {
		text, _, _ = strings.Cut(text, "<!--")
		return text
	}
	var b strings.Builder
	for {
		before, rest, found := strings.Cut(text, "<!--")
		b.WriteString(before)
		if !found {
			return b.String()
		}
		if _, text, found = strings.Cut(rest, "-->"); !found {
			return b.String()
		}
		b.WriteByte(' ')
	}
}

// programFact scans source text without evaluating it. A line that declares a
// dependency is evidence. Its absence is not, and an opener for a comment or
// string block could hide any line after it.
func programFact(data []byte, declares *regexp.Regexp, comment string, block []string) dependencyFact {
	if declares == nil {
		return dependenciesUnknown
	}
	lines := strings.Split(withoutBlocks(string(data), block), "\n")
	for _, line := range lines {
		line = strings.TrimRight(line, " \t\r")
		at := declares.FindStringIndex(line)
		if at == nil {
			continue
		}
		// The text up to the match can start a comment.
		if comment == "" || !strings.Contains(line[:at[0]], comment) && !strings.HasPrefix(strings.TrimSpace(line[at[0]:]), comment) {
			return dependenciesDeclared
		}
	}
	if comment == "" {
		return dependenciesUnknown
	}
	// A list can open on one line and name its first package on the next.
	for i, line := range lines {
		lines[i], _, _ = strings.Cut(line, comment)
	}
	if declares.MatchString(strings.Join(lines, "\n")) {
		return dependenciesDeclared
	}
	return dependenciesUnknown
}

// blockEnds pairs the openers of comments and docstrings with their closers.
var blockEnds = map[string]string{`"""`: `"""`, "'''": "'''", "/*": "*/", "/-": "-/", "{-": "-}", "<!--": "-->", "#[": "]#"}

// withoutBlocks removes the blocks that start a line of their own. It stops at
// the first one that starts elsewhere, nests, escapes or never ends, because
// the text after it could belong to a string or comment.
func withoutBlocks(text string, openers []string) string {
	var b strings.Builder
	for {
		at, open := -1, ""
		for _, o := range openers {
			if i := strings.Index(text, o); i >= 0 && (at < 0 || i < at) {
				at, open = i, o
			}
		}
		if at < 0 {
			b.WriteString(text)
			return b.String()
		}
		b.WriteString(text[:at])
		closer := blockEnds[open]
		body, rest, closed := strings.Cut(text[at+len(open):], closer)
		alone := strings.TrimSpace(text[strings.LastIndexByte(text[:at], '\n')+1:at]) == ""
		if closer == "" || !closed || !alone || strings.Contains(body, open) || strings.Contains(body, `\`) {
			return b.String()
		}
		// Keep the rest of the line apart from what precedes the block.
		b.WriteByte('\n')
		text = rest
	}
}

// catalogFact applies a catalog entry to one complete manifest.
func catalogFact(m *ecosystems.Manager, name string, data []byte) dependencyFact {
	format := m.Format
	switch ext := path.Ext(name); format {
	case ecosystems.JSON, ecosystems.JSONC, ecosystems.TOML, ecosystems.YAML:
		// Some managers accept a second manifest that is a program.
		if ext != ".json" && ext != ".jsonc" && ext != ".toml" && ext != ".yaml" && ext != ".yml" {
			format = ecosystems.Program
		}
	}
	var doc map[string]any
	var err error
	switch format {
	case ecosystems.Lines:
		fact := programFact(data, m.Declares, m.Comment, m.Block)
		if fact == dependenciesUnknown && !m.Open {
			fact = dependenciesNone
		}
		return fact
	case ecosystems.JSON, ecosystems.JSONC:
		doc, err = declarations.ValidateJSONC(data)
	case ecosystems.TOML:
		doc, err = declarations.ValidateTOML(data)
	case ecosystems.YAML:
		err = decodeAdapterYAML(data, &doc)
	default:
		return programFact(data, m.Declares, m.Comment, m.Block)
	}
	if err != nil {
		return dependenciesUnknown
	}
	fact := keyFact(doc, m.Keys...)
	if fact == dependenciesDeclared && m.Remote != nil && !anyValue(doc, m.Keys, m.Remote.MatchString) {
		fact = dependenciesUnknown
	}
	if fact == dependenciesNone && m.Open {
		fact = dependenciesUnknown
	}
	return fact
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
	if f.Status != "complete" || decodeAdapterYAML(f.Data, &doc) != nil {
		return nil, false
	}
	return doc, true
}

// iniSetting returns the last value of a key in an .npmrc style file. Keys are
// compared without case, hyphens or underscores because pnpm accepts both
// spellings.
func iniSetting(data []byte, key string) (string, bool) {
	value, found := "", false
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if settingKey(k) == key {
			value, found = strings.Trim(strings.TrimSpace(v), `"'`), true
			if !ok {
				value = "true"
			}
		}
	}
	return value, found
}

var settingSeparators = strings.NewReplacer("-", "", "_", "")

func settingKey(k string) string {
	return strings.ToLower(settingSeparators.Replace(strings.TrimSpace(k)))
}

// yamlSetting reads one scalar setting with the same key rules.
func yamlSetting(doc map[string]any, key string) (string, bool) {
	for k, v := range doc {
		if settingKey(k) != key {
			continue
		}
		b, err := yaml.Marshal(v)
		return strings.TrimSpace(string(b)), err == nil
	}
	return "", false
}
