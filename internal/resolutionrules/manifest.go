package resolutionrules

import (
	"path"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/ecosystems"
)

// NuGetXMLInput selects MSBuild sources already retained by the NuGet adapter.
func NuGetXMLInput(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".props", ".targets", ".user":
		return true
	}
	return MemberRole("nuget", name) != ""
}

// MaxSolutionMembers bounds both generated and saved solution groups.
const MaxSolutionMembers = 4096

// MemberRole is the input role a complete v1 unit must supply for a member.
// A lockfile or a manifest from another ecosystem cannot identify a unit.
func MemberRole(ecosystem, file string) string {
	b := path.Base(file)
	switch ecosystem {
	case "maven":
		if b == "pom.xml" {
			return "manifest"
		}
	case "gradle":
		switch b {
		case "settings.gradle", "settings.gradle.kts":
			return "settings"
		case "build.gradle", "build.gradle.kts":
			return "build-script"
		}
	case "npm", "pnpm", "yarn", "bun":
		if b == "package.json" {
			return "manifest"
		}
		if ecosystem == "pnpm" && b == "pnpm-workspace.yaml" {
			return "workspace-config"
		}
	case "nuget":
		switch strings.ToLower(path.Ext(b)) {
		case ".csproj", ".fsproj", ".vbproj":
			return "manifest-or-import"
		}
	case "flyway":
		if strings.EqualFold(b, "flyway.conf") {
			return "manifest"
		}
	case "liquibase":
		if strings.EqualFold(b, "liquibase.properties") {
			return "manifest"
		}
	case "terraform":
		if TerraformFile(b) {
			return "manifest"
		}
	case "helm":
		if b == "Chart.yaml" {
			return "manifest"
		}
	case "dbt":
		if b == "dbt_project.yml" {
			return "manifest"
		}
	case "swift":
		if b == "Package.swift" {
			return "manifest"
		}
	case "mix":
		if b == "mix.exs" {
			return "manifest"
		}
	case "sbt":
		if b == "build.sbt" {
			return "manifest"
		}
	case "composer":
		if b == "composer.json" {
			return "manifest"
		}
	case "cargo":
		if b == "Cargo.toml" {
			return "manifest"
		}
	case "go":
		if b == "go.work" || b == "go.mod" {
			return "manifest"
		}
	case "python":
		_, root := RequirementsPath(file)
		if root || b == "pyproject.toml" || b == "Pipfile" || b == "setup.py" || b == "setup.cfg" {
			return "manifest-or-include"
		}
	case "ruby":
		if b == "Gemfile" || b == "gems.rb" || path.Ext(b) == ".gemspec" {
			return "manifest-or-gemspec"
		}
	case "pub":
		if b == "pubspec.yaml" {
			return "manifest"
		}
	default:
		if ecosystems.Uses(ecosystem, file) {
			return "manifest"
		}
	}
	return ""
}

// TerraformFile matches Terraform and OpenTofu source in either syntax.
func TerraformFile(name string) bool {
	for _, suffix := range []string{".tf", ".tf.json", ".tofu", ".tofu.json"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// Pylock matches the standard Python lockfile names, pylock.toml and
// pylock.<name>.toml. The standard does not allow a dot in the name.
func Pylock(base string) bool {
	name, ok := strings.CutPrefix(base, "pylock.")
	if !ok {
		return false
	}
	name, ok = strings.CutSuffix(name, "toml")
	return ok && (name == "" || strings.HasSuffix(name, ".") && len(name) > 1 && strings.Count(name, ".") == 1)
}

// RequirementsPath distinguishes standalone requirements environments from
// other text files that can contribute only through an explicit include.
func RequirementsPath(name string) (isText, isRoot bool) {
	if !strings.HasSuffix(name, ".txt") && !strings.HasSuffix(name, ".in") {
		return false, false
	}
	base := path.Base(name)
	return true, strings.HasPrefix(base, "requirements") || strings.HasPrefix(base, "constraints") || path.Base(path.Dir(name)) == "requirements"
}
