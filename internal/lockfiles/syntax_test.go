package lockfiles

import (
	"strings"
	"testing"
)

func TestInspectSyntaxUsesNativeReaders(t *testing.T) {
	for _, tc := range []struct{ path, data, state, version string }{{"package-lock.json", `{"lockfileVersion":3,"packages":{"":{}}}`, "supported", "3"}, {"npm-shrinkwrap.json", `{"lockfileVersion":2,"packages":{"":{}}}`, "supported", "2"}, {"packages.lock.json", `{"version":1,"dependencies":{"net8.0":{}}}`, "supported", "1"}, {"packages.app.lock.json", `{"version":2,"dependencies":{"net8.0":{}}}`, "supported", "2"}, {"package-lock.json", `{"lockfileVersion":1}`, "unsupported", ""}, {"packages.lock.json", `{"version":1,"dependencies":{}}`, "unsupported", "1"}, {"yarn.lock", "", "unsupported", ""}} {
		state, version, reason := InspectSyntax(tc.path, []byte(tc.data))
		if state != tc.state || version != tc.version || state == "unsupported" && reason == "" {
			t.Fatalf("%s: %s %s %s", tc.path, state, version, reason)
		}
	}
	state, _, reason := InspectSyntax("package-lock.json", []byte(strings.Repeat("x", int(DefaultMaxFileBytes)+1)))
	if state != "unsupported" || reason != "lockfile-byte-limit" {
		t.Fatal(state, reason)
	}
}
