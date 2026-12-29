package artifacts

import (
	"archive/zip"
	"bytes"
	"slices"
	"strings"
)

// ArchiveMember is a central-directory observation, never an extracted payload.
type ArchiveMember struct {
	Path string
	Size uint64
}

// ArchiveMembers reuses the bounded ZIP index validation used by metadata
// inspection. A false result means membership remains unknown.
func ArchiveMembers(data []byte) ([]ArchiveMember, bool) {
	count, ok := zipIndexBounds(data)
	if !ok {
		return nil, false
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) != count {
		return nil, false
	}
	out := make([]ArchiveMember, 0, count)
	for _, f := range z.File {
		if !strings.HasSuffix(f.Name, "/") {
			out = append(out, ArchiveMember{Path: f.Name, Size: f.UncompressedSize64})
		}
	}
	slices.SortFunc(out, func(a, b ArchiveMember) int { return strings.Compare(a.Path, b.Path) })
	return out, true
}
