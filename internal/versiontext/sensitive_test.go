package versiontext

import "testing"

func TestSensitive(t *testing.T) {
	for _, s := range []string{
		"", "../src/App.csproj", `..\src\App.csproj`, "$(MSBuildThisFileDirectory)../a.props", "gen?.props", "**/*.props", "Newtonsoft.Json@13.0.3", "X@[1.0,2.0)",
		"http://localhost:8080", "https://example.invalid/a.props", `\\server\share\a.props`, "Microsoft.NET.Sdk/8.0.100", "'$(Configuration)|$(Platform)' == 'Debug|AnyCPU'",
		"'$(A)' != '' And '$(B)' == 'a@b'", `C:\build\a.props`, "$([MSBuild]::GetPathOfFileAbove('Directory.Build.props', '$(MSBuildThisFileDirectory)../'))", "@(Item->'%(Identity)')",
	} {
		if Sensitive(s) {
			t.Errorf("withheld ordinary text %q", s)
		}
	}
	for _, s := range []string{
		"https://user:secret@example.invalid/a", "https://token@example.invalid/a", "https://example.invalid/a?sig=x", "https://example.invalid/a#x", "$(Root)https://u:p@h", `\\user:secret@server\share`, "$(Root)/a.props?token=x", "X@https://u:p@h",
	} {
		if !Sensitive(s) {
			t.Errorf("kept %q", s)
		}
	}
}
