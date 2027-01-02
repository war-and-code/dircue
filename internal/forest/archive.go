package forest

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"encoding/binary"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"unicode"

	enry "github.com/war-and-code/dircue/v2/internal/third_party/go-enry"
)

const archiveFileBytes = 16 << 20
const archiveTotalBytes = 64 << 20
const archiveExpandedBytes = 16 << 20
const zipRatioFloor = 64 << 10
const archiveEntries = 4096
const archiveCount = 256

// Bound output and expanded work across archives as well as per archive.
type archiveBudget struct {
	expanded  int64
	members   int
	nameBytes int
}

func newArchiveBudget() archiveBudget {
	return archiveBudget{expanded: 64 << 20, members: 16384, nameBytes: 4 << 20}
}

func (b *archiveBudget) add(a *Archive, name string, size int64) bool {
	if b.members == 0 || len(name) > b.nameBytes {
		a.Reason = "bomb_limit"
		return false
	}
	b.members--
	b.nameBytes -= len(name)
	member := ArchiveMember{Path: name, Size: size, Language: memberLanguage(name)}
	switch enry.GetLanguageType(member.Language) {
	case enry.Programming:
		member.Role = "programming"
	case enry.Markup:
		member.Role = "markup"
	case enry.Data:
		member.Role = "data"
	case enry.Prose:
		member.Role = "prose"
	default:
		if archiveFormat(name) != "" {
			member.Role = "archive"
		}
	}
	a.Members = append(a.Members, member)
	return true
}

// Archive lists members as a separate population. No member is extracted.
type Archive struct {
	Path       string          `json:"path"`
	Format     string          `json:"format"`
	LayoutHint string          `json:"layout_hint,omitempty"`
	Bytes      int64           `json:"bytes"`
	Status     string          `json:"status"`
	Reason     string          `json:"reason,omitempty"`
	Members    []ArchiveMember `json:"members"`
}
type ArchiveMember struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Language string `json:"language,omitempty"`
	Role     string `json:"role,omitempty"`
}

func archiveFormat(p string) string {
	p = strings.ToLower(p)
	switch {
	case strings.HasSuffix(p, ".tar.gz"), strings.HasSuffix(p, ".tgz"):
		return "tar_gzip"
	case strings.HasSuffix(p, ".tar.bz2"), strings.HasSuffix(p, ".tbz2"):
		return "tar_bzip2"
	case strings.HasSuffix(p, ".tar"):
		return "tar"
	case strings.HasSuffix(p, ".jar"), strings.HasSuffix(p, ".war"), strings.HasSuffix(p, ".ear"), strings.HasSuffix(p, ".aar"), strings.HasSuffix(p, ".apk"):
		return path.Ext(p)[1:]
	case strings.HasSuffix(p, ".whl"):
		return "wheel"
	case strings.HasSuffix(p, ".nupkg"):
		return "nupkg"
	case strings.HasSuffix(p, ".zip"):
		return "zip"
	case strings.HasSuffix(p, ".tar.xz"), strings.HasSuffix(p, ".tar.zst"), strings.HasSuffix(p, ".txz"), strings.HasSuffix(p, ".tzst"), strings.HasSuffix(p, ".tar.zstd"), strings.HasSuffix(p, ".7z"):
		return "unsupported"
	}
	return ""
}

// Strip one conventional prefix without cleaning away traversal or interior dots.
func archiveMemberName(name string) string {
	return strings.TrimPrefix(strings.TrimSuffix(name, "/"), "./")
}

func memberPath(p string) bool {
	return p != "." && len(p) <= 2048 && fs.ValidPath(p) && !(len(p) >= 2 && p[1] == ':') &&
		!strings.Contains(p, "\\") && strings.IndexFunc(p, unicode.IsControl) < 0
}

func memberLanguage(p string) string {
	name := path.Base(p)
	if lang, unique := enry.GetLanguageByFilename(name); unique {
		return lang
	}
	if lang, unique := enry.GetLanguageByExtension(name); unique {
		return lang
	}
	return ""
}

// Detect archive layout hints from the complete listing only. This is not
// verification of an image's contents or descriptor graph.
func archiveLayout(members []ArchiveMember) string {
	var ociLayout, index, manifest, layer, blobs bool
	for _, m := range members {
		switch m.Path {
		case "oci-layout":
			ociLayout = true
		case "index.json":
			index = true
		case "manifest.json":
			manifest = true
		default:
			if strings.HasPrefix(m.Path, "blobs/sha256/") {
				blobs = true
			}
			if strings.HasSuffix(m.Path, "/layer.tar") {
				layer = true
			}
		}
	}
	switch {
	case ociLayout && index:
		return "oci"
	case manifest && (layer || blobs):
		return "docker"
	default:
		return ""
	}
}

