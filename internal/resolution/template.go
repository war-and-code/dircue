package resolution

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"
)

// templateMark starts the placeholder for the unknown result of an expression.
const templateMark = '\uE000'

// maxTemplateParts bounds the documents of one templated file.
const maxTemplateParts = 64

var (
	templateAction = regexp.MustCompile(`(?s)\{\{-?\s*(.*?)\s*-?\}\}`)
	templateAssign = regexp.MustCompile(`^\$[A-Za-z0-9_]*(\s*,\s*\$[A-Za-z0-9_]+)?\s*:?=`)
	templateSplit  = regexp.MustCompile(`(?m)^---[ \t]*(#.*)?\r?$`)
)

// readTemplate reads the parts of a templated YAML file that are there whatever
// its values are, and merges its documents like Helmfile does. Lists grow, and
// the first value of any other field stays. An error means that some part could
// not be read.
func readTemplate(data []byte) (map[string]any, error) {
	text, err := certainText(string(data))
	if err != nil {
		return nil, err
	}
	merged := map[string]any{}
	parts := templateSplit.Split(text, maxTemplateParts+1)
	if len(parts) > maxTemplateParts {
		return nil, errors.New("too many documents")
	}
	for _, part := range parts {
		if blankYAML([]byte(part)) {
			continue
		}
		var doc map[string]any
		if next := decodeAdapterYAML([]byte(part), &doc); next != nil {
			err = next
			continue
		}
		for key, value := range doc {
			old, present := merged[key]
			list, isList := old.([]any)
			more, adds := value.([]any)
			switch {
			case !present || old == nil:
				merged[key] = value
			case isList && adds:
				merged[key] = append(list[:len(list):len(list)], more...)
			}
		}
	}
	return maps.Clone(merged), err
}

// certainText drops the text inside conditions and loops. Any other expression
// becomes a placeholder, the same one for the same expression.
func certainText(text string) (string, error) {
	var out strings.Builder
	known := map[string]string{}
	depth, last := 0, 0
	for _, at := range templateAction.FindAllStringSubmatchIndex(text, -1) {
		if depth == 0 {
			out.WriteString(text[last:at[0]])
		}
		last = at[1]
		body := text[at[2]:at[3]]
		switch word, _, _ := strings.Cut(strings.ReplaceAll(body, "\n", " "), " "); {
		case word == "if" || word == "range" || word == "with" || word == "define" || word == "block":
			depth++
		case word == "end":
			if depth--; depth < 0 {
				return "", errors.New("unbalanced template")
			}
		case depth > 0 || body == "" || word == "else" || strings.HasPrefix(body, "/*") || templateAssign.MatchString(body) || wholeLine(text, at[0], at[1]):
			// No text, or text that adds to the document.
		default:
			if known[body] == "" {
				known[body] = fmt.Sprintf("%c%d", templateMark, len(known))
			}
			out.WriteString(known[body])
		}
	}
	if depth != 0 {
		return "", errors.New("unbalanced template")
	}
	out.WriteString(text[last:])
	return out.String(), nil
}

// wholeLine reports whether nothing else is on the lines from one offset to the
// other.
func wholeLine(text string, from, to int) bool {
	// Stop at the first other character. A line can hold many expressions.
	blank := func(c byte) bool { return c == ' ' || c == '\t' || c == '\r' }
	for from > 0 && blank(text[from-1]) {
		from--
	}
	for to < len(text) && blank(text[to]) {
		to++
	}
	return (from == 0 || text[from-1] == '\n') && (to == len(text) || text[to] == '\n')
}
