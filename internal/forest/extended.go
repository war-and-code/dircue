package forest

import (
	"io/fs"
	"os"
	"path"
	"strings"
)

// OpaqueBundle is a bounded metadata-only size summary. Its contents are not profiled.
type OpaqueBundle struct {
	Path    string `json:"path"`
	Kind    string `json:"kind"`
	Bytes   int64  `json:"bytes"`
	Entries int64  `json:"entries"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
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
	o := OpaqueBundle{Path: p, Kind: kind, Status: "complete"}
	_ = fs.WalkDir(root.FS(), p, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			o.Status = "partial"
			o.Reason = "read_error"
			return nil
		}
		if name == p {
			return nil
		}
		o.Entries++
		if o.Entries > limit {
			o.Entries--
			o.Status = "partial"
			o.Reason = "entry_limit"
			return fs.SkipAll
		}
		if d.Type()&fs.ModeSymlink != 0 || (!d.IsDir() && !d.Type().IsRegular()) {
			o.Status = "partial"
			o.Reason = "nonregular_entries_unaccounted"
			return nil
		}
		if d.Type().IsRegular() {
			i, e := d.Info()
			if e != nil {
				o.Status = "partial"
				o.Reason = "read_error"
			} else {
				if i.Size() < 0 || i.Size() > int64(^uint64(0)>>1)-o.Bytes {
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
