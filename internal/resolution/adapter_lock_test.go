package resolution

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

func TestLargeLockSyntaxAndIdentity(t *testing.T) {
	padding := bytes.Repeat([]byte(" "), (1<<20)+1)
	for _, tc := range []struct{ name, valid, invalid string }{
		{"package-lock.json", `{"lockfileVersion":3,"packages":{"":{}}}`, `{"lockfileVersion":3,"packages":{"":{},"":{}}}`},
		{"packages.lock.json", `{"version":2,"dependencies":{"net9.0":{}}}`, `{"version":2,"dependencies":{"net9.0":{"X":{"type":"Unknown"}}}}`},
		{"yarn.lock", "# yarn lockfile v1\n", "no header\n"},
		{"pnpm-lock.yaml", "lockfileVersion: '9.0'\n", "lockfileVersion: 9\nlockfileVersion: 8\n"},
		{"uv.lock", "version = 1\n", "version = [\n"},
		{"poetry.lock", "[[package]]\nname='test'\n", "[[package\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, valid := range []bool{true, false} {
				text := tc.valid
				if !valid {
					text = tc.invalid
				}
				data := append([]byte(text), padding...)
				f := ObserveLock(tc.name, data)
				stream, err := ReadLock(tc.name, bytes.NewReader(data), int64(len(data)))
				if err != nil || stream.Status != f.Status || stream.SHA256 != f.SHA256 || stream.lockReason != f.lockReason || stream.Data != nil {
					t.Fatalf("streamed lock differs from selected blob: %+v %v", stream, err)
				}
				if f.Status != "complete" || f.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) || f.Data != nil || (f.lockReason == "") != valid {
					t.Fatalf("valid=%v status=%s reason=%s", valid, f.Status, f.lockReason)
				}
			}
		})
	}
}

func TestLockStreamSizeChanges(t *testing.T) {
	for _, size := range []int64{2, 3, 4} {
		f, err := ReadLock("go.sum", bytes.NewBufferString("abc"), size)
		if err != nil {
			t.Fatal(err)
		}
		if size == 3 {
			if f.Status != "complete" || f.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte("abc"))) || f.Data != nil {
				t.Fatal(f)
			}
		} else if f.Status != "changed" || f.SHA256 != "" {
			t.Fatal(f)
		}
	}
}

func TestYAMLLockValidation(t *testing.T) {
	for _, tc := range []struct {
		data      string
		pnpm, pub bool
	}{
		{"lockfileVersion: 9\npackages: {}\n", true, true},
		{"lockfileVersion: null\npackages: {}\n", false, true},
		{"lockfileVersion: 'null'\npackages: []\n", true, false},
		{"lockfileVersion: [1, 2]\npackages: {foo: {version: 1}}\n", true, true},
		{"lockfileVersion: 1\npackages: {1: x}\n", true, false},
		{"!!binary cGFja2FnZXM=: {}\nlockfileVersion: 1\n", true, true},
		{"lockfileVersion: 1\npackages: {foo: 1, foo: 2}\n", false, false},
		{"lockfileVersion: 1\npackages: {foo: !!int bad}\n", false, false},
		{"lockfileVersion: 1\npackages: {foo: !!binary '@@'}\n", false, false},
		{"lockfileVersion: 1\npackages: {foo: &a 1, bar: *a}\n", false, false},
		{"lockfileVersion: 1\npackages: {<<: {foo: 1}}\n", false, false},
		{"lockfileVersion: 1\npackages: {}\n---\nother: 2\n", false, false},
		{"lockfileVersion: [\n", false, false},
		{"lockfileVersion: 1\npackages: " + strings.Repeat("[", 65) + "1" + strings.Repeat("]", 65) + "\n", false, false},
	} {
		for name, want := range map[string]bool{"pnpm-lock.yaml": tc.pnpm, "pubspec.lock": tc.pub} {
			if got := lockSyntax(name)([]byte(tc.data)) == ""; got != want {
				t.Errorf("%s: got %v, want %v, input %q", name, got, want, tc.data)
			}
		}
	}
}

func BenchmarkLargeYAMLLock(b *testing.B) {
	var data strings.Builder
	data.WriteString("lockfileVersion: '9.0'\npackages:\n")
	for i := 0; i < 35000; i++ {
		fmt.Fprintf(&data, "  package-%d:\n    resolution: {integrity: sha512-example}\n", i)
	}
	input := []byte(data.String())
	b.SetBytes(int64(len(input)))
	b.ReportAllocs()
	check := lockSyntax("pnpm-lock.yaml")
	for b.Loop() {
		if check(input) != "" {
			b.Fatal("invalid lockfile")
		}
	}
}
