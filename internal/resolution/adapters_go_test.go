package resolution

import "testing"

func TestGoWorkspaceDuplicateModuleIdentityIsPartial(t *testing.T) {
	files := map[string]string{"go.work": "go 1.23\nuse (\n ./a\n ./b\n)\n", "a/go.mod": "module example.test/same\ngo 1.23\n", "b/go.mod": "module example.test/same\ngo 1.23\n"}
	u := adapterUnit(t, files, "go:go.work")
	if u.Coverage.LocalMembership != "partial" || u.Fingerprint.Digest != "" {
		t.Fatalf("duplicate identity accepted: %+v", u)
	}
}
