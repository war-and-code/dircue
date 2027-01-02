package offlinebom

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
)

type nativeComponent struct {
	Ref        string                          `json:"bom-ref"`
	Type       string                          `json:"type"`
	Scope      *string                         `json:"scope"`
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
		Tools     generatorSummary `json:"tools"`
	} `json:"metadata"`
	Compositions []struct{ Aggregate string } `json:"compositions"`
	Dependencies []dependency                 `json:"dependencies"`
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

var syft16 = regexp.MustCompile(`^16\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// Decode accepts only bytes explicitly supplied by its caller. Unknown JSON
// fields are permitted but still checked for depth, duplicate keys and nodes.
// Diagnostics contain fixed codes, never raw producer identifiers or paths.
func Decode(kind string, data []byte, budget *Budget) (*Report, error) {
	if len(data) > 16<<20 {
		return nil, ErrLimit
	}
	if kind != "cyclonedx-json" && kind != "syft-json" {
		return nil, ErrInvalid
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
		if doc.Format != "CycloneDX" || doc.Spec == "" {
			return nil, ErrInvalid
		}
		if doc.Spec != "1.5" && doc.Spec != "1.6" && doc.Spec != "1.7" {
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
		// Composition claims can overlap. Keep the distinct values, and never
		// allow a complete claim to override an incomplete one.
		aggregates := map[string]bool{}
		for _, entry := range doc.Compositions {
			switch entry.Aggregate {
			case "complete", "not_specified":
			case "unknown", "incomplete",
				"incomplete_first_party_only", "incomplete_third_party_only",
				"incomplete_first_party_proprietary_only", "incomplete_third_party_proprietary_only",
				"incomplete_first_party_opensource_only", "incomplete_third_party_opensource_only":
				r.reason("composition_incomplete")
			case "":
				return nil, ErrInvalid
			default:
				// Keep the report, but never its unrecognized text.
				r.reason("composition_incomplete")
				r.reason("unsupported_composition_aggregate")
				continue
			}
			aggregates[entry.Aggregate] = true
		}
		r.CompositionAggregates = slices.Sorted(maps.Keys(aggregates))
		r.SpecVersion = doc.Spec
		r.Generator, r.GeneratorVersion = doc.Metadata.Tools.name, doc.Metadata.Tools.version
		var add func(nativeComponent, bool) error
		add = func(c nativeComponent, root bool) error {
			// The mandatory component fields cannot be missing or wrong-shaped.
			if c.Name == "" || strings.TrimSpace(c.Type) == "" {
				return ErrInvalid
			}
			if c.Scope != nil && *c.Scope != "required" && *c.Scope != "optional" && *c.Scope != "excluded" {
				return ErrInvalid
			}
			if !validCycloneType(c.Type, doc.Spec) {
				// Retain the reference, locations and nested components without
				// interpreting a future type as a comparable package.
				c.Type, c.PURL = "opaque", ""
				r.reason("unsupported_component_type")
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
		if doc.Schema != nil {
			if doc.Schema.Version == "" {
				return nil, ErrInvalid
			}
			if len(doc.Schema.Version) > 128 || !syft16.MatchString(doc.Schema.Version) {
				return nil, ErrUnsupported
			}
			r.SpecVersion = doc.Schema.Version
			if r.SpecVersion != "16.1.10" {
				r.reason("report_schema_untested")
				// Only an added field separates versions with the same
				// revision. Another revision could describe packages in a
				// way this reader does not see.
				r.UntestedRevision = !strings.HasPrefix(r.SpecVersion, "16.1.")
			}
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
		slices.Sort(c.Locations)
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
	slices.Sort(r.Reasons)
	return r, nil
}

var hashLengths = map[string]int{"MD5": 32, "SHA-1": 40, "SHA-256": 64, "SHA-384": 96, "SHA-512": 128,
	"SHA3-256": 64, "SHA3-384": 96, "SHA3-512": 128, "BLAKE2B-256": 64, "BLAKE2B-384": 96, "BLAKE2B-512": 128, "BLAKE3": 64}

func makeComponent(c nativeComponent, root bool) Component {
	x := Component{RefSHA256: digest(c.Ref), Root: root, Kind: safeText(c.Type), Hashes: map[string]string{}, Locations: []string{}, Adjacency: "missing"}
	if c.Scope != nil {
		x.Scope = *c.Scope
	}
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
		if !matchesComponentName(ecosystem, key, c.Group, c.Name) {
			x.Conflict = true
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

// CycloneDX supports a legacy tools array and an object containing tools
// described as components or services. Neither is part of the inventory.
type generatorSummary struct{ name, version string }

func (g *generatorSummary) UnmarshalJSON(raw []byte) error {
	type tool struct{ Group, Name, Version string }
	var tools struct{ Components, Services []tool }
	if len(raw) > 0 && raw[0] == '[' {
		if err := json.Unmarshal(raw, &tools.Components); err != nil {
			return err
		}
	} else if err := json.Unmarshal(raw, &tools); err != nil {
		return err
	}
	for _, entries := range [][]tool{tools.Components, tools.Services} {
		for _, entry := range entries {
			name := safeGeneratorName(entry.Group, entry.Name)
			if name == "" {
				continue
			}
			version := safeText(entry.Version)
			if g.name != "" && (g.name != name || g.version != version) {
				g.name, g.version = "multiple", ""
				return nil
			}
			g.name, g.version = name, version
		}
	}
	return nil
}

func validCycloneType(kind, spec string) bool {
	switch kind {
	case "application", "framework", "library", "container", "platform", "operating-system", "device", "device-driver", "firmware", "file", "machine-learning-model", "data":
		return true
	case "cryptographic-asset":
		return spec != "1.5"
	}
	return false
}
