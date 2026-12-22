//go:build unix

package forest

import (
	"os"
	"syscall"
)

// Opening nonblocking prevents a regular-file-to-FIFO race from hanging.
func openForestFile(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
}