// CollectArchives is deterministic and bounded by file, input and output limits.
func CollectArchives(ctx context.Context, root *os.Root, excluded map[string]bool) ([]Archive, bool) {
	var names []string
	partial := false
	walkBounded(root, ".", 100000, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			partial = true
			return fs.SkipAll
		}
		if err != nil {
			partial = true
			return nil
		}
		if p != "." && d.IsDir() && (excluded[p] || d.Name() == ".git" || d.Name() == ".hg" || d.Name() == ".svn") {
			return fs.SkipDir
		}
		if !d.IsDir() && d.Type().IsRegular() && archiveFormat(p) != "" {
			names = append(names, p)
			if len(names) > archiveCount {
				partial = true
				return fs.SkipAll
			}
		}
		return nil
	})
	sort.Strings(names)
	if len(names) > archiveCount {
		names = names[:archiveCount]
	}
	out := make([]Archive, 0, len(names))
	total := int64(0)
	budget := newArchiveBudget()
	for _, p := range names {
		if ctx.Err() != nil {
			return out, true
		}
		a := Archive{Path: p, Format: archiveFormat(p), Status: "partial", Members: []ArchiveMember{}}
		info, err := root.Lstat(p)
		if err != nil || !info.Mode().IsRegular() {
			a.Reason = "unreadable"
			out = append(out, a)
			partial = true
			continue
		}
		a.Bytes = info.Size()
		if a.Format == "unsupported" {
			a.Reason = "unsupported_format"
			out = append(out, a)
			partial = true
			continue
		}
		if a.Bytes < 0 || a.Bytes > archiveFileBytes || total+a.Bytes > archiveTotalBytes {
			a.Reason = "bomb_limit"
			out = append(out, a)
			partial = true
			continue
		}
		total += a.Bytes
		f, err := openForestFile(root, p)
		if err != nil {
			a.Reason = "unreadable"
			out = append(out, a)
			partial = true
			continue
		}
		opened, statErr := f.Stat()
		if statErr != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
			f.Close()
			a.Reason = "source_changed_or_unreadable"
			out = append(out, a)
			partial = true
			continue
		}
		data := make([]byte, a.Bytes+1)
		n, err := io.ReadFull(f, data)
		f.Close()
		if (err != io.ErrUnexpectedEOF && err != io.EOF) || int64(n) != a.Bytes {
			a.Reason = "source_changed_or_unreadable"
			out = append(out, a)
			partial = true
			continue
		}
		budget.inspect(data[:n], &a)
		if a.Status != "complete" {
			partial = true
		}
		out = append(out, a)
	}
	return out, partial
}

func (b *archiveBudget) inspect(data []byte, a *Archive) {
	a.Status = "partial"
	limit := min(int64(archiveExpandedBytes), b.expanded)
	ratioLimit := int64(len(data)) * 100
	if !strings.HasPrefix(a.Format, "tar") {
		z, directoryOffset, reason := safeZipIndex(data)
		if reason != "" {
			a.Reason = reason
			return
		}
		// ZIP listing never inflates payloads. Allow small, highly compressible
		// archives while charging every declared size to both byte budgets.
		limit = min(limit, max(zipRatioFloor, ratioLimit))
		for _, f := range z.File {
			if (f.Name == "." || f.Name == "./") && f.Mode().IsDir() {
				continue
			}
			name := archiveMemberName(f.Name)
			if !memberPath(name) {
				a.Reason = "unsafe_member_path"
				return
			}
			if !f.Mode().IsRegular() {
				continue
			}
			offset, err := f.DataOffset()
			if err != nil || offset < 0 || offset > directoryOffset ||
				f.CompressedSize64 > uint64(directoryOffset-offset) ||
				(f.CompressedSize64 == 0 && f.UncompressedSize64 != 0) {
				a.Reason = "invalid_archive"
				return
			}
			if f.UncompressedSize64 > uint64(limit) {
				a.Reason = "bomb_limit"
				return
			}
			size := int64(f.UncompressedSize64)
			limit -= size
			b.expanded -= size
			if !b.add(a, name, size) {
				return
			}
		}
		a.Status = "complete"
		a.LayoutHint = archiveLayout(a.Members)
		return
	}
	var reader io.Reader = bytes.NewReader(data)
	if a.Format == "tar_gzip" {
		z, e := gzip.NewReader(reader)
		if e != nil {
			a.Reason = "invalid_archive"
			return
		}
		defer z.Close()
		reader = z
	} else if a.Format == "tar_bzip2" {
		reader = bzip2.NewReader(reader)
	}
	limit = min(limit, ratioLimit)
	limited := &io.LimitedReader{R: reader, N: limit + 1}
	defer func() { b.expanded -= min(limit, limit+1-limited.N) }()
	tr := tar.NewReader(limited)
	entryCount := 0
	var logicalBytes int64
	for {
		h, e := tr.Next()
		if e == tar.ErrInsecurePath {
			a.Reason = "unsafe_member_path"
			return
		}
		if e == io.EOF {
			if limited.N <= 0 {
				a.Reason = "bomb_limit"
				return
			}
			if entryCount == 0 && limit+1-limited.N < 1024 {
				a.Reason = "invalid_archive"
				return
			}
			a.Status = "complete"
			a.LayoutHint = archiveLayout(a.Members)
			return
		}
		if e != nil {
			if limited.N <= 0 {
				a.Reason = "bomb_limit"
			} else {
				a.Reason = "invalid_archive"
			}
			return
		}
		entryCount++
		if entryCount > archiveEntries || h.Size < 0 || h.Size > limit-logicalBytes {
			a.Reason = "bomb_limit"
			return
		}
		logicalBytes += h.Size
		if h.Typeflag == tar.TypeDir && (h.Name == "." || h.Name == "./") {
			continue
		}
		name := archiveMemberName(h.Name)
		if !memberPath(name) {
			a.Reason = "unsafe_member_path"
			return
		}
		if h.Typeflag == tar.TypeReg {
			if !b.add(a, name, h.Size) {
				return
			}
		}
	}
}

