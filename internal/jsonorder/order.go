// Package jsonorder preserves the canonical wire order of report records.
package jsonorder

import (
	"bytes"
	"encoding/json"
	"sort"
)

// Sort orders JSON records by their encoded bytes, including JSON escaping.
// Only use it for the report's JSON-safe value types.
func Sort[T any](values []T) {
	if len(values) < 2 {
		return
	}
	keys := make([][]byte, len(values))
	for i := range values {
		keys[i], _ = json.Marshal(&values[i])
	}
	sort.Sort(records[T]{values, keys})
}

type records[T any] struct {
	values []T
	keys   [][]byte
}

func (r records[T]) Len() int           { return len(r.values) }
func (r records[T]) Less(i, j int) bool { return bytes.Compare(r.keys[i], r.keys[j]) < 0 }
func (r records[T]) Swap(i, j int) {
	r.values[i], r.values[j] = r.values[j], r.values[i]
	r.keys[i], r.keys[j] = r.keys[j], r.keys[i]
}
