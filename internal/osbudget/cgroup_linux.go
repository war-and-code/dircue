//go:build linux

package osbudget

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

type nativeOps struct{}

func (nativeOps) Mkdir(p string, m os.FileMode) error               { return os.Mkdir(p, m) }
func (nativeOps) WriteFile(p string, b []byte, m os.FileMode) error { return os.WriteFile(p, b, m) }
func (nativeOps) ReadFile(p string) ([]byte, error)                 { return os.ReadFile(p) }
func (nativeOps) Remove(p string) error                             { return os.Remove(p) }
func (nativeOps) PageSize() int                                     { return os.Getpagesize() }
func (nativeOps) PID() int                                          { return os.Getpid() }

func Setup(l Limits) (Session, error) {
	if l.Parent == "" {
		return nil, fmt.Errorf("%w: no delegated cgroup parent supplied", ErrUnavailable)
	}
	var st unix.Statfs_t
	if err := unix.Statfs(l.Parent, &st); err != nil || uint64(st.Type) != uint64(unix.CGROUP2_SUPER_MAGIC) {
		return nil, fmt.Errorf("%w: parent is not an accessible cgroup v2 filesystem", ErrUnavailable)
	}
	return setup(nativeOps{}, l)
}
