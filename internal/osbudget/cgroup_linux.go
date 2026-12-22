//go:build linux

package osbudget

import (
	"fmt"
	"golang.org/x/sys/unix"
)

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
