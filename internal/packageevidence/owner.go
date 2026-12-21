package packageevidence

import "path"

// OwnerIndex maps paths to their owners. An empty owner marks a collision.
type OwnerIndex map[string]string

// Add records an owner, retaining ambiguity once distinct owners share a path.
func (idx OwnerIndex) Add(p, id string) {
	if previous, ok := idx[p]; !ok {
		idx[p] = id
	} else if previous != id {
		idx[p] = ""
	}
}

// Lookup finds the nearest indexed ancestor, including an ambiguous one.
func (idx OwnerIndex) Lookup(p string) (string, bool) {
	for {
		if id, ok := idx[p]; ok {
			return id, true
		}
		if p == "." || p == "/" {
			return "", false
		}
		next := path.Dir(p)
		if next == p {
			return "", false
		}
		p = next
	}
}
