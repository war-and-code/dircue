package buildsys

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func has(r Result, kind, name string) bool {
	return slices.ContainsFunc(r.Facts, func(f Fact) bool { return f.Kind == kind && f.Name == name })
}
func TestKbuildAndKconfig(t *testing.T) {
	r := Parse("Kbuild", []byte("# obj-y += bad.o\nobj-y += core.o drivers/\nobj-m += mod.o\nobj-$(CONFIG_NET) += net.o\n"))
	for _, x := range []struct{ k, n string }{{"kbuild-object", "core.o"}, {"kbuild-object", "mod.o"}, {"kbuild-object", "net.o"}, {"kbuild-subdir", "drivers"}} {
		if !has(r, x.k, x.n) {
			t.Fatalf("missing %+v: %+v", x, r)
		}
	}
	if !slices.ContainsFunc(r.Facts, func(f Fact) bool { return f.Name == "net.o" && f.Condition == "CONFIG_NET" }) {
		t.Fatal(r)
	}
	k := Parse("Kconfig", []byte("# config BAD\nconfig GOOD\nmenuconfig OTHER\n"))
	if !has(k, "kconfig-symbol", "GOOD") || !has(k, "kconfig-symbol", "OTHER") || has(k, "kconfig-symbol", "BAD") {
		t.Fatal(k)
	}
}
func TestCMakeLiteralAndUnresolved(t *testing.T) {
	s := `project(demo)
add_library(core STATIC x.cc)
if(FLAG)
add_executable(app main.cc)
target_link_libraries(app PRIVATE core ${DEP} $<TARGET_FILE:core>)
endif()
include(${WHERE})
add_library(${DYNAMIC} STATIC x.cc)`
	r := Parse("CMakeLists.txt", []byte(s))
	if !has(r, "cmake-library-static", "core") || !has(r, "cmake-executable", "app") || !has(r, "build-link", "app") || has(r, "cmake-library-static", "${DYNAMIC}") {
		t.Fatal(r)
	}
	if !slices.Contains(r.Reasons, "computed_include") || !slices.Contains(r.Reasons, "computed_target") || !slices.Contains(r.Reasons, "computed_link") {
		t.Fatal(r)
	}
	if !slices.ContainsFunc(r.Facts, func(f Fact) bool { return f.Name == "app" && f.Condition != "" }) {
		t.Fatal(r)
	}
}
func TestBazelMesonAutomakeAndMake(t *testing.T) {
	cases := []struct{ file, source, kind, name string }{{"BUILD.bazel", `cc_library(name = "core", srcs = ["a.cc"], deps = [":local"])`, "bazel-cc_library", "core"}, {"meson.build", "project('demo', 'c')\nexecutable('app', 'main.c')", "meson-executable", "app"}, {"Makefile.am", "bin_PROGRAMS = app\nSUBDIRS = lib\n", "automake-executable", "app"}, {"configure.ac", "AC_INIT([sample], [1.0])", "project", "sample"}, {"Makefile", ".PHONY: clean\nclean:\n\ttrue\napp: a.o\n%.o: %.c\n", "make-target", "app"}}
	for _, tc := range cases {
		r := Parse(tc.file, []byte(tc.source))
		if !has(r, tc.kind, tc.name) {
			t.Errorf("%s: %+v", tc.file, r)
		}
		if has(r, "make-target", "clean") {
			t.Fatal("phony retained")
		}
	}
	r := Parse("BUILD", []byte("load(\"//x:defs.bzl\", \"cc_library\")\ncc_library(name=\"foo\",srcs=glob([\"*.c\"]))"))
	if has(r, "bazel-cc_library", "foo") || !slices.Contains(r.Reasons, "unresolved_rule_origin") {
		t.Fatal(r)
	}
}
func TestBoundsAndDeterminism(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&b, "config KEY_%d\n", i)
	}
	a := Parse("Kconfig", []byte(b.String()))
	if len(a.Facts) != 5000 || !reflect.DeepEqual(a, Parse("Kconfig", []byte(b.String()))) {
		t.Fatalf("facts %d", len(a.Facts))
	}
	if r := Parse("CMakeLists.txt", []byte{0xff}); len(r.Reasons) == 0 {
		t.Fatal("invalid UTF-8 silently accepted")
	}
}
func BenchmarkKbuild(b *testing.B) {
	data := []byte(strings.Repeat("obj-y += core.o nested/\n", 3000))
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		Parse("Kbuild", data)
	}
}

