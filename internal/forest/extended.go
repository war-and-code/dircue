package forest

import (
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"strings"
)

// OpaqueBundle is a bounded metadata-only size summary. Its contents are not profiled.
type OpaqueBundle struct {
	Path        string `json:"path"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Bytes       int64  `json:"bytes"`
	Entries     int64  `json:"entries"`
	Status      string `json:"status"`
	Reason      string `json:"reason,omitempty"`
}

var opaqueDescriptions = map[string]string{
	"photos_library": "Photos library", "music_library": "Music library",
	"macos_app": "macOS application", "asset_catalog": "Asset catalog", "framework": "Framework",
	"vm_disk": "Virtual disk filename", "core_data_store": "Core Data store filename", "sqlite": "SQLite database header",
}

// recognizeOpaqueFile checks only filename hints and a fixed SQLite signature.
func recognizeOpaqueFile(root *os.Root, p string) (OpaqueBundle, bool) {
	var kind string
	switch strings.ToLower(path.Ext(p)) {
	case ".vmdk", ".vhd", ".vhdx", ".qcow2":
		kind = "vm_disk"
	case ".storedata":
		kind = "core_data_store"
	case ".sqlite", ".sqlite3", ".db", ".db3":
		kind = "sqlite"
	default:
		return OpaqueBundle{}, false
	}
	info, err := root.Lstat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 0 {
		return OpaqueBundle{}, false
	}
	if kind == "sqlite" {
		f, err := openForestFile(root, p)
		if err != nil {
			return OpaqueBundle{}, false
		}
		defer f.Close()
		actual, err := f.Stat()
		if err != nil || !actual.Mode().IsRegular() || !os.SameFile(info, actual) {
			return OpaqueBundle{}, false
		}
		var header [16]byte
		if _, err := io.ReadFull(f, header[:]); err != nil || string(header[:]) != "SQLite format 3\x00" {
			return OpaqueBundle{}, false
		}
	}
	return OpaqueBundle{Path: p, Kind: kind, Description: opaqueDescriptions[kind], Bytes: info.Size(), Entries: 1, Status: "complete"}, true
}

func opaqueKind(root *os.Root, p string) string {
	lower := strings.ToLower(p)
	switch {
	case strings.HasSuffix(lower, ".photoslibrary"):
		return "photos_library"
	case strings.HasSuffix(lower, ".musiclibrary"):
		return "music_library"
	case strings.HasSuffix(lower, ".app"), strings.HasSuffix(lower, ".framework"), strings.HasSuffix(lower, ".xcassets"):
		for _, marker := range []string{"Info.plist", "Contents/Info.plist", "Resources/Info.plist"} {
			if i, e := root.Lstat(path.Join(p, marker)); e == nil && i.Mode().IsRegular() {
				if strings.HasSuffix(lower, ".app") {
					return "macos_app"
				}
				if strings.HasSuffix(lower, ".framework") {
					return "framework"
				}
				return "asset_catalog"
			}
		}
	}
	return ""
}
func summarizeOpaque(root *os.Root, p, kind string, limit int64) OpaqueBundle {
	o := OpaqueBundle{Path: p, Kind: kind, Description: opaqueDescriptions[kind], Status: "complete"}
	walkBounded(root, p, int(min(limit, math.MaxInt)), func(name string, d fs.DirEntry, err error) error {
		if err == errEntryLimit {
			o.Status = "partial"
			o.Reason = "entry_limit"
			return fs.SkipAll
		}
		if err != nil {
			o.Status = "partial"
			o.Reason = "read_error"
			return nil
		}
		if name == p {
			return nil
		}
		o.Entries++
		if d.Type()&fs.ModeSymlink != 0 || (!d.IsDir() && !d.Type().IsRegular()) {
			o.Status = "partial"
			o.Reason = "nonregular_entries_unaccounted"
			return nil
		}
		if d.Type().IsRegular() {
			i, e := root.Lstat(name)
			if e != nil || !i.Mode().IsRegular() {
				o.Status = "partial"
				o.Reason = "read_error"
			} else {
				if i.Size() < 0 || i.Size() > math.MaxInt64-o.Bytes {
					o.Status = "partial"
					o.Reason = "size_overflow"
					return fs.SkipAll
				}
				o.Bytes += i.Size()
			}
		}
		return nil
	})
	return o
}
func nonGitKind(root *os.Root, p string) RootKind {
	if i, e := root.Lstat(path.Join(p, ".hg")); e == nil && i.IsDir() {
		return RootMercurial
	}
	if i, e := root.Lstat(path.Join(p, ".svn")); e == nil && i.IsDir() {
		for _, name := range []string{"entries", "wc.db"} {
			if i, e := root.Lstat(path.Join(p, ".svn", name)); e == nil && i.Mode().IsRegular() {
				return RootSVN
			}
		}
	}
	return ""
}
