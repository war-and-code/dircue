package artifacts

import (
	"context"
	"encoding/binary"
	"math"
	"testing"
)

func elfFixture(prefix int, start, length uint64) []byte {
	b := make([]byte, prefix)
	copy(b, "\x7fELF")
	b[4], b[5], b[6] = 2, 1, 1
	binary.LittleEndian.PutUint16(b[16:], 2)
	binary.LittleEndian.PutUint64(b[32:], 64)
	binary.LittleEndian.PutUint16(b[52:], 64)
	binary.LittleEndian.PutUint16(b[54:], 56)
	binary.LittleEndian.PutUint16(b[56:], 1)
	binary.LittleEndian.PutUint32(b[64:], 1)
	binary.LittleEndian.PutUint64(b[72:], start)
	binary.LittleEndian.PutUint64(b[96:], length)
	return b
}

func TestELFLoadRangesSelectedPrefix(t *testing.T) {
	cases := []struct {
		name          string
		start, length uint64
		size          int64
		valid         bool
		want          [][2]int
	}{
		{"clipped", 100, 300, 400, true, [][2]int{{100, 256}}},
		{"outside prefix", 300, 100, 400, true, nil},
		{"empty at end", 400, 0, 400, true, nil},
		{"past file", 300, 101, 400, false, nil},
		{"offset overflow", math.MaxUint64, 2, 400, false, nil},
		{"length overflow", 100, math.MaxUint64, 400, false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := elfLoadRanges(elfFixture(256, tc.start, tc.length), tc.size)
			if ok != tc.valid || len(got) != len(tc.want) {
				t.Fatalf("got %v, %v; want %v, %v", got, ok, tc.want, tc.valid)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("got %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestExecutableDiagnostics(t *testing.T) {
	elf32 := elfFixture(256, 0, 256)
	elf32[4] = 1
	badELF := elfFixture(256, 0, 257)
	cases := []struct {
		name       string
		data       []byte
		size       int64
		diagnostic string
	}{
		{"elf32", elf32, 256, "unsupported_executable_format"},
		{"pe", []byte("MZ"), 2, "unsupported_executable_format"},
		{"mach-o", []byte{0xfe, 0xed, 0xfa, 0xcf}, 4, "unsupported_executable_format"},
		{"invalid elf", badELF, 256, "invalid_elf_headers"},
		{"no selected load range", elfFixture(256, 300, 100), 400, "buildinfo_may_be_outside_prefix"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := Inspect(context.Background(), tc.name, tc.size, tc.data)
			if o.Status != "uninspected" || len(o.Diagnostics) != 1 || o.Diagnostics[0] != tc.diagnostic {
				t.Fatalf("unexpected observation: %+v", o)
			}
		})
	}
}

func TestELFBuildInfoInClippedLoad(t *testing.T) {
	const fullSize = MaxInputBytes + 1024
	b := make([]byte, MaxInputBytes)
	copy(b, goELFFixture())
	binary.LittleEndian.PutUint64(b[96:], fullSize)
	o := Inspect(context.Background(), "app", fullSize, b)
	if o.Format != "go_buildinfo" || o.Status != "partial" || len(o.Facts) != 4 || len(o.Diagnostics) != 1 || o.Diagnostics[0] != "prefix_only" {
		t.Fatalf("unexpected observation: %+v", o)
	}
}
