package manifestfacts

import (
	"encoding/json"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
)

// xmlSignals hashes selected subtrees with a shared work budget. No source
// strings are retained. An empty digest means the independent evidence was limited.
func xmlSignals(root element, nuget bool) (exclusions, indirection, profiles, imports string, unmodeled bool) {
	var ex, ind, pro, imp []string
	budget := 4 << 20
	count := 0
	complete := true
	add := func(dst *[]string, key string, e element) {
		if !complete {
			return
		}
		count++
		if count > 2048 {
			complete = false
			return
		}
		b, err := json.Marshal(e)
		if err != nil || len(b) > budget {
			complete = false
			return
		}
		budget -= len(b)
		*dst = append(*dst, digest(append(append([]byte(key), 0), b...)))
	}
	var walk func(element, string, string, bool, string)
	walk = func(e element, parent, dependency string, managed bool, conditions string) {
		if !complete {
			return
		}
		if e.XMLName.Local == "dependencyManagement" {
			managed = true
		}
		if e.XMLName.Local == "dependency" {
			g, a, typ, class, scope := "", "", "", "", ""
			for _, c := range e.Children {
				switch c.XMLName.Local {
				case "groupId":
					g = strings.TrimSpace(string(c.Content))
				case "artifactId":
					a = strings.TrimSpace(string(c.Content))
				case "type":
					typ = strings.TrimSpace(string(c.Content))
				case "classifier":
					class = strings.TrimSpace(string(c.Content))
				case "scope":
					scope = strings.TrimSpace(string(c.Content))
				}
			}
			dependency = g + ":" + a + ":" + typ + ":" + class
			if !nuget && managed && (scope == "import" || strings.ContainsAny(scope, "$@{}")) {
				add(&imp, dependency, e)
			}
		}
		if nuget {
			if strings.EqualFold(e.XMLName.Local, "Import") {
				add(&imp, parent+":"+conditions, e)
			}
		} else {
			switch e.XMLName.Local {
			case "version":
				if parent == "dependency" {
					v := strings.TrimSpace(string(e.Content))
					if v == "" || strings.EqualFold(v, "RELEASE") || strings.EqualFold(v, "LATEST") {
						unmodeled = true
					}
				}
			case "exclusions":
				add(&ex, dependency, e)
			case "properties":
				add(&ind, parent, e)
			case "profiles":
				add(&pro, parent, e)
				unmodeled = true
			}
			if strings.ContainsAny(string(e.Content), "$@{}") && parent == "dependency" {
				add(&ind, dependency+":"+e.XMLName.Local, e)
				unmodeled = true
			}
		}
		for _, a := range e.Attr {
			if strings.EqualFold(a.Name.Local, "Condition") {
				unmodeled = true
				conditions = digest([]byte(conditions + "\x00" + a.Value))
			}
		}
		for _, child := range e.Children {
			walk(child, e.XMLName.Local, dependency, managed, conditions)
		}
	}
	walk(root, "", "", false, "")
	if !complete {
		return "", "", "", "", true
	}
	hash := func(v []string) string { b, _ := json.Marshal(v); return digest(b) }
	if nuget {
		return "", "", "", hash(imp), unmodeled
	}
	return hash(ex), hash(ind), hash(pro), hash(imp), unmodeled
}
func mavenDetails(data []byte) File {
	root, trivia, directive, ok := parseXML(data, "project")
	if !ok {
		return File{}
	}
	ex, ind, pro, imp, unmodeled := xmlSignals(root, false)
	remainder, order, tokens := mavenTree(root)
	if remainder != "" {
		remainder = digest([]byte(remainder + trivia))
	}
	unmodeled = unmodeled || directive
	return File{RemainderSHA256: remainder, OrderSHA256: order, Order: tokens, ExclusionsSHA256: ex, IndirectionSHA256: ind, ProfilesSHA256: pro, ImportsSHA256: imp, Unmodeled: unmodeled}
}
func (f *File) observeNuGet(data []byte) {
	root, trivia, directive, ok := parseXML(data, "Project")
	if !ok {
		return
	}
	_, _, _, f.ImportsSHA256, f.Unmodeled = xmlSignals(root, true)
	f.Unmodeled = f.Unmodeled || directive
	if resolutionrules.MemberRole("nuget", f.Path) == "" {
		// Imported configuration is structural in full, including package items.
		f.RemainderSHA256 = f.SHA256
	} else if remainder := nugetTree(root); remainder != "" {
		f.RemainderSHA256 = digest([]byte(remainder + trivia))
	}
	if f.RemainderSHA256 != "" {
		f.OrderSHA256 = digest([]byte("nuget-unordered"))
	}
}
