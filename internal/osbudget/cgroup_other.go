//go:build !linux

package osbudget

import "fmt"

func Setup(Limits) (Session, error) {
	return nil, fmt.Errorf("%w: cgroup v2 requires Linux", ErrUnavailable)
}
