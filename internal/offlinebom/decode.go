package offlinebom

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"
	"strings"
)

type nativeComponent struct {
	Ref        string                          `json:"bom-ref"`
	Type       string                          `json:"type"`
	Name       string                          `json:"name"`
	Group      string                          `json:"group"`
	Version    string                          `json:"version"`
	PURL       string                          `json:"purl"`
	Components []nativeComponent               `json:"components"`
	Hashes     []struct{ Alg, Content string } `json:"hashes"`
	Evidence   struct {
		Occurrences []struct{ Location string } `json:"occurrences"`
	} `json:"evidence"`
}

type dependency struct {
	Ref       string   `json:"ref"`
	DependsOn []string `json:"dependsOn"`
}

type cycloneDocument struct {
	Format     string            `json:"bomFormat"`
	Spec       string            `json:"specVersion"`
	Version    json.Number       `json:"version"`
	Components []nativeComponent `json:"components"`
	Metadata   struct {
		Component *nativeComponent `json:"component"`
		Tools     json.RawMessage  `json:"tools"`
	} `json:"metadata"`
	Dependencies []dependency `json:"dependencies"`
}

type syftDocument struct {
	Descriptor struct{ Name, Version string } `json:"descriptor"`
	Schema     *struct{ Version string }      `json:"schema"`
	Source     *struct{ ID, Type string }     `json:"source"`
	Artifacts  []struct {
		ID, Name, Version, Type, PURL string
		Locations                     []struct{ Path, AccessPath string } `json:"locations"`
	} `json:"artifacts"`
	Relationships []struct{ Parent, Child, Type string } `json:"artifactRelationships"`
}

