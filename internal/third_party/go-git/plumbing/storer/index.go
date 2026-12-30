package storer

import "github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/format/index"

// IndexStorer generic storage of index.Index
type IndexStorer interface {
	SetIndex(*index.Index) error
	Index() (*index.Index, error)
}
