package manifestfacts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"golang.org/x/mod/modfile"
)

// parseXML bounds both the tree size and recursion before decoding.
func parseXML(data []byte, rootName string) (element, string, bool, bool) {
	pre := xml.NewDecoder(bytes.NewReader(data))
	depth, count := 0, 0
	trivia := sha256.New()
	hasDirective := false
	for {
		tok, err := pre.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return element{}, "", false, false
		}
		count++
		if count > 100000 {
			return element{}, "", false, false
		}
		switch t := tok.(type) {
		case xml.Comment:
			fmt.Fprintf(trivia, "comment:%d:%d:", count, len(t))
			trivia.Write(t)
		case xml.ProcInst:
			fmt.Fprintf(trivia, "pi:%d:%d:%s:%d:", count, len(t.Target), t.Target, len(t.Inst))
			trivia.Write(t.Inst)
		case xml.Directive:
			hasDirective = true
			fmt.Fprintf(trivia, "directive:%d:%d:", count, len(t))
			trivia.Write(t)
		case xml.StartElement:
			depth++
			if depth > 128 {
				return element{}, "", false, false
			}
		case xml.EndElement:
			depth--
		}
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	var root element
	if d.Decode(&root) != nil || root.XMLName.Local != rootName {
		return element{}, "", false, false
	}
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return element{}, "", false, false
		}
		switch v := tok.(type) {
		case xml.Comment, xml.ProcInst:
			// Legal XML epilog trivia was already included in its digest.
		case xml.CharData:
			if strings.TrimSpace(string(v)) != "" {
				return element{}, "", false, false
			}
		default:
			return element{}, "", false, false
		}
	}
	// encoding/xml merges text on both sides of child elements. Such mixed
	// content cannot be faithfully reconstructed by this structural model.
	var pure func(element) bool
	pure = func(e element) bool {
		if len(e.Children) > 0 && strings.TrimSpace(string(e.Content)) != "" {
			return false
		}
		for _, child := range e.Children {
			if !pure(child) {
				return false
			}
		}
		return true
	}
	if !pure(root) {
		return element{}, "", false, false
	}
	return root, hex.EncodeToString(trivia.Sum(nil)), hasDirective, true
}

func nugetTree(root element) (string, string) {
	var visit func(*element, bool) bool
	visit = func(e *element, conditional bool) bool {
		for _, a := range e.Attr {
			if strings.EqualFold(a.Name.Local, "Condition") {
				conditional = true
			}
		}
		if e.XMLName.Local == "PackageReference" {
			if conditional {
				return false
			}
			id, version := "", ""
			hasVersion := false
			seen := map[string]bool{}
			for _, a := range e.Attr {
				name := strings.ToLower(a.Name.Local)
				if seen[name] {
					return false
				}
				seen[name] = true
				switch name {
				case "include":
					id = a.Value
				case "version":
					version = a.Value
					hasVersion = true
				default:
					return false
				}
			}
			for _, ch := range e.Children {
				if ch.XMLName.Local != "Version" || hasVersion || len(ch.Attr) > 0 || len(ch.Children) > 0 {
					return false
				}
				version = strings.TrimSpace(string(ch.Content))
				hasVersion = true
			}
			if id == "" || strings.ContainsAny(id+version, "$@{}\n\r") {
				return false
			}
			return true
		}
		if strings.TrimSpace(string(e.Content)) == "" {
			e.Content = nil
		}
		var children []element
		for i := range e.Children {
			child := e.Children[i]
			if !visit(&child, conditional) {
				return false
			}
			if child.XMLName.Local == "PackageReference" {
				continue
			}
			children = append(children, child)
		}
		e.Children = children
		return true
	}
	if !visit(&root, false) {
		return "", ""
	}
	b, err := json.Marshal(root)
	if err != nil {
		return "", ""
	}
	return digest(b), digest([]byte("nuget-unordered"))
}

func gomod(data []byte) (string, string) {
	f, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		return "", ""
	}
	seen := map[string]bool{}
	for _, r := range f.Require {
		if seen[r.Mod.Path] {
			return "", ""
		}
		seen[r.Mod.Path] = true
	}
	// DropRequire scans the complete list for each path. Bound that work.
	if len(f.Require) > 512 {
		return "", ""
	}
	requires := append([]*modfile.Require(nil), f.Require...)
	for _, r := range requires {
		if !r.Indirect {
			if f.DropRequire(r.Mod.Path) != nil {
				return "", ""
			}
		}
	}
	f.Cleanup()
	b, err := f.Format()
	if err != nil {
		return "", ""
	}
	return digest(b), digest([]byte("go-unordered"))
}

