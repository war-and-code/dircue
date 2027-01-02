package buildsys

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// Seeds include literal declarations checked against the pinned upstream files
// listed in tests/build_adapters/fixtures.json.
func fuzzParser(f *testing.F, name string, seeds ...string) {
	for _, seed := range seeds {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		first := Parse(name, data)
		second := Parse(name, data)
		if !reflect.DeepEqual(first, second) {
			t.Fatalf("nondeterministic parse for %q", name)
		}
		if len(first.Facts) > MaxFacts {
			t.Fatalf("fact limit exceeded: %d", len(first.Facts))
		}
	})
}

func FuzzKbuildLine(f *testing.F) {
	fuzzParser(f, "Kbuild", "obj-$(CONFIG_EXT4_FS) += ext4.o\n", "obj-y += kernel/\n", "obj-m += module.o\n")
}
func FuzzCMakeLine(f *testing.F) {
	fuzzParser(f, "CMakeLists.txt", "project(absl LANGUAGES CXX VERSION 20240722)\n", "add_library(core STATIC core.cc)\n")
}
func FuzzBazelFile(f *testing.F) {
	fuzzParser(f, "BUILD.bazel", "cc_library(\n    name = \"atomic_hook\",\n    hdrs = [\"internal/atomic_hook.h\"],\n)\n", "cc_library(name = \"core\", deps = [\":dep\"])\n")
}
func FuzzMesonFile(f *testing.F) {
	fuzzParser(f, "meson.build", "project('systemd', 'c',\n        version : files('meson.version'),\n        license : 'LGPLv2+',\n)\n", "executable('app', 'main.c')\n")
}

func kbuildEntries(n int) []byte {
	var s strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&s, "obj-y += part%d.o\n", i)
	}
	return []byte(s.String())
}

func TestKbuildThreeThousandEntries(t *testing.T) {
	data := kbuildEntries(3000)
	if len(data) >= MaxBytes {
		t.Fatal("fixture exceeds parser input limit")
	}
	r := Parse("Kbuild", data)
	if len(r.Facts) != 3000 || len(r.Reasons) != 0 {
		t.Fatalf("expected 3000 literal entries: %d facts, %v", len(r.Facts), r.Reasons)
	}
}

func BenchmarkKbuildThreeThousandEntries(b *testing.B) {
	data := kbuildEntries(3000)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		Parse("Kbuild", data)
	}
}
