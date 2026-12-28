package dircuemap

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNamespaceFamiliesEndToEnd(t *testing.T) {
	tests := []struct{ name, file, content, pattern string }{
		{"npm", "package.json", `{"name":"app","version":"1.0.0","dependencies":{"@example/core":"^1.0.0"}}`, "npm:@example/*"},
		{"npm legacy uppercase", "package.json", `{"name":"app","version":"1.0.0","dependencies":{"LegacyName":"^1.0.0"}}`, "npm:LegacyName"},
		{"go", "go.mod", "module example.com/app\n\ngo 1.22\n\nrequire github.com/example/core v1.0.0\n", "go:github.com/example/*"},
		{"python", "pyproject.toml", "[project]\nname='app'\nversion='1.0.0'\ndependencies=['Example_Core>=1']\n", "pypi:example.*"},
		{"cargo", "Cargo.toml", "[package]\nname='app'\nversion='0.1.0'\n[dependencies]\nexample-core='1'\n", "cargo:example.*"},
		{"gradle", "build.gradle", "plugins { id 'java' }\ndependencies { implementation 'org.example:core:1.0' }\n", "gradle:org.example"},
		{"nuget", "App.csproj", `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="Example.Core" Version="1.0" /></ItemGroup></Project>`, "nuget:example.*"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, tc.file), []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			doc, err := Build(t.Context(), root, Options{Source: "directory", NamespacePatterns: []string{tc.pattern}})
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, u := range doc.ResolutionUnits.Units {
				if u.NamespaceEvidence != nil && len(u.NamespaceEvidence.Matches) > 0 {
					found = true
				}
			}
			if !found {
				t.Fatalf("no namespace match: %+v", doc.ResolutionUnits)
			}
		})
	}
}

func TestNamespaceSharedInputsEndToEnd(t *testing.T) {
	tests := []struct{ name, manifest, content, shared, sharedContent, pattern string }{
		{"nuget", "App.csproj", `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageReference Include="Example.Core" /></ItemGroup></Project>`, "Directory.Packages.props", `<Project><ItemGroup><PackageVersion Include="Example.Core" Version="1" /></ItemGroup></Project>`, "nuget:example.*"},
		{"custom Gradle catalog", "settings.gradle.kts", `dependencyResolutionManagement { versionCatalogs { create("deps") { from(files("versions/custom.toml")) } } }`, "versions/custom.toml", "[libraries]\ncore = { module = 'org.example:core', version = '1' }\n", "gradle:org.example"},
		{"gradle", "build.gradle", `dependencies { implementation(libs.core) }`, "gradle/libs.versions.toml", "[libraries]\ncore = { module = 'org.example:core', version = '1' }\n", "gradle:org.example"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			os.MkdirAll(filepath.Dir(filepath.Join(root, tc.shared)), 0700)
			if err := os.WriteFile(filepath.Join(root, tc.manifest), []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, tc.shared), []byte(tc.sharedContent), 0600); err != nil {
				t.Fatal(err)
			}
			doc, err := Build(t.Context(), root, Options{Source: "directory", NamespacePatterns: []string{tc.pattern}})
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, u := range doc.ResolutionUnits.Units {
				if u.NamespaceEvidence != nil {
					for _, m := range u.NamespaceEvidence.Matches {
						if m.Manifest == tc.shared {
							found = true
						}
					}
				}
			}
			if !found {
				t.Fatalf("shared input attribution missing: %+v", doc.ResolutionUnits)
			}
		})
	}
}

func TestNamespaceRenamedAndUnsupportedDependencies(t *testing.T) {
	tests := []struct {
		name, file, content, pattern string
		want                         bool
	}{
		{"cargo package name", "Cargo.toml", "[package]\nname='app'\nversion='0.1.0'\n[dependencies]\nalias={package='example-core',version='1'}\n", "cargo:example-core", true},
		{"cargo alias is not package", "Cargo.toml", "[package]\nname='app'\nversion='0.1.0'\n[dependencies]\nexample-core={package='other',version='1'}\n", "cargo:example-core", false},
		{"npm alias unresolved", "package.json", `{"name":"app","version":"1.0.0","dependencies":{"@example/core":"npm:other@1"}}`, "npm:@example/core", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, tc.file), []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			doc, err := Build(t.Context(), root, Options{Source: "directory", NamespacePatterns: []string{tc.pattern}})
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, u := range doc.ResolutionUnits.Units {
				if u.NamespaceEvidence != nil && len(u.NamespaceEvidence.Matches) > 0 {
					found = true
				}
			}
			if found != tc.want {
				t.Fatalf("matches=%v, want %v: %+v", found, tc.want, doc.ResolutionUnits)
			}
		})
	}
}
