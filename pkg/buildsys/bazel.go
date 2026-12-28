package buildsys

import (
	build "github.com/bazel-contrib/buildtools/v10/build"
	"strings"
)

func parseBazel(src string, r *Result) {
	if !boundedNesting(src) {
		r.reason("syntax_depth_limit")
		return
	}
	f, err := build.ParseBuild("BUILD", []byte(src))
	if err != nil {
		r.reason("invalid_starlark")
		return
	}
	loaded := map[string]bool{}
	for _, stmt := range f.Stmt {
		if l, ok := stmt.(*build.LoadStmt); ok {
			r.reason("unresolved_rule_origin")
			for _, id := range l.To {
				loaded[id.Name] = true
			}
		}
	}
	for _, stmt := range f.Stmt {
		c, ok := stmt.(*build.CallExpr)
		if !ok {
			continue
		}
		id, ok := c.X.(*build.Ident)
		if !ok {
			r.reason("unresolved_rule_origin")
			continue
		}
		switch id.Name {
		case "cc_library", "cc_binary", "go_binary", "py_library", "py_binary", "cc_test":
		default:
			r.reason("unresolved_rule_origin")
			continue
		}
		if loaded[id.Name] {
			r.reason("unresolved_rule_origin")
			continue
		}
		name := ""
		deps := []string{}
		for _, expr := range c.List {
			a, ok := expr.(*build.AssignExpr)
			if !ok {
				continue
			}
			key, ok := a.LHS.(*build.Ident)
			if !ok {
				continue
			}
			switch key.Name {
			case "name":
				if value, ok := a.RHS.(*build.StringExpr); ok {
					name = value.Value
				}
			case "deps", "srcs":
				list, ok := a.RHS.(*build.ListExpr)
				if !ok {
					r.reason("computed_" + key.Name)
					continue
				}
				for _, v := range list.List {
					s, ok := v.(*build.StringExpr)
					if !ok {
						r.reason("computed_" + key.Name)
						continue
					}
					if key.Name == "deps" {
						deps = append(deps, s.Value)
					}
				}
			}
		}
		if !safe(name) {
			r.reason("computed_target")
			continue
		}
		r.add(Fact{Kind: "bazel-" + id.Name, Name: name, State: "conditional"})
		for _, dep := range deps {
			if strings.HasPrefix(dep, ":") && safe(strings.TrimPrefix(dep, ":")) {
				r.add(Fact{Kind: "build-link", Name: name, Target: strings.TrimPrefix(dep, ":"), State: "conditional"})
			} else if pkg, target, ok := strings.Cut(strings.TrimPrefix(dep, "//"), ":"); strings.HasPrefix(dep, "//") && ok && pkg != "external" && !strings.HasPrefix(pkg, "external/") && (pkg == "" || safe(pkg)) && safe(target) {
				r.add(Fact{Kind: "build-link", Name: name, Target: dep, State: "conditional"})
			} else {
				r.reason("external_or_cross_package_dependency")
			}
		}
	}
}

// Reject excessive syntactic nesting before entering the recursive parser.
func boundedNesting(s string) bool {
	depth := 0
	quote := byte(0)
	triple := false
	comment := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if comment {
			if c == '\n' {
				comment = false
			}
			continue
		}
		if quote != 0 {
			if c == '\\' {
				i++
				continue
			}
			if c == quote {
				if !triple {
					quote = 0
				} else if i+2 < len(s) && s[i+1] == quote && s[i+2] == quote {
					quote = 0
					triple = false
					i += 2
				}
			}
			continue
		}
		if c == '#' {
			comment = true
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			if i+2 < len(s) && s[i+1] == c && s[i+2] == c {
				triple = true
				i += 2
			}
			continue
		}
		if c == '(' || c == '[' || c == '{' {
			depth++
			if depth > 128 {
				return false
			}
		}
		if c == ')' || c == ']' || c == '}' {
			depth--
			if depth < 0 {
				return false
			}
		}
	}
	return true
}
