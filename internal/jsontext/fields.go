package jsontext

import (
	"bytes"
	"encoding/json"
	"errors"
	"unicode/utf8"
)

// DecodeRecord reads one map or route descriptor. Go's decoder accepts
// case-folded field names and silently merges duplicates, so check the keys
// in the original bytes before letting callers use the decoded record.
func DecodeRecord(data []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	if len(bytes.Trim(data[d.InputOffset():], " \r\n\t")) != 0 {
		return errors.New("trailing JSON value")
	}
	if !utf8.Valid(data) || (bytes.IndexByte(data, '\\') >= 0 && !validEscapes(data)) {
		return errors.New("invalid Unicode")
	}
	return checkFields(data)
}

// The standard decoder has already checked the syntax and string boundaries.
// A quoted token followed by a colon is a key. Only property bags allow
// user-defined keys. Reuse the sets across sibling objects in long arrays.
func checkFields(data []byte) error {
	var stack [32]struct {
		keys       map[string]bool
		properties bool
	}
	depth := 0
	propertyBagAt := -1
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case '{', '[':
			if depth == len(stack) {
				return errors.New("nesting limit")
			}
			frame := &stack[depth]
			frame.properties = i == propertyBagAt
			if data[i] == '{' {
				if frame.keys == nil {
					frame.keys = make(map[string]bool)
				} else {
					clear(frame.keys)
				}
			}
			depth++
		case '}', ']':
			depth--
		case '"':
			start := i
			i++
			escaped := false
			for data[i] != '"' {
				if data[i] == '\\' {
					escaped = true
					i++
				}
				i++
			}
			end := i
			for i+1 < len(data) && data[i+1] <= ' ' {
				i++
			}
			if i+1 == len(data) || data[i+1] != ':' {
				continue
			}
			var key string
			if escaped {
				if err := json.Unmarshal(data[start:end+1], &key); err != nil {
					return err
				}
			} else {
				key = string(data[start+1 : end])
			}
			frame := &stack[depth-1]
			if frame.keys[key] {
				return errors.New("duplicate field")
			}
			if !frame.properties {
				for j := range len(key) {
					c := key[j]
					if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
						return errors.New("noncanonical field name")
					}
				}
			}
			frame.keys[key] = true
			if key == "properties" {
				propertyBagAt = i + 2 // just after the colon
				for propertyBagAt < len(data) && data[propertyBagAt] <= ' ' {
					propertyBagAt++
				}
			}
		}
	}
	return nil
}
