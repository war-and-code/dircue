// Package mainframe collects bounded static COBOL and JCL declarations.
package mainframe

import (
	"context"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

const maxFiles = 4096
const maxBytes = 16 << 20
const maxFileBytes = 1 << 20
const maxFacts = 65536

type file struct {
	name string
	data []byte
}
type Collector struct {
	mu      sync.Mutex
	files   []file
	bytes   int
	partial bool
	seen    bool
	cutoff  string
}

func New() *Collector           { return &Collector{} }
func (*Collector) Name() string { return "mainframe-static" }
func candidate(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".cbl", ".cob", ".cobol", ".cpy", ".copy", ".jcl":
		return true
	}
	return false
}
func (c *Collector) Detect(ctx context.Context, f profile.File) ([]profile.Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !candidate(f.Path) {
		return nil, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seen = true
	if f.Size < 0 || f.Size > maxFileBytes || int64(len(f.Content)) != f.Size {
		c.partial = true
		return nil, nil
	}
	if c.cutoff != "" && f.Path >= c.cutoff {
		c.partial = true
		return nil, nil
	}
	i, _ := slices.BinarySearchFunc(c.files, f.Path, func(a file, b string) int { return strings.Compare(a.name, b) })
	if i < len(c.files) && c.files[i].name == f.Path {
		c.partial = true
		return nil, nil
	}
	if i == len(c.files) && (len(c.files) >= maxFiles || c.bytes+len(f.Content) > maxBytes) {
		c.partial = true
		c.cutoff = f.Path
		return nil, nil
	}
	item := file{f.Path, append([]byte(nil), f.Content...)}
	c.files = slices.Insert(c.files, i, item)
	c.bytes += len(item.data)
	for len(c.files) > maxFiles || c.bytes > maxBytes {
		last := len(c.files) - 1
		c.bytes -= len(c.files[last].data)
		if c.cutoff == "" || c.files[last].name < c.cutoff {
			c.cutoff = c.files[last].name
		}
		c.files[last] = file{}
		c.files = c.files[:last]
		c.partial = true
	}
	return nil, nil
}

type declaration struct {
	path, kind, name string
	line             int
	refs             []reference
}
type reference struct {
	kind, name string
	line       int
	endLine    int
	dynamic    bool
}

// Finish returns selected graph evidence and whether inventory gaps prevented linking.
func (c *Collector) Finish(sourceIncomplete bool) ([]mapdoc.Node, []mapdoc.Edge, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var all []declaration
	count := 0
	for _, f := range c.files {
		parsed := parse(f.name, f.data)
		count += len(parsed)
		for _, d := range parsed {
			if d.kind == "limit" {
				c.partial = true
			}
			count += len(d.refs)
			for _, r := range d.refs {
				if r.kind == "parse_limit" {
					c.partial = true
				}
			}
		}
		if count > maxFacts {
			c.partial = true
			break
		}
		all = append(all, parsed...)
	}
	incomplete := c.partial || sourceIncomplete && c.seen
	nodes, edges := graph(all, incomplete)
	return nodes, edges, incomplete
}
