//go:build !unix

package forest

import "os"

func openForestFile(root *os.Root, name string) (*os.File, error) { return root.Open(name) }
