package scanner

import (
	"context"
	"os"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/manifestfacts"
)

func declarationCandidate(root *os.Root, item job) *declarations.Candidate {
	if !declarations.IsManifest(item.path) {
		return nil
	}
	originalRead, filename := item.read, item.path
	return &declarations.Candidate{Path: filename, Size: item.size, Read: func(ctx context.Context, maximum int64) ([]byte, int64, error) {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if originalRead != nil {
			return originalRead(maximum)
		}
		content, _, size, err := readBoundedSize(root, filename, maximum-1)
		return content, size, err
	}}
}

// captureManifestCandidate observes exactly the bytes the declaration reader
// selected; it does not open or select additional source files.
func captureManifestCandidate(c *declarations.Candidate, facts *manifestfacts.Collector) *declarations.Candidate {
	if c == nil || facts == nil {
		return c
	}
	copy := *c
	read := c.Read
	copy.Read = func(ctx context.Context, maximum int64) ([]byte, int64, error) {
		data, size, err := read(ctx, maximum)
		status := "complete"
		if err != nil {
			status = "unreadable"
		} else if size != c.Size || size != int64(len(data)) {
			status = "changed"
		} else if size >= maximum {
			status = "oversize"
		}
		facts.Observe(c.Path, status, data)
		return data, size, err
	}
	return &copy
}
