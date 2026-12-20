package resolution

import (
	"slices"
	"testing"
)

func TestNodeWorkspaceOwnershipQualifications(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		other      map[string]string
	}{
		{"explicit npm and yarn lock", `{"packageManager":"npm@10.0.0"}`, map[string]string{"yarn.lock": "# yarn lockfile v1\n"}},
		{"manager wrong type", `{"packageManager":42}`, nil},
		{"empty manager version", `{"packageManager":"npm@"}`, nil},
		{"non-object dependencies", `{"dependencies":["x"]}`, nil},
		{"postprepare", `{"scripts":{"postprepare":"echo hi"}}`, nil},
		{"same workspace name", `{"workspaces":["packages/*"]}`, map[string]string{"packages/a/package.json": `{"name":"repeated"}`, "packages/b/package.json": `{"name":"repeated"}`}},
		{"dynamic path pattern", `{"workspaces":["./packages/../*"]}`, nil},
		{"unknown workspace dependency", `{"dependencies":{"lib":"workspace:*"}}`, nil},
		{"unresolved local protocol", `{"dependencies":{"lib":"../lib"}}`, nil},
		{"unsupported patch", `{"dependencies":{"lib":"patch:lib@1#./fix.patch"}}`, nil},
		{"local lifecycle", `{"dependencies":{"lib":"file:lib"}}`, map[string]string{"lib/package.json": `{"scripts":{"prepare":"echo hi"}}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"package.json": tc.body}
			for k, v := range tc.other {
				files[k] = v
			}
			u := adapterUnit(t, files, "npm:package.json")
			if u.Fingerprint.Status != "partial" || u.Fingerprint.Digest != "" {
				t.Fatalf("unqualified: %+v", u)
			}
		})
	}
}

func TestPNPMWorkspaceWithoutRootPackage(t *testing.T) {
	files := map[string]string{"pnpm-workspace.yaml": "packages: ['packages/*', '!packages/no']\n", "pnpm-lock.yaml": "lockfileVersion: '9.0'\n", "packages/lib/package.json": `{"name":"lib"}`, "packages/no/package.json": `{"name":"excluded"}`}
	u := adapterUnit(t, files, "pnpm:pnpm-workspace.yaml")
	if !slices.Equal(u.Members, []string{"packages/lib/package.json", "pnpm-workspace.yaml"}) || u.Fingerprint.Digest == "" || !hasAdapterInput(u, "pnpm-lock.yaml") {
		t.Fatalf("missing workspace: %+v", u)
	}
}

func TestAdapterYAMLIsSingleMapping(t *testing.T) {
	for _, data := range []string{"", "null\n", "---\npackages: []\n---\npackages: [app]\n", "x: &a [app]\npackages: *a\n", "packages: []\npackages: [app]\n", "!!map {packages: []}\n---\ninvalid: ["} {
		var raw map[string]any
		if err := decodeAdapterYAML([]byte(data), &raw); err == nil {
			t.Errorf("accepted %q", data)
		}
	}
}

func TestNodeScriptConditionIsStrictAndLocal(t *testing.T) {
	for _, tc := range []struct {
		body    string
		present bool
	}{
		{`{"scripts":{"postprepare":"echo secret"}}`, true},
		{`{"scripts":{"prepare":" "}}`, false},
		{`{"Scripts":{"prepare":"echo misleading"}}`, false},
		{`{"scripts":{"prepare":"one"},"scripts":{"prepare":"two"}}`, false},
	} {
		u := adapterUnit(t, map[string]string{"package.json": tc.body}, "npm:package.json")
		if (len(u.Conditions) > 0) != tc.present || tc.present && (u.Conditions[0].Path != "package.json" || u.Conditions[0].Code != "npm_lifecycle_script" || u.Conditions[0].State != "observed") {
			t.Fatalf("wrong condition: %+v", u)
		}
	}
}
