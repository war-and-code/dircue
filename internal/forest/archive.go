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
	"unicode/utf8"
)

const archiveFileBytes = 16 << 20
const archiveTotalBytes = 64 << 20
const archiveExpandedBytes = 16 << 20
const archiveEntries = 4096
const archiveCount = 256

// Archive lists members as a separate population. No member is extracted.
type Archive struct {
	Path    string          `json:"path"`
	Format  string          `json:"format"`
	Bytes   int64           `json:"bytes"`
	Status  string          `json:"status"`
	Reason  string          `json:"reason,omitempty"`
	Members []ArchiveMember `json:"members"`
}
type ArchiveMember struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Language string `json:"language,omitempty"`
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
	case strings.HasSuffix(p, ".jar"):
		return "jar"
	case strings.HasSuffix(p, ".whl"):
		return "wheel"
	case strings.HasSuffix(p, ".nupkg"):
		return "nupkg"
	case strings.HasSuffix(p, ".zip"):
		return "zip"
	case strings.HasSuffix(p, ".tar.xz"), strings.HasSuffix(p, ".tar.zst"), strings.HasSuffix(p, ".7z"):
		return "unsupported"
	}
	return ""
}
func memberPath(p string) bool {
	return p != "" && p != "." && utf8.ValidString(p) && strings.IndexFunc(p, unicode.IsControl) < 0 && len(p) <= 2048 && !(len(p) >= 2 && p[1] == ':') && !strings.ContainsAny(p, "\\\x00") && !strings.HasPrefix(p, "/") && path.Clean(p) == p && p != ".." && !strings.HasPrefix(p, "../")
}
func memberLanguage(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".go":
		return "Go"
	case ".py":
		return "Python"
	case ".java":
		return "Java"
	case ".js":
		return "JavaScript"
	case ".ts":
		return "TypeScript"
	case ".rs":
		return "Rust"
	case ".c":
		return "C"
	case ".cpp", ".cc":
		return "C++"
	case ".cs":
		return "C#"
	}
	return ""
}

// CollectArchives is deterministic and bounded by file, input and output limits.
func CollectArchives(ctx context.Context, root *os.Root, excluded map[string]bool) ([]Archive, bool) {
	var names []string
	partial := false
	visited := 0
	_ = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			partial = true
			return fs.SkipAll
		}
		visited++
		if visited > 100000 {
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
	for _, p := range names {
		a := Archive{Path: p, Format: archiveFormat(p), Status: "partial", Members: []ArchiveMember{}}
		info, err := root.Lstat(p)
		if err != nil || !info.Mode().IsRegular() {
			a.Reason = "unreadable"
			out = append(out, a)
			partial = true
			continue
		}
		a.Bytes = info.Size()
		if a.Bytes > archiveFileBytes || total+a.Bytes > archiveTotalBytes {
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
		data, err := io.ReadAll(io.LimitReader(f, archiveFileBytes+1))
		f.Close()
		if err != nil || int64(len(data)) != a.Bytes {
			a.Reason = "source_changed_or_unreadable"
			out = append(out, a)
			partial = true
			continue
		}
		inspectArchive(data, &a)
		if a.Status != "complete" {
			partial = true
		}
		out = append(out, a)
	}
	return out, partial
}
func inspectArchive(data []byte, a *Archive) {
	if a.Format == "unsupported" {
		a.Reason = "unsupported_format"
		return
	}
	if a.Format == "zip" || a.Format == "jar" || a.Format == "wheel" || a.Format == "nupkg" {
		n, ok := safeZipIndex(data)
		if !ok {
			a.Reason = "unsupported_or_invalid_index"
			return
		}
		z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil || len(z.File) != n {
			a.Reason = "invalid_archive"
			return
		}
		sum := uint64(0)
		for _, f := range z.File {
			name := strings.TrimSuffix(f.Name, "/")
			if !memberPath(name) {
				a.Reason = "unsafe_member_path"
				return
			}
			if f.FileInfo().IsDir() {
				continue
			}
			if f.UncompressedSize64 > archiveExpandedBytes {
				a.Reason = "bomb_limit"
				return
			}
			sum += f.UncompressedSize64
			if sum > archiveExpandedBytes || f.CompressedSize64 == 0 && f.UncompressedSize64 > 0 || f.CompressedSize64 > 0 && f.UncompressedSize64 > f.CompressedSize64*100 {
				a.Reason = "bomb_limit"
				return
			}
			a.Members = append(a.Members, ArchiveMember{f.Name, int64(f.UncompressedSize64), memberLanguage(f.Name)})
		}
		a.Status = "complete"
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
	limit := archiveExpandedBytes
	if len(data) > 0 {
		limit = min(limit, len(data)*100)
	}
	limited := &io.LimitedReader{R: reader, N: int64(limit) + 1}
	tr := tar.NewReader(limited)
	entryCount := 0
	for {
		h, e := tr.Next()
		if e == io.EOF {
			if limited.N <= 0 {
				a.Reason = "bomb_limit"
				return
			}
			a.Status = "complete"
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
		if entryCount > archiveEntries || h.Size < 0 || h.Size > archiveExpandedBytes {
			a.Reason = "bomb_limit"
			return
		}
		name := strings.TrimSuffix(h.Name, "/")
		if !memberPath(name) {
			a.Reason = "unsafe_member_path"
			return
		}
		if h.Typeflag == tar.TypeReg || h.Typeflag == 0 {
			a.Members = append(a.Members, ArchiveMember{name, h.Size, memberLanguage(name)})
		}
	}
}
func safeZipIndex(b []byte) (int, bool) {
	if len(b) < 22 {
		return 0, false
	}
	end := -1
	for i := len(b) - 22; i >= max(0, len(b)-22-65535); i-- {
		if bytes.Equal(b[i:i+4], []byte{'P', 'K', 5, 6}) && i+22+int(binary.LittleEndian.Uint16(b[i+20:i+22])) == len(b) {
			end = i
			break
		}
	}
	if end < 0 {
		return 0, false
	}
	h := b[end:]
	if binary.LittleEndian.Uint16(h[4:6]) != 0 || binary.LittleEndian.Uint16(h[6:8]) != 0 {
		return 0, false
	}
	count := int(binary.LittleEndian.Uint16(h[10:12]))
	if count > archiveEntries || count != int(binary.LittleEndian.Uint16(h[8:10])) {
		return 0, false
	}
	size := uint64(binary.LittleEndian.Uint32(h[12:16]))
	off := uint64(binary.LittleEndian.Uint32(h[16:20]))
	if size > 2<<20 || off+size != uint64(end) {
		return 0, false
	}
	p := int(off)
	for i := 0; i < count; i++ {
		if p < 0 || p+46 > end || !bytes.Equal(b[p:p+4], []byte{'P', 'K', 1, 2}) {
			return 0, false
		}
		if binary.LittleEndian.Uint16(b[p+34:p+36]) != 0 || binary.LittleEndian.Uint32(b[p+20:p+24]) == 0xffffffff || binary.LittleEndian.Uint32(b[p+24:p+28]) == 0xffffffff || binary.LittleEndian.Uint32(b[p+42:p+46]) == 0xffffffff {
			return 0, false
		}
		p += 46 + int(binary.LittleEndian.Uint16(b[p+28:p+30])) + int(binary.LittleEndian.Uint16(b[p+30:p+32])) + int(binary.LittleEndian.Uint16(b[p+32:p+34]))
		if p > end {
			return 0, false
		}
	}
	return count, p == end
}