// Labels were checked against Linux v6.10 fs/ext4/Makefile, independently of the parser.
func TestLinuxExt4ObservedObjects(t *testing.T) {
	source := "obj-$(CONFIG_EXT4_FS) += ext4.o\next4-y := balloc.o bitmap.o\nobj-$(CONFIG_EXT4_KUNIT_TESTS) += ext4-inode-test.o\n"
	r := Parse("fs/ext4/Makefile", []byte(source))
	if len(r.Facts) != 2 || !slices.ContainsFunc(r.Facts, func(f Fact) bool { return f.Name == "ext4.o" && f.Condition == "CONFIG_EXT4_FS" }) || !slices.ContainsFunc(r.Facts, func(f Fact) bool { return f.Name == "ext4-inode-test.o" && f.Condition == "CONFIG_EXT4_KUNIT_TESTS" }) {
		t.Fatalf("unexpected ext4 labels: %+v", r)
	}
}

func TestCallsIgnoreNonDeclarations(t *testing.T) {
	cmake := `#[=[
add_library(commented STATIC x.c)
]=]
[=[add_library(bracketed STATIC x.c)]=]
"add_library(quoted STATIC x.c)"
add_library(alias ALIAS real)
add_library(imported STATIC IMPORTED)
add_library(real STATIC x.c)
`
	r := Parse("CMakeLists.txt", []byte(cmake))
	for _, name := range []string{"commented", "bracketed", "quoted", "alias", "imported"} {
		if slices.ContainsFunc(r.Facts, func(f Fact) bool { return f.Name == name }) {
			t.Fatalf("false target %s: %+v", name, r)
		}
	}
	if !has(r, "cmake-library-static", "real") || !slices.Contains(r.Reasons, "alias_or_imported_target") {
		t.Fatal(r)
	}
	meson := Parse("meson.build", []byte("object.executable('method', 'x.c')\nexecutable('prefix' + suffix, 'x.c')\nexecutable('real', 'x.c')"))
	if has(meson, "meson-executable", "method") || has(meson, "meson-executable", "prefix") || !has(meson, "meson-executable", "real") {
		t.Fatal(meson)
	}
}

func TestAutoconfDnlIsNotProject(t *testing.T) {
	r := Parse("configure.ac", []byte("dnl AC_INIT([fake], [1])\nAC_INIT([real], [1])\n"))
	if has(r, "project", "fake") || !has(r, "project", "real") {
		t.Fatal(r)
	}
}

func TestIncludesRemainUnresolved(t *testing.T) {
	for _, tc := range []struct{ file, source string }{
		{"CMakeLists.txt", "include(cmake/helpers.cmake)"},
		{"Makefile", "include common.mk\n"},
	} {
		r := Parse(tc.file, []byte(tc.source))
		if !slices.Contains(r.Reasons, "unresolved_include") {
			t.Fatalf("%s: %+v", tc.file, r)
		}
	}
}

func TestMakeAssignmentAndPhonyForms(t *testing.T) {
	for _, name := range []string{"Makefile", "makefile", "GNUmakefile"} {
		r := Parse(name, []byte("FOO ::= bar\nexport FLAGS ::= debug\nBAR :::= baz\n.PHONY : clean\nclean:\n.SUFFIXES: .c .o\n%.o: %.c\napp:: main.o\n"))
		if has(r, "make-target", "FOO") || has(r, "make-target", "BAR") || has(r, "make-target", "clean") || !has(r, "make-target", "app") || len(r.Facts) != 1 {
			t.Fatalf("%s: %+v", name, r)
		}
	}
}

func TestBazelTripleQuotedStrings(t *testing.T) {
	for _, s := range []string{`"""Build "unmatched ) closing paren"""`, `'''Build 'unmatched ] closing bracket'''`} {
		r := Parse("BUILD.bazel", []byte(s+"\ncc_library(name=\"core\", srcs=[\"core.cc\"])\n"))
		if !has(r, "bazel-cc_library", "core") || slices.Contains(r.Reasons, "syntax_depth_limit") {
			t.Fatal(r)
		}
	}
}

func TestMakeContinuationAndRuleBoundaries(t *testing.T) {
	r := Parse("Makefile", []byte("build:\r\ntest:\r\n.PHONY : build \\\r\n\ttest\r\napp:: app.o\r\nobj-m += ext.o \\\r\n\tother.o\r\noverride FLAGS ::= 1\nprivate VAR :::= ok\n"))
	if len(r.Facts) != 3 || !has(r, "make-target", "app") || !has(r, "kbuild-object", "ext.o") || !has(r, "kbuild-object", "other.o") {
		t.Fatalf("unexpected rules: %+v", r)
	}
	for _, suffix := range []string{"", "\n", "\r\n"} {
		incomplete := Parse("Makefile", []byte("obj-y += bad.o \\"+suffix))
		if !slices.Contains(incomplete.Reasons, "incomplete_continuation") || len(incomplete.Facts) != 0 {
			t.Errorf("lost continuation at EOF %q: %+v", suffix, incomplete)
		}
	}
}
