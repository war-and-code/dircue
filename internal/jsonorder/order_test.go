package jsonorder

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestEncodedOrder(t *testing.T) {
	values := []string{"\n", "a", "a", "<", "\\", "9", "\u2028", "é", "\"", ""}
	encoded := func() []string {
		var result []string
		for _, v := range values {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			result = append(result, string(b))
		}
		return result
	}
	want := encoded()
	slices.Sort(want)
	Sort(values)
	if got := encoded(); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