func cargo(data []byte) (string, string) {
	obj, err := declarations.ValidateTOML(data)
	if err != nil {
		return "", ""
	}
	for _, key := range []string{"dependencies", "dev-dependencies", "build-dependencies"} {
		raw, ok := obj[key]
		if !ok {
			continue
		}
		deps, ok := raw.(map[string]any)
		if !ok {
			return "", ""
		}
		for _, v := range deps {
			if _, ok := v.(string); !ok {
				return "", ""
			}
		}
		delete(obj, key)
	}
	// Target-specific tables, workspace inheritance and other complex forms are
	// left in the remainder; only plain string dependencies are masked.
	var valid func(any, int) bool
	valid = func(v any, depth int) bool {
		if depth > 128 {
			return false
		}
		switch x := v.(type) {
		case map[string]any:
			for _, z := range x {
				if !valid(z, depth+1) {
					return false
				}
			}
			return true
		case []any:
			for _, z := range x {
				if !valid(z, depth+1) {
					return false
				}
			}
			return true
		case string, bool, int64, uint64, float64:
			return true
		default:
			return false
		}
	}
	if !valid(obj, 0) {
		return "", ""
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return "", ""
	}
	return digest(b), digest([]byte("cargo-unordered"))
}

var requirementName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*`)

var plainRequirement = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(?:\s*(?:===|==|!=|~=|<=|>=|<|>)\s*[A-Za-z0-9][A-Za-z0-9.*+_-]*)?(?:\s*,\s*(?:===|==|!=|~=|<=|>=|<|>)\s*[A-Za-z0-9][A-Za-z0-9.*+_-]*)*$`)

func requirements(data []byte) (string, string) {
	var remainder, order []string
	for _, line := range strings.Split(string(data), "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		if strings.HasPrefix(s, "#") {
			remainder = append(remainder, s)
			continue
		}
		if !plainRequirement.MatchString(s) {
			return "", ""
		}
		order = append(order, strings.ToLower(requirementName.FindString(s)))
	}
	b, _ := json.Marshal(remainder)
	o, _ := json.Marshal(order)
	return digest(b), digest(o)
}

var gradleLiteral = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_]*)\s*\(?\s*["']([A-Za-z0-9_.-]+:[A-Za-z0-9_.-]+):[A-Za-z0-9_.+\[\](),-]+["']\s*\)?\s*$`)

func gradle(data []byte) (string, string) {
	var remainder, order []string
	in := false
	for _, line := range strings.Split(string(data), "\n") {
		s := strings.TrimSpace(line)
		if in {
			if s == "}" {
				in = false
				remainder = append(remainder, "}")
				continue
			}
			if s == "" || strings.HasPrefix(s, "//") {
				remainder = append(remainder, s)
				continue
			}
			matches := gradleLiteral.FindStringSubmatch(s)
			if matches == nil {
				return "", ""
			}
			order = append(order, matches[1]+":"+matches[2])
			continue
		}
		if s == "dependencies {" {
			in = true
			remainder = append(remainder, s)
			continue
		}
		if strings.Contains(s, "dependencies") {
			return "", ""
		}
		remainder = append(remainder, s)
	}
	if in {
		return "", ""
	}
	b, _ := json.Marshal(remainder)
	o, _ := json.Marshal(order)
	return digest(b), digest(o)
}

var catalogCoordinate = regexp.MustCompile(`^[A-Za-z0-9_.-]+:[A-Za-z0-9_.-]+:[A-Za-z0-9_.+\[\](),-]+$`)

func catalogRemainder(obj map[string]any) (string, string) {
	if raw, ok := obj["libraries"]; ok {
		deps, ok := raw.(map[string]any)
		if !ok {
			return "", ""
		}
		// Catalog aliases are referenced by build scripts: preserve their names
		// and coordinates, masking only literal versions.
		for key, v := range deps {
			s, ok := v.(string)
			if !ok || !catalogCoordinate.MatchString(s) {
				return "", ""
			}
			i := strings.LastIndexByte(s, ':')
			deps[key] = s[:i]
		}
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return "", ""
	}
	return digest(b), digest([]byte("catalog-unordered"))
}