// Decode accepts only bytes explicitly supplied by its caller. Unknown JSON
// fields are permitted but still checked for depth, duplicate keys and nodes.
// Diagnostics contain fixed codes, never raw producer identifiers or paths.
func Decode(kind string, data []byte, budget *Budget) (*Report, error) {
	if len(data) > 16<<20 {
		return nil, ErrLimit
	}
	if kind != "cyclonedx-json" && kind != "syft-json" {
		return nil, ErrUnsupported
	}
	if budget == nil {
		return nil, ErrLimit
	}
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	if err := validateJSON(data, kind, budget); err != nil {
		return nil, err
	}
	r := &Report{Components: []Component{}, Reasons: []string{}}
	refs := []string{}
	deps := []dependency{}
	if kind == "cyclonedx-json" {
		var doc cycloneDocument
		if json.Unmarshal(data, &doc) != nil {
			return nil, ErrInvalid
		}
		if doc.Format != "CycloneDX" || doc.Spec != "1.5" && doc.Spec != "1.6" {
			return nil, ErrUnsupported
		}
		if doc.Version != "" {
			n, err := doc.Version.Int64()
			if err != nil || n < 1 {
				return nil, ErrInvalid
			}
		}
		if doc.Components == nil && doc.Metadata.Component == nil {
			return nil, ErrInvalid
		}
		if doc.Components == nil {
			r.reason("inventory_missing")
			r.graphIncomplete = true
		}
		r.SpecVersion = doc.Spec
		r.Generator, r.GeneratorVersion = generator(doc.Metadata.Tools)
		var add func(nativeComponent, bool) error
		add = func(c nativeComponent, root bool) error {
			// The mandatory component fields cannot be missing or wrong-shaped.
			if c.Name == "" || !validCycloneType(c.Type, doc.Spec) {
				return ErrInvalid
			}
			for _, occ := range c.Evidence.Occurrences {
				if occ.Location == "" {
					return ErrInvalid
				}
				r.HasOccurrences = true
			}
			if budget.Components <= 0 {
				r.OmittedComponents++
				r.reason("component_limit_reached")
			} else {
				budget.Components--
				x := makeComponent(c, root)
				for _, occ := range c.Evidence.Occurrences {
					addLocation(&x, occ.Location, false)
				}
				r.Components = append(r.Components, x)
				refs = append(refs, c.Ref)
			}
			for _, child := range c.Components {
				if err := add(child, false); err != nil {
					return err
				}
			}
			return nil
		}
		if doc.Metadata.Component != nil {
			if err := add(*doc.Metadata.Component, true); err != nil {
				return nil, err
			}
		}
		for _, c := range doc.Components {
			if err := add(c, false); err != nil {
				return nil, err
			}
		}
		for _, entry := range doc.Dependencies {
			if entry.Ref == "" {
				return nil, ErrInvalid
			}
			for _, ref := range entry.DependsOn {
				if ref == "" {
					return nil, ErrInvalid
				}
			}
		}
		deps = doc.Dependencies
		r.HasGraph = len(deps) > 0
	} else {
		var doc syftDocument
		if json.Unmarshal(data, &doc) != nil || doc.Descriptor.Name != "syft" || doc.Artifacts == nil {
			return nil, ErrInvalid
		}
		if doc.Schema != nil && doc.Schema.Version != "16.1.10" {
			return nil, ErrUnsupported
		}
		if doc.Schema != nil {
			r.SpecVersion = doc.Schema.Version
		} else {
			r.SpecVersion = "unknown"
			r.reason("report_schema_unavailable")
		}
		r.Generator, r.GeneratorVersion = "syft", safeText(doc.Descriptor.Version)
		if doc.Source != nil && doc.Source.ID != "" {
			if budget.Components > 0 {
				budget.Components--
				r.Components = append(r.Components, Component{RefSHA256: digest(doc.Source.ID), Root: true, Kind: "source", Locations: []string{}, Adjacency: "missing"})
				refs = append(refs, doc.Source.ID)
			} else {
				r.OmittedComponents++
				r.reason("component_limit_reached")
			}
		}
		for _, a := range doc.Artifacts {
			if a.ID == "" || a.Name == "" || a.Type == "" {
				return nil, ErrInvalid
			}
			r.HasOccurrences = r.HasOccurrences || len(a.Locations) > 0
			if budget.Components <= 0 {
				r.OmittedComponents++
				r.reason("component_limit_reached")
				continue
			}
			budget.Components--
			x := makeComponent(nativeComponent{Ref: a.ID, Name: a.Name, Type: a.Type, Version: a.Version, PURL: a.PURL}, false)
			for _, loc := range a.Locations {
				p := loc.Path
				if p == "" {
					p = loc.AccessPath
				}
				virtual := doc.Source != nil && doc.Source.Type == "directory"
				if loc.AccessPath != "" && loc.AccessPath != p {
					clean, ok := cleanLocation(p, virtual)
					access, accessOK := cleanLocation(loc.AccessPath, virtual)
					if !ok || !accessOK || clean != access && !validNestedLocation(clean, access) {
						x.InvalidLocation = true
						continue
					}
					p = loc.AccessPath
				}
				addLocation(&x, p, virtual)
			}
			r.Components = append(r.Components, x)
			refs = append(refs, a.ID)
		}
		// Syft dependency-of means parent depends on neither child nor source:
		// the parent is the dependency, and the child is its dependent.
		byParent := map[string]int{}
		for _, relation := range doc.Relationships {
			if relation.Parent == "" || relation.Child == "" || relation.Type == "" {
				return nil, ErrInvalid
			}
			if relation.Type != "dependency-of" {
				continue
			}
			r.HasGraph = true
			idx, ok := byParent[relation.Child]
			if !ok {
				idx = len(deps)
				byParent[relation.Child] = idx
				deps = append(deps, dependency{Ref: relation.Child, DependsOn: []string{}})
			}
			deps[idx].DependsOn = append(deps[idx].DependsOn, relation.Parent)
		}
	}
	// Graph construction must see all identity conflicts, including conflicts
	// discovered across normalized PURLs, before assigning adjacency evidence.
	r.checkIdentities()
	r.buildGraph(refs, deps, budget)
	for i := range r.Components {
		c := &r.Components[i]
		sort.Strings(c.Locations)
		c.Locations = slices.Compact(c.Locations)
		if c.InvalidLocation {
			r.reason("component_location_withheld_or_unconfined")
		}
		if c.Conflict {
			r.reason("conflicting_component_identity")
		}
		if c.PURL == "" && !c.Root {
			r.OpaqueNodes++
			r.reason("package_url_withheld_or_invalid")
		}
	}
	sort.Strings(r.Reasons)
	return r, nil
}

