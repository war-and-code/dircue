package declarations

import (
	"path"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/projects"
)

// manifestFamily groups formats that share dependency resolution semantics.
func manifestFamily(name string) string {
	b := path.Base(name)
	switch b {
	case "package.json":
		return "npm"
	case "go.mod", "go.work":
		return "go"
	case "pyproject.toml", "setup.py", "setup.cfg", "Pipfile":
		return "python"
	case "Cargo.toml":
		return "cargo"
	case "Gemfile", "application.rb":
		return "ruby"
	case "deno.json", "deno.jsonc":
		return "deno"
	case "Kbuild", "Kconfig":
		return "kernel"
	case "CMakeLists.txt":
		return "cmake"
	case "meson.build":
		return "meson"
	case "configure.ac", "Makefile.am":
		return "autoconf"
	case "Makefile", "GNUmakefile", "makefile":
		return "make"
	case "MODULE.bazel", "WORKSPACE", "BUILD", "BUILD.bazel", "BUCK", "BUCK.v2":
		return "bazel"
	case "deps.edn", "project.clj":
		return "clojure"
	case "cpanfile", "Makefile.PL":
		return "perl"
	case "composer.json":
		return "php"
	case "Package.swift":
		return "swift"
	case "pubspec.yaml":
		return "dart"
	case "mix.exs":
		return "elixir"
	case "rebar.config":
		return "erlang"
	case "build.sbt":
		return "scala"
	case "build.zig":
		return "zig"
	case "Project.toml":
		return "julia"
	case "DESCRIPTION":
		return "r"
	}
	if strings.HasSuffix(b, ".gemspec") {
		return "ruby"
	}
	if strings.HasSuffix(b, ".cabal") || b == "stack.yaml" {
		return "haskell"
	}
	if strings.HasSuffix(b, ".txt") && (strings.HasPrefix(b, "requirements") || path.Base(path.Dir(name)) == "requirements") {
		return "python"
	}
	if projects.IsDotnet(name) {
		return "nuget"
	}
	if projects.IsJVM(name) {
		if b == "pom.xml" || b == "toolchains.xml" {
			return "maven"
		}
		return "gradle"
	}
	return "other"
}
