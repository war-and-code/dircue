package jsontext

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

var errInvalidObject = errors.New("invalid or oversized JSON object")

// DecodeObject reads a single duplicate-free object. Keys are limited to
// 8 KiB and nesting to 64 levels. Values retain their JSON number spelling.
func DecodeObject(content []byte, maxBytes int64, remaining, maxStringBytes int) (map[string]any, error) {
	if int64(len(content)) > maxBytes || !ValidUnicode(content) {
		return nil, errInvalidObject
	}
	d := json.NewDecoder(bytes.NewReader(content))
	d.UseNumber()
	value, err := readJSONValue(d, 0, &remaining, maxStringBytes)
	if err != nil {
		return nil, errInvalidObject
	}
	if _, err = d.Token(); err != io.EOF {
		return nil, errInvalidObject
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errInvalidObject
	}
	return object, nil
}

func readJSONValue(d *json.Decoder, depth int, remaining *int, maxStringBytes int) (any, error) {
	*remaining--
	if depth > 64 || *remaining < 0 {
		return nil, errInvalidObject
	}
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	if s, ok := t.(string); ok && len(s) > maxStringBytes {
		return nil, errInvalidObject
	}
	delim, ok := t.(json.Delim)
	if !ok {
		return t, nil
	}
	switch delim {
	case '{':
		m := map[string]any{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return nil, err
			}
			k, ok := key.(string)
			if !ok || len(k) > 8192 {
				return nil, errInvalidObject
			}
			if _, exists := m[k]; exists {
				return nil, errInvalidObject
			}
			v, err := readJSONValue(d, depth+1, remaining, maxStringBytes)
			if err != nil {
				return nil, err
			}
			m[k] = v
		}
		if t, err := d.Token(); err != nil || t != json.Delim('}') {
			return nil, errInvalidObject
		}
		return m, nil
	case '[':
		a := []any{}
		for d.More() {
			v, err := readJSONValue(d, depth+1, remaining, maxStringBytes)
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		if t, err := d.Token(); err != nil || t != json.Delim(']') {
			return nil, errInvalidObject
		}
		return a, nil
	}
	return nil, errInvalidObject
}
