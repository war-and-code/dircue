package shapes

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"strconv"
	"strings"
)

func inspectXML(ctx context.Context, data []byte, eof bool, a *accumulator) {
	body := bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	bom := len(data) - len(body)
	d := xml.NewDecoder(bytes.NewReader(body))
	d.Strict = true
	stack := []string{}
	var record map[item]int
	rootSeen, rootDone := false, false
	for {
		if ctx.Err() != nil {
			a.stop("cancelled")
			return
		}
		tok, err := d.Token()
		if err == io.EOF {
			if !eof {
				a.stop("prefix_limit")
			} else if !rootSeen || !rootDone {
				a.stop("invalid_syntax")
			}
			return
		}
		if err != nil {
			if !eof && (err == io.ErrUnexpectedEOF || strings.Contains(err.Error(), "unexpected EOF")) {
				a.stop("partial_subtree")
			} else {
				a.stop("invalid_syntax")
			}
			return
		}
		switch t := tok.(type) {
		case xml.Directive:
			a.stop("unsupported_syntax")
			return
		case xml.StartElement:
			if rootDone {
				a.stop("invalid_syntax")
				return
			}
			if len(stack) >= MaxDepth {
				a.stop("depth_limit")
				return
			}
			if len(t.Attr) > 64 {
				a.stop("attribute_limit")
				return
			}
			seen := make(map[xml.Name]bool, len(t.Attr))
			for _, attr := range t.Attr {
				if seen[attr.Name] {
					a.stop("invalid_syntax")
					return
				}
				seen[attr.Name] = true
			}
			if len(stack) == 0 {
				rootSeen = true
			} else if len(stack) == 1 {
				if a.o.Records >= MaxRecords {
					a.stop("record_limit")
					return
				}
				record = map[item]int{}
			}
			name, ok := xmlName(a, t.Name)
			if !ok {
				return
			}
			parent := "$"
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			p := parent + "/e:" + name
			stack = append(stack, p)
			if record != nil {
				if !a.add(record, item{p, "element"}) {
					return
				}
				for _, at := range t.Attr {
					if at.Name.Space == "xmlns" || at.Name.Space == "" && at.Name.Local == "xmlns" {
						continue
					}
					name, ok := xmlName(a, at.Name)
					if !ok {
						return
					}
					if !a.add(record, item{p + "/a:" + name, "attribute"}) {
						return
					}
				}
			}
			a.o.Events++
		case xml.EndElement:
			if len(stack) == 0 {
				a.stop("invalid_syntax")
				return
			}
			if len(stack) == 2 && record != nil {
				if !a.record(record) {
					return
				}
				record = nil
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				rootDone = true
			}
			a.o.Events++
		case xml.CharData:
			if len(stack) == 0 && len(bytes.TrimSpace(t)) != 0 {
				a.stop("invalid_syntax")
				return
			}
			if record != nil && len(bytes.TrimSpace(t)) != 0 {
				if !a.add(record, item{stack[len(stack)-1], "text"}) {
					return
				}
			}
			a.o.Events++
		case xml.ProcInst, xml.Comment:
			a.o.Events++
		}
		a.o.ConsumedBytes = bom + int(d.InputOffset())
	}
}
func xmlName(a *accumulator, n xml.Name) (string, bool) {
	if a.opts.SuppressNames {
		return "*", true
	}
	space, ok := a.name(n.Space)
	if !ok {
		return "", false
	}
	local, ok := a.name(n.Local)
	if !ok {
		return "", false
	}
	return strconv.Itoa(len(space)) + ":" + space + local, true
}
