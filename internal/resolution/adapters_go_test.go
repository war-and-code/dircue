package resolution

import (
	"slices"
	"testing"
)

func TestGoWorkspaceDuplicateModuleIdentityIsPartial(t *testing.T) {
	files := map[string]string{"go.work": "go 1.23\nuse (\n ./a\n ./b\n)\n", "a/go.mod": "module example.test/same\ngo 1.23\n", "b/go.mod": "module example.test/same\ngo 1.23\n"}
	u := adapterUnit(t, files, "go:go.work")
	if u.Coverage.LocalMembership != "partial" || u.Fingerprint.Digest != "" {
		t.Fatalf("duplicate identity accepted: %+v", u)
	}
}

func TestGoCompetingWorkspacesArePartial(t *testing.T) {
	files := map[string]string{
		"go.work":        "go 1.23\nuse ./module\n",
		"nested/go.work": "go 1.23\nuse ../module\n",
		"module/go.mod":  "module example.test/module\ngo 1.23\n",
	}
	units, unassigned := Adapters(adapterFiles(files), nil)
	if len(units) != 2 || len(unassigned) != 1 || unassigned[0].Path != "module/go.mod" || unassigned[0].Reason != "competing_roots" {
		t.Fatalf("ambiguous Go ownership: %+v %+v", units, unassigned)
	}
	for _, u := range units {
		if u.Coverage.LocalMembership != "partial" || u.Fingerprint.Digest != "" || !slices.Contains(u.ReasonCodes, "competing_roots") {
			t.Fatalf("overlapping workspaces accepted: %+v", u)
		}
	}
}
