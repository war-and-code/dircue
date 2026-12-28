package resolution

import (
	"slices"
	"strings"
	"testing"
)

func TestUncertainWorkspaceDoesNotCertifyDescendant(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		files    map[string]string
	}{
		{"node pattern", "npm:packages/app/package.json", map[string]string{"package.json": `{"workspaces":["packages/[a-z]*"]}`, "packages/app/package.json": `{}`}},
		{"node malformed", "npm:packages/app/package.json", map[string]string{"package.json": `{`, "packages/app/package.json": `{}`}},
		{"pnpm malformed", "npm:packages/app/package.json", map[string]string{"pnpm-workspace.yaml": "packages: [", "packages/app/package.json": `{}`}},
		{"go malformed", "go:sub/go.mod", map[string]string{"go.work": "use (\n", "sub/go.mod": "module example.com/sub\ngo 1.23\n"}},
		{"python pattern", "python:packages/sub/pyproject.toml", map[string]string{"pyproject.toml": "[tool.uv.workspace]\nmembers = ['packages/[a-z]*']\n", "packages/sub/pyproject.toml": "[project]\nname='sub'\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := adapterUnit(t, tc.files, tc.id)
			if u.Coverage.LocalMembership != "partial" || u.Fingerprint.Digest != "" || !slices.Contains(u.ReasonCodes, "ancestor_workspace_uninspected") {
				t.Fatalf("unqualified descendant: %+v", u)
			}
		})
	}
}

func TestUnmodeledAdjacentInputsQualifyOrChangeDigest(t *testing.T) {
	for _, tc := range []struct {
		id, target string
		files      map[string]string
	}{
		{"npm:app/package.json", ".npmrc", map[string]string{"app/package.json": `{}`, ".npmrc": "registry=x"}},
		{"npm:app/package.json", ".yarnrc", map[string]string{"app/package.json": `{}`, ".yarnrc": "x y"}},
		{"npm:package.json", "bun.lock", map[string]string{"package.json": `{}`, "bun.lock": "{}"}},
		{"npm:package.json", "bun.lockb", map[string]string{"package.json": `{}`, "bun.lockb": "binary"}},
		{"npm:package.json", "packages/app/.npmrc", map[string]string{"package.json": `{"workspaces":["packages/*"]}`, "packages/app/package.json": `{}`, "packages/app/.npmrc": "registry=x"}},
		{"npm:package.json", "rush.json", map[string]string{"package.json": `{}`, "rush.json": "{}"}},
		{"python:pyproject.toml", "pdm.lock", map[string]string{"pyproject.toml": "[project]\nname='x'\n", "pdm.lock": ""}},
		{"python:pyproject.toml", "pylock.toml", map[string]string{"pyproject.toml": "[project]\nname='x'\n", "pylock.toml": ""}},
	} {
		t.Run(tc.target, func(t *testing.T) {
			u := adapterUnit(t, tc.files, tc.id)
			if !hasAdapterInput(u, tc.target) || (!strings.HasSuffix(tc.target, ".npmrc") && u.Fingerprint.Digest != "") {
				t.Fatalf("unqualified input: %+v", u)
			}
		})
	}
	u := adapterUnit(t, map[string]string{"go.mod": "module example.com/x\ngo 1.23\n", "vendor/modules.txt": "# a\n"}, "go:go.mod")
	if !hasAdapterInput(u, "vendor/modules.txt") {
		t.Fatalf("missing vendor metadata: %+v", u)
	}
}

func TestRequirementsShortEquals(t *testing.T) {
	files := map[string]string{"requirements.txt": "-r=base.txt\n-c=constraints.txt\n", "base.txt": "requests\n", "constraints.txt": "requests<3\n"}
	u := adapterUnit(t, files, "python:requirements.txt")
	if !hasAdapterInput(u, "base.txt") || !hasAdapterInput(u, "constraints.txt") {
		t.Fatalf("missing includes: %+v", u)
	}
}

func TestNodeNpmrcSafetyAndFingerprint(t *testing.T) {
	files := map[string]string{"app/package.json": `{}`, ".npmrc": "registry=https://example.org\n"}
	first := adapterUnit(t, files, "npm:app/package.json")
	files[".npmrc"] = "registry=https://other.example.org\n"
	second := adapterUnit(t, files, "npm:app/package.json")
	if first.Fingerprint.Digest == "" || second.Fingerprint.Digest == "" || first.Fingerprint.Digest == second.Fingerprint.Digest {
		t.Fatalf("safe config fingerprints: %+v %+v", first, second)
	}
	files[".npmrc"] = "userconfig=other\n"
	if u := adapterUnit(t, files, "npm:app/package.json"); u.Fingerprint.Digest != "" {
		t.Fatalf("unmodeled config complete: %+v", u)
	}
}
