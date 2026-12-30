package resolution

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/internal/versiontext"
	"github.com/war-and-code/dircue/v2/internal/xmlencoding"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func (rules NamespaceRules) Has(family string) bool {
	for _, r := range rules.rules {
		if r.Ecosystem == family {
			return true
		}
	}
	return false
}

type namespaceFact struct{ kind, value, name string }
type namespaceFacts struct {
	facts   []namespaceFact
	partial bool
}

func (out *namespaceFacts) add(kind, value, name string, budget, textBudget *int) bool {
	cost := len(kind) + len(value) + len(name)
	if *budget <= 0 || cost > *textBudget || len(out.facts) >= declarations.MaxObservationsPerManifest {
		out.partial = true
		return false
	}
	*budget--
	*textBudget -= cost
	out.facts = append(out.facts, namespaceFact{kind, value, name})
	return true
}

// ApplyFiles uses only selected, bounded input bytes; shared files are parsed once.
func (rules NamespaceRules) ApplyFiles(report *mapdoc.ResolutionReport, decl *declarations.Report, files []AdapterFile) {
	rules.applyDeclarations(report, decl)
	if report == nil || !rules.Has("pypi") && !rules.Has("nuget") && !rules.Has("gradle") {
		return
	}
	byPath := make(map[string]AdapterFile, len(files))
	for _, f := range files {
		if old, exists := byPath[f.Path]; exists && (old.Status == "changed" || old.SHA256 != f.SHA256 || old.Status != f.Status || !bytes.Equal(old.Data, f.Data)) {
			f.Status = "changed"
		}
		byPath[f.Path] = f
	}
	cache := map[string]namespaceFacts{}
	budget, textBudget := 100000, declarations.MaxOutputBytes
	for i := range report.Units {
		u := &report.Units[i]
		ns := u.NamespaceEvidence
		if ns == nil || ns.Status == "unsupported" {
			continue
		}
		family := namespaceFamily(u.Ecosystem)
		if family != "nuget" && family != "gradle" && family != "pypi" {
			continue
		}
		var requirements map[string]bool
		if family == "pypi" {
			if len(u.Relationships) > budget {
				ns.Status = "partial"
				continue
			}
			budget -= len(u.Relationships)
			requirements = pythonRequirementPaths(u)
		}
		seen := map[mapdoc.NamespaceMatch]bool{}
		for _, m := range ns.Matches {
			seen[m] = true
		}
		for _, in := range u.Inputs {
			if budget <= 0 {
				ns.Status = "partial"
				break
			}
			budget--
			base := path.Base(in.Path)
			switch family {
			case "nuget":
				if !resolutionrules.NuGetXMLInput(base) && !isNuGetProjectConfig(base) && !strings.EqualFold(base, "packages.config") {
					continue
				}
			case "gradle":
				if !strings.HasSuffix(base, ".versions.toml") && !slices.Contains(in.Roles, "version-catalog") {
					continue
				}
			case "pypi":
				if base != "pyproject.toml" && !requirements[in.Path] {
					continue
				}
			}
			f, ok := byPath[in.Path]
			if !ok || f.Status != "complete" || in.Status != "complete" || f.SHA256 != in.SHA256 {
				ns.Status = "partial"
				continue
			}
			facts, ok := cache[in.Path]
			if !ok {
				sum := sha256.Sum256(f.Data)
				if hex.EncodeToString(sum[:]) != f.SHA256 {
					ns.Status = "partial"
					continue
				}
				facts = readNamespaceFacts(family, f, &budget, &textBudget)
				cache[in.Path] = facts
			}
			if facts.partial {
				ns.Status = "partial"
			}
			for _, fact := range facts.facts {
				if budget <= 0 {
					ns.Status = "partial"
					break
				}
				budget--
				name := normalizeNamespace(family, fact.name)
				for _, r := range rules.rules {
					if r.Ecosystem != family || !r.matchesNormalized(name) {
						continue
					}
					m := mapdoc.NamespaceMatch{RuleID: r.ID, Manifest: in.Path, Kind: fact.kind, Coordinate: fact.value}
					if seen[m] {
						continue
					}
					cost := len(m.RuleID) + len(m.Manifest) + len(m.Kind) + len(m.Coordinate)
					if len(ns.Matches) >= 1024 || textBudget < cost || budget <= 0 {
						ns.Status = "partial"
						break
					}
					seen[m] = true
					ns.Matches = append(ns.Matches, m)
					budget--
					textBudget -= cost
				}
			}
		}
	}
}

