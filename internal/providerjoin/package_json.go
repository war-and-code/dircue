package providerjoin

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/jsontext"
)

// Check the envelope before decoding into slices of large structs. The byte
// limit alone permits millions of null or empty array elements. This hard
// safety bound is separate from the configurable retained-record budget.
const maxPackageInputRecords = 250_000

func validPackageJSON(data []byte, format string) bool {
	data = stripBOM(data)
	if !jsontext.ValidUnicode(data) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	values, records := 0, 0
	var read func(int, string) bool
	read = func(depth int, shape string) bool {
		values++
		if values > 2_000_000 {
			return false
		}
		token, err := dec.Token()
		if err != nil {
			return false
		}
		element, array := strings.CutPrefix(shape, "[]")
		if array && token != json.Delim('[') || shape != "" && !array && token != json.Delim('{') {
			return false
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return true
		}
		if depth >= 64 {
			return false
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				key, err := dec.Token()
				name, ok := key.(string)
				if err != nil || !ok || len(seen) >= 100_000 {
					return false
				}
				// encoding/json matches struct fields case-insensitively.
				// Opaque metadata keeps its case-sensitive keys.
				if shape != "" {
					name = strings.ToLower(strings.ToUpper(name))
				}
				if seen[name] {
					return false
				}
				seen[name] = true
				if !read(depth+1, packageFieldShape(shape, name)) {
					return false
				}
			}
		case '[':
			for dec.More() {
				if array {
					records++
					if records > maxPackageInputRecords {
						return false
					}
				}
				if !read(depth+1, element) {
					return false
				}
			}
		default:
			return false
		}
		_, err = dec.Token()
		return err == nil
	}
	if !read(0, format) {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF
}

// Only arrays mapped into inventory structs count as input records.
func packageFieldShape(parent, field string) string {
	switch parent {
	case "syft":
		switch field {
		case "artifacts":
			return "[]artifact"
		case "artifactrelationships":
			return "[]relationship"
		case "descriptor", "source":
			return field
		}
	case "artifact":
		if field == "locations" {
			return "[]location"
		}
	case "cyclonedx", "component":
		if field == "components" {
			return "[]component"
		}
		if parent == "component" && field == "evidence" {
			return "evidence"
		}
	case "evidence":
		if field == "occurrences" {
			return "[]occurrence"
		}
	}
	return ""
}
