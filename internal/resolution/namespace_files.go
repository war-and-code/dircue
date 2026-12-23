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

	"github.com/war-and-code/dircue/internal/declarations"
	"github.com/war-and-code/dircue/internal/xmlencoding"
	"github.com/war-and-code/dircue/pkg/mapdoc"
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

// ApplyFiles uses only selected, bounded input bytes; shared files are parsed once.
func (rules NamespaceRules) ApplyFiles(report *mapdoc.ResolutionReport, decl *declarations.Report, files []AdapterFile) {
	rules.applyDeclarations(report, decl)
	if report == nil || len(rules.rules) == 0 {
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
		if family != "nuget" && family != "gradle" {
			continue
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
			relevant := family == "nuget" && (nugetXMLInput(base) || isNuGetProjectConfig(base) || strings.EqualFold(base, "packages.config")) || family == "gradle" && strings.HasSuffix(base, ".versions.toml")
			if !relevant {
				continue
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
	out := namespaceFacts{}
	add := func(kind, value, name string) bool {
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
			if !add("gradle-catalog-library", coord, group) {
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
				if (config && (x.Name.Local != "packages" || x.Name.Space != "")) || (!config && (x.Name.Local != "Project" || (x.Name.Space != "" && x.Name.Space != "http://schemas.microsoft.com/developer/msbuild/2003"))) {
					out.partial = true
					return out
				}
				continue
			}
			isConfig := config && len(stack) == 2 && x.Name.Local == "package" && x.Name.Space == ""
			isItem := !config && len(stack) == 3 && stack[len(stack)-2].Local == "ItemGroup" && stack[len(stack)-2].Space == stack[0].Space && x.Name.Space == stack[0].Space && (x.Name.Local == "PackageVersion" || x.Name.Local == "PackageReference")
			if !isConfig && !isItem {
				if x.Name.Local == "PackageReference" || x.Name.Local == "PackageVersion" || (config && x.Name.Local == "package") {
					out.partial = true
				}
				continue
			}
			id, count, mutating := "", 0, false
			for _, a := range x.Attr {
				if a.Name.Space != "" {
					continue
				}
				if (isConfig && a.Name.Local == "id") || (isItem && a.Name.Local == "Include") {
					id = a.Value
					count++
				}
				if isItem && (a.Name.Local == "Update" || a.Name.Local == "Remove" || a.Name.Local == "Exclude") {
					mutating = true
				}
			}
			if mutating || count != 1 || len(id) > 100 || !namespaceID.MatchString(id) {
				out.partial = true
				continue
			}
			kind := "package-version"
			if x.Name.Local != "PackageVersion" {
				kind = "package-reference"
			}
			if !add(kind, id, id) {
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