func readNamespaceFacts(family string, f AdapterFile, budget, textBudget *int) namespaceFacts {
	if family == "pypi" {
		return readPythonNamespaceFacts(f, budget, textBudget)
	}
	out := namespaceFacts{}
	if family == "gradle" {
		obj, err := declarations.ValidateTOML(f.Data)
		if err != nil {
			out.partial = true
			return out
		}
		libs, ok := obj["libraries"].(map[string]any)
		if !ok {
			out.partial = obj["libraries"] != nil
			return out
		}
		versions, _ := obj["versions"].(map[string]any)
		keys := make([]string, 0, len(libs))
		for k := range libs {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, key := range keys {
			if *budget <= 0 {
				out.partial = true
				break
			}
			*budget--
			v := libs[key]
			if !validGradleCatalogLibrary(v, versions) {
				out.partial = true
				continue
			}
			coord := ""
			switch x := v.(type) {
			case string:
				coord = x
			case map[string]any:
				if m, ok := x["module"].(string); ok {
					coord = m
				} else {
					g, _ := x["group"].(string)
					n, _ := x["name"].(string)
					coord = g + ":" + n
				}
			}
			group, _, _ := strings.Cut(coord, ":")
			if versiontext.Withhold(versiontext.JVMVersion(coord)) {
				out.partial = true
				continue
			}
			if !out.add("gradle-catalog-library", coord, group, budget, textBudget) {
				break
			}
		}
		return out
	}
	decoded, err := xmlencoding.Decode(f.Data)
	if err != nil {
		return namespaceFacts{partial: true}
	}
	dec := xml.NewDecoder(bytes.NewReader(decoded))
	var stack []xml.Name
	config := strings.EqualFold(path.Base(f.Path), "packages.config") || isNuGetProjectConfig(path.Base(f.Path))
	rootSeen := false
	for {
		if *budget <= 0 {
			out.partial = true
			break
		}
		*budget--
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			out.partial = true
			break
		}
		switch x := tok.(type) {
		case xml.StartElement:
			stack = append(stack, x.Name)
			if len(stack) > 128 {
				out.partial = true
				return out
			}
			if len(stack) == 1 {
				if rootSeen {
					out.partial = true
					return out
				}
				rootSeen = true
				if (config && (!strings.EqualFold(x.Name.Local, "packages") || x.Name.Space != "")) || (!config && (!strings.EqualFold(x.Name.Local, "Project") || (x.Name.Space != "" && x.Name.Space != "http://schemas.microsoft.com/developer/msbuild/2003"))) {
					out.partial = true
					return out
				}
				continue
			}
			kind := ""
			attr := "Include"
			switch strings.ToLower(x.Name.Local) {
			case "package":
				if !config {
					continue
				}
				kind, attr = "package-reference", "id"
			case "packagereference":
				kind = "package-reference"
			case "packageversion":
				kind = "package-version"
			case "globalpackagereference":
				kind = "global-package-reference"
			case "packagedownload":
				kind = "package-download"
			default:
				continue
			}
			if config {
				if attr != "id" || len(stack) != 2 || x.Name.Space != "" {
					out.partial = true
					continue
				}
			} else if len(stack) != 3 || !strings.EqualFold(stack[1].Local, "ItemGroup") || stack[1].Space != stack[0].Space || x.Name.Space != stack[0].Space {
				out.partial = true
				continue
			}
			id, count, mutating := "", 0, false
			for _, a := range x.Attr {
				if a.Name.Space != "" {
					continue
				}
				if strings.EqualFold(a.Name.Local, attr) {
					id = a.Value
					count++
				}
				if !config && (strings.EqualFold(a.Name.Local, "Update") || strings.EqualFold(a.Name.Local, "Remove") || strings.EqualFold(a.Name.Local, "Exclude")) {
					mutating = true
				}
			}
			if mutating || count != 1 || len(id) > 100 || !namespaceID.MatchString(id) {
				out.partial = true
				continue
			}
			if !out.add(kind, id, id, budget, textBudget) {
				return out
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	if !rootSeen {
		out.partial = true
	}

	return out
}
