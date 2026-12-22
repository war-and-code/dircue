// Package shapes reports bounded observations of selected structured text.
package shapes

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
)

const (
	MaxBytes     = 1 << 20
	MaxDepth     = 32
	MaxPaths     = 1024
	MaxGroups    = 128
	MaxRecords   = 4096
	MaxNameBytes = 128
	MaxTextBytes = 128 << 10
)

// Options controls disclosure of element, attribute, and object-key names.
type Options struct{ SuppressNames bool }

// PathCount counts observations within admitted records or XML events.
type PathCount struct {
	Path  string `json:"path"`
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

// Group describes a distinct observed record structure, without values.
type Group struct {
	Paths []PathCount `json:"paths"`
	Count int         `json:"count"`
}

// Observation is a deterministic prefix observation, not an inferred schema.
type Observation struct {
	Path          string      `json:"path"`
	Adapter       string      `json:"adapter"`
	Version       string      `json:"version"`
	Sampling      string      `json:"sampling"`
	Names         string      `json:"names"`
	FileBytes     int64       `json:"file_bytes"`
	AdmittedBytes int         `json:"admitted_bytes"`
	ConsumedBytes int         `json:"consumed_bytes"`
	Status        string      `json:"status"`
	StopReason    string      `json:"stop_reason,omitempty"`
	Records       int         `json:"records"`
	Events        int         `json:"events"`
	Paths         []PathCount `json:"paths"`
	Groups        []Group     `json:"groups"`
}

// Inspect observes a selected prefix. It performs no I/O or resource fetches.
func Inspect(ctx context.Context, path string, size int64, data []byte) Observation {
	return InspectWithOptions(ctx, path, size, data, Options{})
}
func InspectWithOptions(ctx context.Context, path string, size int64, data []byte, opts Options) Observation {
	o := Observation{Path: path, Version: "shape-v1", Sampling: "prefix", Names: "retained", FileBytes: size, Status: "complete", Paths: []PathCount{}, Groups: []Group{}}
	if opts.SuppressNames {
		o.Names = "suppressed"
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jsonl", ".ndjson":
		o.Adapter = "jsonl"
	case ".xml":
		o.Adapter = "xml"
	default:
		o.Adapter = "unsupported"
		o.Status = "unsupported"
		o.StopReason = "unsupported_format"
		return o
	}
	if size < 0 {
		o.Status = "uninspected"
		o.StopReason = "unknown_size"
		return o
	}
	if len(data) > MaxBytes {
		data = data[:MaxBytes]
	}
	if int64(len(data)) > size {
		o.Status = "uninspected"
		o.StopReason = "inconsistent_size"
		return o
	}
	o.AdmittedBytes = len(data)
	if err := ctx.Err(); err != nil {
		o.Status = "partial"
		o.StopReason = "cancelled"
		return o
	}
	a := newAccumulator(&o, opts)
	if o.Adapter == "jsonl" {
		inspectJSONL(ctx, data, int64(len(data)) == size, a)
	} else {
		inspectXML(ctx, data, int64(len(data)) == size, a)
	}
	a.finish()
	if o.Status == "complete" && int64(len(data)) < size {
		o.Status = "partial"
		o.StopReason = "prefix_limit"
	}
	return o
}

type item struct{ path, kind string }
type accumulator struct {
	o       *Observation
	opts    Options
	paths   map[item]int
	groups  map[string]*Group
	text    int
	recText int
}

func newAccumulator(o *Observation, opts Options) *accumulator {
	return &accumulator{o: o, opts: opts, paths: map[item]int{}, groups: map[string]*Group{}}
}
func (a *accumulator) stop(reason string) {
	if a.o.Status == "complete" {
		a.o.Status = "partial"
		a.o.StopReason = reason
	}
}
func (a *accumulator) name(s string) (string, bool) {
	if a.opts.SuppressNames {
		return "*", true
	}
	if len(s) > MaxNameBytes || strings.ContainsAny(s, "\x00\r\n") {
		a.stop("name_limit")
		return "", false
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1"), true
}
func (a *accumulator) add(m map[item]int, k item) bool {
	if _, ok := m[k]; !ok {
		if len(m) >= MaxPaths || a.recText+len(k.path)+len(k.kind) > MaxTextBytes {
			a.stop("path_limit")
			return false
		}
		a.recText += len(k.path) + len(k.kind)
	}
	m[k]++
	return true
}
func sortedPaths(m map[item]int) []PathCount {
	out := make([]PathCount, 0, len(m))
	for k, n := range m {
		out = append(out, PathCount{k.path, k.kind, n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Kind < out[j].Kind
	})
	return out
}
func (a *accumulator) record(m map[item]int) bool {
	p := sortedPaths(m)
	for i := range p {
		p[i].Count = 1
	}
	var b strings.Builder
	for _, v := range p {
		b.WriteString(v.Path)
		b.WriteByte(0)
		b.WriteString(v.Kind)
		b.WriteByte(0)
	}
	key := b.String()
	extra, newPaths := 0, 0
	if a.groups[key] == nil {
		if len(a.groups) >= MaxGroups {
			a.stop("group_limit")
			return false
		}
		extra += len(key)
	}
	for k := range m {
		if _, ok := a.paths[k]; !ok {
			newPaths++
			extra += len(k.path) + len(k.kind)
		}
	}
	if len(a.paths)+newPaths > MaxPaths || a.text+extra > MaxTextBytes {
		a.stop("path_limit")
		return false
	}
	a.text += extra
	if g := a.groups[key]; g != nil {
		g.Count++
	} else {
		a.groups[key] = &Group{Paths: p, Count: 1}
	}
	for k, n := range m {
		a.paths[k] += n
	}
	a.o.Records++
	a.recText = 0
	return true
}
func (a *accumulator) finish() {
	a.o.Paths = sortedPaths(a.paths)
	keys := make([]string, 0, len(a.groups))
	for k := range a.groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		a.o.Groups = append(a.o.Groups, *a.groups[k])
	}
}

// Compatible reports whether two observations share a complete, equal-length
// prefix context. It makes no claim that differing shapes are defects.
func Compatible(a, b Observation) bool {
	return a.Status == "complete" && b.Status == "complete" && a.Adapter != "unsupported" && a.Adapter == b.Adapter && a.Version == b.Version && a.Sampling == b.Sampling && a.Names == b.Names && a.AdmittedBytes == b.AdmittedBytes && a.ConsumedBytes == b.ConsumedBytes
}
