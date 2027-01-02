package cli

import "testing"

func TestModuleVersion(t *testing.T) {
	for _, test := range []struct{ in, want string }{
		{"v1.0.0", "1.0.0"},
		{"v2.0.0-rc.1", "2.0.0-rc.1"},
		{"v2.0.0-alpha.0", "2.0.0-alpha.0"},
		{"v2.0.0-beta.12", "2.0.0-beta.12"},
		{"(devel)", ""},
		{"v0.0.0-20260924010203-abcdefabcdef", ""},
		{"v1.0.1-0.20260924010203-abcdefabcdef", ""},
		{"v1.0.0+dirty", ""},
		{"", ""},
	} {
		if got := moduleVersion(test.in); got != test.want {
			t.Errorf("moduleVersion(%q) = %q, want %q", test.in, got, test.want)
		}
	}
}