var hashLengths = map[string]int{"MD5": 32, "SHA-1": 40, "SHA-256": 64, "SHA-384": 96, "SHA-512": 128,
	"SHA3-256": 64, "SHA3-384": 96, "SHA3-512": 128, "BLAKE2B-256": 64, "BLAKE2B-384": 96, "BLAKE2B-512": 128, "BLAKE3": 64}

func makeComponent(c nativeComponent, root bool) Component {
	x := Component{RefSHA256: digest(c.Ref), Root: root, Kind: safeText(c.Type), Hashes: map[string]string{}, Locations: []string{}, Adjacency: "missing"}
	p, ecosystem, key, version, valid := NormalizePURL(c.PURL)
	if valid {
		if c.Version != "" {
			if !safeVersion(c.Version, ecosystem) {
				x.Conflict = true
			} else if version == "" {
				version = c.Version
				before, query, hasQuery := strings.Cut(p, "?")
				p = before + "@" + encodePart(version)
				if hasQuery {
					p += "?" + query
				}
			} else if version != c.Version {
				x.Conflict = true
			}
		}
		x.PURL, x.Ecosystem, x.Key, x.Version = p, ecosystem, key, version
		if len(x.PURL) > 4096 {
			x.PURL, x.Ecosystem, x.Key, x.Version = "", "", "", ""
			x.Conflict = true
		}
		name := key
		if ecosystem == "maven" {
			_, name, _ = strings.Cut(key, ":")
		} else if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		switch {
		case ecosystem == "maven":
			group, _, _ := strings.Cut(key, ":")
			if c.Name != name || c.Group != "" && c.Group != group {
				x.Conflict = true
			}
		case len(c.Name) > 4096:
			x.Conflict = true
		default:
			nameParts := strings.Split(c.Name, "/")
			for i := range nameParts {
				nameParts[i] = encodePart(nameParts[i])
			}
			_, _, reported, _, nameOK := NormalizePURL("pkg:" + ecosystem + "/" + strings.Join(nameParts, "/"))
			if !nameOK || reported != name && reported != key {
				x.Conflict = true
			}
			if ecosystem == "npm" && c.Group != "" && key != c.Group+"/"+name {
				x.Conflict = true
			}
		}
	} else if c.PURL != "" {
		x.Conflict = true
	}
	if x.Kind == "" {
		x.Conflict = true
	}
	for _, h := range c.Hashes {
		alg := strings.ToUpper(h.Alg)
		size := hashLengths[alg]
		if size == 0 {
			x.Conflict = true
			continue
		}
		if len(h.Content) != size || strings.Trim(h.Content, "0123456789abcdefABCDEF") != "" {
			x.Conflict = true
			continue
		}
		value := strings.ToLower(h.Content)
		if previous, found := x.Hashes[alg]; found && previous != value {
			x.Conflict = true
		}
		x.Hashes[alg] = value
	}
	return x
}

func addLocation(c *Component, p string, virtual bool) {
	if clean, ok := cleanLocation(p, virtual); ok {
		c.Locations = append(c.Locations, clean)
	} else {
		c.InvalidLocation = true
	}
}

func (r *Report) reason(s string) {
	for _, v := range r.Reasons {
		if v == s {
			return
		}
	}
	r.Reasons = append(r.Reasons, s)
}
func digest(s string) string {
	if s == "" {
		return ""
	}
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func generator(raw json.RawMessage) (string, string) {
	if len(raw) == 0 {
		return "", ""
	}
	var tools []struct{ Name, Version string }
	if raw[0] == '[' {
		_ = json.Unmarshal(raw, &tools)
	} else {
		var object struct {
			Components []struct{ Name, Version string }
		}
		_ = json.Unmarshal(raw, &object)
		tools = object.Components
	}
	// One deterministic summary; distinct producers are retained as a neutral
	// marker rather than inventing an identity from their concatenated strings.
	name, version := "", ""
	for _, tool := range tools {
		n, v := safeText(tool.Name), safeText(tool.Version)
		if n == "" {
			continue
		}
		if name != "" && (name != n || version != v) {
			return "multiple", ""
		}
		name, version = n, v
	}
	return name, version
}

func validCycloneType(kind, spec string) bool {
	switch kind {
	case "application", "framework", "library", "container", "operating-system", "device", "device-driver", "firmware", "file", "machine-learning-model", "data":
		return true
	case "cryptographic-asset":
		return spec == "1.6"
	}
	return false
}
