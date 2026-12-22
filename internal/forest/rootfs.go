package forest

import (
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/go-git/go-billy/v5"
)

// forestReadFS keeps go-git's metadata/object reads inside the already-open
// forest root. It does not expose write operations or reopen host paths.
type forestReadFS struct {
	root *os.Root
	base string
}
type forestReadFile struct{ *os.File }

func (f *forestReadFile) Lock() error          { return fs.ErrPermission }
func (f *forestReadFile) Unlock() error        { return fs.ErrPermission }
func (f *forestReadFile) Truncate(int64) error { return fs.ErrPermission }
func (f *forestReadFS) name(s string) (string, error) {
	s = filepath.ToSlash(s)
	if strings.HasPrefix(s, "/") || strings.Contains(s, "\\") {
		return "", fs.ErrInvalid
	}
	clean := path.Clean(s)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fs.ErrInvalid
	}
	p := path.Clean(path.Join(f.base, clean))
	if p == ".." || strings.HasPrefix(p, "../") {
		return "", fs.ErrInvalid
	}
	return p, nil
}
func (f *forestReadFS) Open(name string) (billy.File, error) {
	p, e := f.name(name)
	if e != nil {
		return nil, e
	}
	before, e := f.root.Lstat(p)
	if e != nil {
		return nil, e
	}
	if !before.Mode().IsRegular() || (strings.HasSuffix(p, ".idx") && before.Size() > 64<<20) {
		return nil, fs.ErrInvalid
	}
	file, e := openForestFile(f.root, p)
	if e != nil {
		return nil, e
	}
	after, e := file.Stat()
	if e != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		file.Close()
		return nil, fs.ErrInvalid
	}
	return &forestReadFile{file}, nil
}
func (f *forestReadFS) OpenFile(name string, flag int, perm os.FileMode) (billy.File, error) {
	if flag != os.O_RDONLY {
		return nil, fs.ErrPermission
	}
	return f.Open(name)
}
func (*forestReadFS) Create(string) (billy.File, error)           { return nil, fs.ErrPermission }
func (*forestReadFS) TempFile(string, string) (billy.File, error) { return nil, fs.ErrPermission }
func (*forestReadFS) Rename(string, string) error                 { return fs.ErrPermission }
func (*forestReadFS) Remove(string) error                         { return fs.ErrPermission }
func (*forestReadFS) MkdirAll(string, os.FileMode) error          { return fs.ErrPermission }
func (*forestReadFS) Symlink(string, string) error                { return fs.ErrPermission }
func (f *forestReadFS) Stat(name string) (os.FileInfo, error) {
	p, e := f.name(name)
	if e != nil {
		return nil, e
	}
	return f.root.Stat(p)
}
func (f *forestReadFS) Lstat(name string) (os.FileInfo, error) {
	p, e := f.name(name)
	if e != nil {
		return nil, e
	}
	return f.root.Lstat(p)
}
func (f *forestReadFS) Readlink(name string) (string, error) {
	p, e := f.name(name)
	if e != nil {
		return "", e
	}
	return f.root.Readlink(p)
}
func (*forestReadFS) Join(v ...string) string { return path.Join(v...) }
func (f *forestReadFS) Root() string          { return filepath.Join(f.root.Name(), filepath.FromSlash(f.base)) }
func (f *forestReadFS) Chroot(name string) (billy.Filesystem, error) {
	p, e := f.name(name)
	if e != nil {
		return nil, e
	}
	info, e := f.root.Stat(p)
	if e != nil {
		return nil, e
	}
	if !info.IsDir() {
		return nil, fs.ErrInvalid
	}
	return &forestReadFS{root: f.root, base: p}, nil
}
func (f *forestReadFS) ReadDir(name string) ([]os.FileInfo, error) {
	p, e := f.name(name)
	if e != nil {
		return nil, e
	}
	d, e := openForestFile(f.root, p)
	if e != nil {
		return nil, e
	}
	defer d.Close()
	entries, e := d.Readdir(10001)
	if e == io.EOF {
		e = nil
	}
	if e != nil {
		return nil, e
	}
	if len(entries) > 10000 {
		return nil, fs.ErrInvalid
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, nil
}
