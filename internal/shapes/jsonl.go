package shapes

import (
	"bytes"
	"context"
	"encoding/json"
	"io"

	"github.com/war-and-code/dircue/v2/internal/jsontext"
)

func inspectJSONL(ctx context.Context, data []byte, eof bool, a *accumulator) {
	offset := 0
	for offset < len(data) {
		if ctx.Err() != nil {
			a.stop("cancelled")
			return
		}
		end := bytes.IndexByte(data[offset:], '\n')
		terminated := end >= 0
		if terminated {
			end += offset
		} else {
			end = len(data)
			if !eof {
				a.stop("partial_record")
				return
			}
		}
		line := bytes.Trim(data[offset:end], " \t\r")
		next := end
		if terminated {
			next++
		}
		if len(line) == 0 {
			offset = next
			a.o.ConsumedBytes = offset
			continue
		}
		if a.o.Records >= MaxRecords {
			a.stop("record_limit")
			return
		}
		if !jsontext.ValidUnicode(line) {
			a.stop("invalid_syntax")
			return
		}
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.UseNumber()
		m := map[item]int{}
		if !jsonValue(ctx, dec, a, m, "$", 0) {
			return
		}
		if _, err := dec.Token(); err != io.EOF {
			a.stop("invalid_syntax")
			return
		}
		if !a.record(m) {
			return
		}
		offset = next
		a.o.ConsumedBytes = offset
	}
}
func jsonValue(ctx context.Context, d *json.Decoder, a *accumulator, m map[item]int, p string, depth int) bool {
	if ctx.Err() != nil {
		a.stop("cancelled")
		return false
	}
	if depth > MaxDepth {
		a.stop("depth_limit")
		return false
	}
	tok, err := d.Token()
	if err != nil {
		a.stop("invalid_syntax")
		return false
	}
	kind := ""
	switch t := tok.(type) {
	case json.Delim:
		if t == '{' {
			kind = "object"
		} else if t == '[' {
			kind = "array"
		} else {
			a.stop("invalid_syntax")
			return false
		}
	case string:
		kind = "string"
	case json.Number:
		kind = "number"
	case bool:
		kind = "boolean"
	case nil:
		kind = "null"
	default:
		a.stop("invalid_syntax")
		return false
	}
	if !a.add(m, item{p, kind}) {
		return false
	}
	switch kind {
	case "object":
		for d.More() {
			tok, err := d.Token()
			if err != nil {
				a.stop("invalid_syntax")
				return false
			}
			key, ok := tok.(string)
			if !ok {
				a.stop("invalid_syntax")
				return false
			}
			key, ok = a.name(key)
			if !ok {
				return false
			}
			if !jsonValue(ctx, d, a, m, p+"/k:"+key, depth+1) {
				return false
			}
		}
		tok, err := d.Token()
		if err != nil || tok != json.Delim('}') {
			a.stop("invalid_syntax")
			return false
		}
	case "array":
		for d.More() {
			if !jsonValue(ctx, d, a, m, p+"/[]", depth+1) {
				return false
			}
		}
		tok, err := d.Token()
		if err != nil || tok != json.Delim(']') {
			a.stop("invalid_syntax")
			return false
		}
	}
	return true
}
