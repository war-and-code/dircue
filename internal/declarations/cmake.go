package declarations

import (
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/buildsys"
)

// ParseCMake reads CMakeLists.txt or meson.build manifests. It never executes build scripts.
// CMakeLists.txt: extracts project name from `project(Name ...)`.
// meson.build: extracts project name from `project('name', ...)` or `project("name", ...)`.
// configure.ac: extracts project name from AC_INIT([name], ...).
func ParseCMake(name string, content []byte) *Document {
	base := baseName(name)
	switch base {
	case "CMakeLists.txt":
		d := parseCMakeLists(name, content)
		addNativeBuildFacts(d, name, content)
		return d
	case "meson.build":
		d := parseMesonBuild(name, content)
		addNativeBuildFacts(d, name, content)
		return d
	case "configure.ac":
		d := parseConfigureAC(name, content)
		addNativeBuildFacts(d, name, content)
		return d
	}
	return nil
}

func parseCMakeLists(name string, content []byte) *Document {
	d := NewDocument(name, "cmake")
	if len(content) > int(MaxManifestBytes) || !utf8.Valid(content) {
		d.Parsed = false
		AddDiagnostic(d, "invalid-cmake", "CMakeLists.txt exceeds the byte limit or is not valid UTF-8.")
		return d
	}
	AddRequirement(d, Requirement{Kind: "declaration-semantics", Value: "cmake-lists-static-v1", State: "declared", Evidence: name})
	setNativeProjectName(d, name, content, "cmake-project-name", "missing-cmake-project-name", "A static project() call was not found in CMakeLists.txt; the file was not executed.")
	return d
}

func parseMesonBuild(name string, content []byte) *Document {
	d := NewDocument(name, "meson")
	if len(content) > int(MaxManifestBytes) || !utf8.Valid(content) {
		d.Parsed = false
		AddDiagnostic(d, "invalid-meson", "meson.build exceeds the byte limit or is not valid UTF-8.")
		return d
	}
	AddRequirement(d, Requirement{Kind: "declaration-semantics", Value: "meson-build-static-v1", State: "declared", Evidence: name})
	setNativeProjectName(d, name, content, "meson-project-name", "missing-meson-project-name", "A static project() call was not found in meson.build; the file was not executed.")
	return d
}

func parseConfigureAC(name string, content []byte) *Document {
	d := NewDocument(name, "autoconf")
	if len(content) > int(MaxManifestBytes) || !utf8.Valid(content) {
		d.Parsed = false
		AddDiagnostic(d, "invalid-autoconf", "configure.ac exceeds the byte limit or is not valid UTF-8.")
		return d
	}
	AddRequirement(d, Requirement{Kind: "declaration-semantics", Value: "autoconf-ac-static-v1", State: "declared", Evidence: name})
	setNativeProjectName(d, name, content, "autoconf-project-name", "missing-autoconf-project-name", "A static AC_INIT call was not found in configure.ac; the file was not executed.")
	return d
}

// Project identities use the same bounded lexical analysis as build observations.
func setNativeProjectName(d *Document, name string, content []byte, kind, missingCode, missingMessage string) {
	for _, f := range buildsys.Parse(name, content).Facts {
		if f.Kind == "project" && f.Condition == "" && f.Name != "" && len(f.Name) <= MaxStringBytes {
			d.Project.Name = f.Name
			AddRequirement(d, Requirement{Kind: kind, Value: f.Name, State: f.State, Evidence: name})
			return
		}
	}
	AddDiagnostic(d, missingCode, missingMessage)
}
