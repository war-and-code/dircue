package offlinebom

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/jsontext"
)

var fields = map[string]map[string]string{
	"cyclonedx-json": {"bomFormat": "string", "specVersion": "string", "version": "number", "components": "[]component", "metadata": "metadata", "dependencies": "[]dependency", "compositions": "[]composition"},
	"component":      {"bom-ref": "string", "type": "string", "name": "string", "group": "string", "version": "string", "purl": "string", "components": "[]component", "scope": "string", "evidence": "evidence", "hashes": "[]hash"},
	"composition":    {"aggregate": "string", "bom-ref": "string", "assemblies": "[]string", "dependencies": "[]string", "vulnerabilities": "[]string"},
	"metadata":       {"component": "component", "tools": "tools"},
	"tools":          {"components": "[]component", "services": "[]service"},
	"tool":           {"group": "string", "name": "string", "version": "string", "vendor": "string"},
	"service":        {"group": "string", "name": "string", "version": "string"},
	"evidence":       {"occurrences": "[]occurrence"},
	"occurrence":     {"location": "string"},
	"dependency":     {"ref": "string", "dependsOn": "[]string", "provides": "[]string"},
	"hash":           {"alg": "string", "content": "string"},
	"syft-json":      {"descriptor": "descriptor", "schema": "schema", "source": "source", "artifacts": "[]artifact", "artifactRelationships": "[]relationship"},
	"schema":         {"version": "string", "url": "string"},
	"descriptor":     {"name": "string", "version": "string"},
	"source":         {"id": "string", "name": "string", "version": "string", "type": "string", "metadata": "opaque"},
	"artifact":       {"id": "string", "name": "string", "version": "string", "type": "string", "purl": "string", "locations": "[]location"},
	"location":       {"path": "string", "accessPath": "string"},
	"relationship":   {"parent": "string", "child": "string", "type": "string"},
}

func validateJSON(data []byte, kind string, budget *Budget) error {
	if !jsontext.ValidUnicode(data) {
		return ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var read func(int, string) error
	read = func(depth int, shape string) error {
		if depth > 64 || budget.Nodes <= 0 {
			return ErrLimit
		}
		budget.Nodes--
		t, err := d.Token()
		if err != nil {
			return ErrInvalid
		}
		if shape == "tools" && t == json.Delim('[') {
			shape = "[]tool"
		}
		child, array := strings.CutPrefix(shape, "[]")
		if array && t != json.Delim('[') {
			return ErrInvalid
		}
		if shape == "string" {
			if _, ok := t.(string); !ok {
				return ErrInvalid
			}
		}
		if shape == "number" {
			if _, ok := t.(json.Number); !ok {
				return ErrInvalid
			}
		}
		if shape != "" && shape != "opaque" && shape != "string" && shape != "number" && !array && t != json.Delim('{') {
			return ErrInvalid
		}
		delim, compound := t.(json.Delim)
		if !compound {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				kt, err := d.Token()
				if err != nil {
					return ErrInvalid
				}
				key, ok := kt.(string)
				if !ok || seen[key] {
					return ErrInvalid
				}
				seen[key] = true
				if len(seen) > 100000 {
					return ErrLimit
				}
				next := fields[shape][key]
				if next == "" {
					for canonical := range fields[shape] {
						if strings.EqualFold(key, canonical) {
							return ErrInvalid
						}
					}
				}
				if err := read(depth+1, next); err != nil {
					return err
				}
			}
			// Reject malformed arrays of empty records before allocating the
			// corresponding typed slices in the second decoding pass.
			switch shape {
			case "component", "artifact":
				if !seen["name"] || !seen["type"] || shape == "artifact" && !seen["id"] {
					return ErrInvalid
				}
			case "service":
				if !seen["name"] {
					return ErrInvalid
				}
			case "composition":
				if !seen["aggregate"] {
					return ErrInvalid
				}
			case "dependency":
				if !seen["ref"] {
					return ErrInvalid
				}
			case "occurrence":
				if !seen["location"] {
					return ErrInvalid
				}
			}
			end, err := d.Token()
			if err != nil || end != json.Delim('}') {
				return ErrInvalid
			}
		case '[':
			for d.More() {
				if err := read(depth+1, child); err != nil {
					return err
				}
			}
			end, err := d.Token()
			if err != nil || end != json.Delim(']') {
				return ErrInvalid
			}
		default:
			return ErrInvalid
		}
		return nil
	}
	if err := read(0, kind); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return ErrInvalid
	}
	return nil
}
