package versiontext

import (
	"strings"
	"testing"
)

func TestSensitive(t *testing.T) {
	token := strings.Repeat("a1B2c3D4e5", 4)
	for _, s := range []string{
		"", "../src/App.csproj", `..\src\App.csproj`, "$(MSBuildThisFileDirectory)../a.props", "gen?.props", "**/*.props", "Newtonsoft.Json@13.0.3", "X@[1.0,2.0)",
		"http://localhost:8080", "https://example.invalid/a.props", `\\server\share\a.props`, "Microsoft.NET.Sdk/8.0.100", "'$(Configuration)|$(Platform)' == 'Debug|AnyCPU'",
		"'$(A)' != '' And '$(B)' == 'a@b'", `C:\build\a.props`, "$([MSBuild]::GetPathOfFileAbove('Directory.Build.props', '$(MSBuildThisFileDirectory)../'))", "@(Item->'%(Identity)')",
		"'$(Culture)' == 'sk-SK'", "Maven profile sk-lang-and-other-resources", "npm_install_and_build", "ghs_client/a.props", "io.grpc:protoc-gen-grpc-java:1.2:exe:osx",
	} {
		if Sensitive(s) {
			t.Errorf("withheld ordinary text %q", s)
		}
	}
	for _, s := range []string{
		"https://user:secret@example.invalid/a", "https://token@example.invalid/a", "https://example.invalid/a?sig=x", "https://example.invalid/a#x", "$(Root)https://u:p@h", `\\user:secret@server\share`, "$(Root)/a.props?token=x", "X@https://u:p@h",
		"user:secret@host/pom.xml", "'$(K)' == 'ghp_" + token + "'", "feed/npm_" + token, "$(Root)/glpat-" + token + "/a.props", "sk-" + token, "sk-proj-" + token, "AKIAABCDEFGHIJKLMNOP",
	} {
		if !Sensitive(s) {
			t.Errorf("kept %q", s)
		}
	}
}
