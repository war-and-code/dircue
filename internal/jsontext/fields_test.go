package jsontext

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// Use Decoder.Token as a deliberately independent oracle for the fast key
// scan. Keep escaped keys and punctuation inside strings in the seed corpus.
func FuzzRecordFields(f *testing.F) {
	for _, input := range []string{
		`{"a":"\"name\":{[]}", "b":[{"id":"a"},{"id":"b"}]}`,
		`{"properties":{"A":"one","a":"two","日本":"three"},"a":0}`,
		`{"a":1,"\u0061" : 2}`, `{"a":[{},{"B":null}]}`,
		`{"properties":{"a":1,"a":2}}`, `{"properties":null,"other":{"ID":"1"}}`,
		`[{"properties":null},{"ID":"1"}]`,
		strings.Repeat("[", 33) + strings.Repeat("]", 33),
	} {
		f.Add(input)
	}
	key := regexp.MustCompile(`^[a-z0-9_]*$`)
	f.Fuzz(func(t *testing.T, input string) {
		data := []byte(input)
		if len(data) > 65536 || !json.Valid(data) || !ValidUnicode(data) {
			t.Skip()
		}
		d := json.NewDecoder(bytes.NewReader(data))
		d.UseNumber()
		token := func() json.Token {
			v, err := d.Token()
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		var read func(int, bool) bool
		read = func(depth int, props bool) bool {
			delim, ok := token().(json.Delim)
			if !ok {
				return true
			}
			if depth >= 32 {
				return false
			}
			seen := map[string]bool{}
			for d.More() {
				var name string
				if delim == '{' {
					name = token().(string)
					if seen[name] || (!props && !key.MatchString(name)) {
						return false
					}
					seen[name] = true
				}
				if !read(depth+1, name == "properties") {
					return false
				}
			}
			token()
			return true
		}
		if want, got := read(0, false), checkFields(data) == nil; got != want {
			t.Fatalf("accepted=%v, expected %v for %q", got, want, input)
		}
	})
}
