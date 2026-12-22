package resolution

import (
	"bytes"
	"crypto/sha256"
	"fmt"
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
