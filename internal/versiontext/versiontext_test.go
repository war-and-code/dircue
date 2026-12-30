package versiontext

import (
	"strings"
	"testing"
)

func TestWithhold(t *testing.T) {
	for _, s := range []string{
		"", "1.0.0", "v1.2.3-rc.1+build.5", "^1.2.0", ">=1.0,<2.0", "==1.4.*", "~=2.1", "===1.0", "[1.0,2.0)", "1.x || >=2.5.0 <3", "latest", "workspace:*",
		"${revision}", "$(LibVersion)", "0.0.0-20240102030405-abcdef123456", "1.0.0-SNAPSHOT", "npm", "skip-1", "1.0-sk-lang", "1.2.3+sk-lang", "1.0.0-rc.sk-lang", "2.0_npm_1", "AKIA", "sha256:" + strings.Repeat("a", 64),
	} {
		if Withhold(s) || Credential(s) {
			t.Errorf("withheld ordinary version %q", s)
		}
	}
	for _, s := range []string{
		"ghp_x", "gho_x", "ghu_x", "ghs_x", "ghr_x", "github_pat_x", "glpat-x", "xoxb-1", "xoxp-1", "npm_x", "sk-x", "AIza" + strings.Repeat("a", 20), "AKIA" + strings.Repeat("A", 16), "ASIA" + strings.Repeat("7", 16),
		"1.0.0-ghp_x", "1.0.0+github_pat_x", "1.0.0-glpat-x", "1.0.0+rc.xoxb-x",
		"1.0.0+AIza" + strings.Repeat("a", 20), "1.0.0+AKIA" + strings.Repeat("A", 16), "1.0.0-ASIA" + strings.Repeat("7", 16),
		"GHP_x", "==ghp_x", ">=1, ghp_x", "[ghp_x,2)", "1 || npm_x", "!ghp_x", "'ghp_x'", "\"ghp_x\"",
	} {
		if !Withhold(s) || !Credential(s) {
			t.Errorf("retained credential-like version %q", s)
		}
	}
	// An assignment or expression tail is not a version, but it is ordinary
	// text in a marker.
	for _, s := range []string{"password=x", "TOKEN = x", "1.0; password", "1.0;", "python_version=='3.8'"} {
		if !Withhold(s) || Credential(s) {
			t.Errorf("wrong result for assignment %q", s)
		}
	}
}

func TestJVMVersion(t *testing.T) {
	for coordinate, want := range map[string]string{
		"": "", "g": "", "g:a": "", "g:a:1.0": "1.0", "g:a:1.0:tests": "1.0:tests", "npm_group:sk-artifact:1.0": "1.0", "g:a:ghp_x": "ghp_x", "::1": "1",
	} {
		if got := JVMVersion(coordinate); got != want {
			t.Errorf("%q: got %q, want %q", coordinate, got, want)
		}
	}
}
