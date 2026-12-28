package gradlelexer

type ScriptToken struct {
	Value   string
	Literal bool
	Line    int
}

// Script validates balanced delimiters and keeps quoted syntax opaque for
// project membership and dependency readers. The registry reader uses Lex
// directly because it also needs explicit line breaks and slashy strings.
func Script(content []byte, kotlin bool) ([]ScriptToken, bool) {
	if len(content) > 1<<20 {
		return nil, false
	}
	raw, ok := Lex(string(content), kotlin)
	if !ok {
		return nil, false
	}
	return scriptTokens(raw)
}

func scriptTokens(raw []Token) ([]ScriptToken, bool) {
	out := make([]ScriptToken, 0, len(raw))
	stack := []byte{}
	for _, t := range raw {
		if t.Kind == 'r' {
			return nil, false
		}
		if t.Kind == '\n' {
			continue
		}
		value := t.Text
		if t.Kind == 'd' {
			value = "<dynamic>"
		} else if t.Kind != 'w' && t.Kind != 's' && t.Kind != 'n' {
			value = string(t.Kind)
		}
		if t.Kind != 's' && t.Kind != 'd' {
			switch t.Kind {
			case '(', '[', '{':
				stack = append(stack, t.Kind)
			case ')', ']', '}':
				if len(stack) == 0 {
					return nil, false
				}
				o := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if (t.Kind == ')' && o != '(') || (t.Kind == ']' && o != '[') || (t.Kind == '}' && o != '{') {
					return nil, false
				}
			}
		}
		out = append(out, ScriptToken{Value: value, Literal: t.Kind == 's', Line: t.Line})
	}
	return out, len(stack) == 0
}
