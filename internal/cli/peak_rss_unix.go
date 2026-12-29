//go:build darwin || linux

package cli

import (
	"runtime"
	"syscall"
)

func peakRSSBytes() int64 {
	var r syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &r) != nil {
		return 0
	}
	v := int64(r.Maxrss)
	if runtime.GOOS == "linux" {
		v *= 1024
	}
	return v
}