const zipEndSize = 22
const zipEndSignature = "PK\x05\x06"

// Search only the maximum comment window. A marker inside a comment can even
// have the right comment length, so require a contiguous directory as well.
func zipDirectoryEnd(b []byte) int {
	for i := len(b) - zipEndSize; i >= max(0, len(b)-zipEndSize-65535); i-- {
		h := b[i:]
		if string(h[:4]) != zipEndSignature || zipEndSize+int(binary.LittleEndian.Uint16(h[20:])) != len(h) {
			continue
		}
		size := uint64(binary.LittleEndian.Uint32(h[12:]))
		off := uint64(binary.LittleEndian.Uint32(h[16:]))
		if off+size == uint64(i) && (size != 0 || i == 0) {
			return i
		}
	}
	return -1
}

// Check the index before archive/zip allocates entries. Return the start
// of the directory as an exclusive upper bound on member data.
func safeZipIndex(b []byte) (*zip.Reader, int64, string) {
	const invalid = "unsupported_or_invalid_index"
	end := zipDirectoryEnd(b)
	if end < 0 {
		return nil, 0, invalid
	}
	h := b[end:]
	if binary.LittleEndian.Uint16(h[4:6]) != 0 || binary.LittleEndian.Uint16(h[6:8]) != 0 {
		return nil, 0, invalid
	}
	count := int(binary.LittleEndian.Uint16(h[10:12]))
	if count > archiveEntries || binary.LittleEndian.Uint32(h[12:16]) > 2<<20 {
		return nil, 0, "bomb_limit"
	}
	if count != int(binary.LittleEndian.Uint16(h[8:10])) {
		return nil, 0, invalid
	}
	off := int64(binary.LittleEndian.Uint32(h[16:20]))
	p := int(off)
	for range count {
		if p+46 > end || string(b[p:p+4]) != "PK\x01\x02" {
			return nil, 0, invalid
		}
		entry := b[p : p+46]
		// Reject spanning and ZIP64 sentinels before any size conversions.
		if binary.LittleEndian.Uint16(entry[34:]) != 0 ||
			binary.LittleEndian.Uint32(entry[20:]) == 0xffffffff ||
			binary.LittleEndian.Uint32(entry[24:]) == 0xffffffff ||
			binary.LittleEndian.Uint32(entry[42:]) == 0xffffffff {
			return nil, 0, invalid
		}
		name := int(binary.LittleEndian.Uint16(entry[28:]))
		extra := int(binary.LittleEndian.Uint16(entry[30:]))
		comment := int(binary.LittleEndian.Uint16(entry[32:]))
		p += len(entry) + name + extra + comment
		if p > end {
			return nil, 0, invalid
		}
	}
	if p != end {
		return nil, 0, invalid
	}
	// archive/zip does its own signature search. Hide ambiguous comments so
	// it reads exactly the index validated above, without changing the input.
	if bytes.Contains(h[zipEndSize:], []byte(zipEndSignature)) {
		b = bytes.Clone(b[:end+zipEndSize])
		clear(b[end+20:])
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil && err != zip.ErrInsecurePath || z == nil || len(z.File) != count {
		return nil, 0, "invalid_archive"
	}
	return z, off, ""
}
