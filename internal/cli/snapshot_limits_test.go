package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/reportdiff"
)

func TestSnapshotSavedLimits(t *testing.T) {
	dir := t.TempDir()
	path, bom := filepath.Join(dir, "snap.json"), filepath.Join(dir, "bom.json")
	if err := os.WriteFile(bom, []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6","components":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(data []byte, want string) {
		t.Helper()
		var warn bytes.Buffer
		if err := writeSnapshot(io.Discard, &warn, json.RawMessage(data)); err != nil {
			t.Fatal(err)
		}
		if want == "" {
			if warn.Len() != 0 {
				t.Fatal(warn.String())
			}
			return
		}
		if !strings.Contains(warn.String(), want) {
			t.Fatalf("expected %q, got %q", want, warn.String())
		}
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeSnapshot(f, io.Discard, json.RawMessage(data)); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"compare", path, path}, {"reconcile", path, "--attach", "cyclonedx-json=" + bom}} {
			out, _, err := invoke(args...)
			if err == nil || out != "" || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: expected %q, got %v", args[0], want, err)
			}
		}
	}
	// Root, kind, array, two empty containers and an escaped string count as six.
	prefix := `{"kind":"snapshot","data":[{},[],"x\",[{",`
	exact := prefix + strings.Repeat("0,", reportdiff.MaxJSONNodes-7) + "0]}"
	check([]byte(exact), "")
	check([]byte(exact[:len(exact)-2]+",0]}"), "1000000 JSON nodes")
	data := bytes.Repeat([]byte("a"), reportdiff.MaxInputBytes)
	copy(data, `{"kind":"snapshot","data":"`)
	copy(data[len(data)-3:], `"}`)
	check(data[:len(data)-1], "")
	copy(data[len(data)-3:], `a"}`)
	check(data, "33554432 bytes")
}

func TestSnapshotOutputBoundaries(t *testing.T) {
	doc := json.RawMessage(`{"empty":[],"escaped":["a\",[]","\\",{}]}`)
	var out, warn bytes.Buffer
	if err := writeSnapshot(&out, &warn, doc); err != nil || out.String() != string(doc)+"\n" || warn.Len() != 0 {
		t.Fatalf("output %q, warnings %q, error %v", out.String(), warn.String(), err)
	}
	for split := range len(doc) + 1 {
		size := snapshotSize{nodes: 1}
		size.Write(doc[:split])
		size.Write(doc[split:])
		if size.bytes != len(doc) || size.nodes != 6 {
			t.Fatalf("split %d: %+v", split, size)
		}
	}
	if err := writeSnapshot(capabilityShortWriter{}, &warn, doc); err != io.ErrShortWrite {
		t.Fatalf("short write returned %v", err)
	}
}
