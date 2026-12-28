package resolution

import "testing"

func TestBunLockAndOrchestratorsQualify(t *testing.T) {
	for _, lock := range []string{"bun.lock", "bun.lockb"} {
		u := adapterUnit(t, map[string]string{"package.json": `{"packageManager":"bun@1.2.0"}`, lock: "contents", "nx.json": "{}"}, "bun:package.json")
		if !hasAdapterInput(u, lock) || !hasAdapterInput(u, "nx.json") || u.Coverage.LocalInputs != "partial" {
			t.Fatalf("%+v", u)
		}
	}
	for _, cfg := range []string{"rush.json", "lerna.json", "turbo.json", "nx.json", "project.json"} {
		u := adapterUnit(t, map[string]string{"package.json": "{}", cfg: "{}"}, "npm:package.json")
		if !hasAdapterInput(u, cfg) || u.Coverage.LocalInputs != "partial" {
			t.Fatalf("%s: %+v", cfg, u)
		}
	}
}

func TestBunWorkspaceMemberLockIsQualified(t *testing.T) {
	for _, lock := range []string{"bun.lock", "bun.lockb"} {
		files := map[string]string{
			"package.json":            `{"packageManager":"bun@1.2.0","workspaces":["packages/*"]}`,
			"packages/a/package.json": `{}`,
			"packages/a/" + lock:      "contents",
		}
		u := adapterUnit(t, files, "bun:package.json")
		found := false
		for _, reason := range u.ReasonCodes {
			found = found || reason == "nested_lock_ownership"
		}
		if !hasAdapterInput(u, "packages/a/"+lock) || !found {
			t.Fatalf("%s: %+v", lock, u)
		}
	}
}

func TestExplicitBunWinsOverCompetingPnpmWorkspace(t *testing.T) {
	files := map[string]string{
		"package.json":        `{"packageManager":"bun@1.2.0"}`,
		"bun.lock":            "contents",
		"pnpm-workspace.yaml": "packages:\n  - packages/*\n",
	}
	u := adapterUnit(t, files, "bun:package.json")
	if !hasAdapterInput(u, "bun.lock") || !hasAdapterInput(u, "pnpm-workspace.yaml") || u.Coverage.LocalMembership != "partial" || u.Coverage.LocalInputs != "partial" {
		t.Fatalf("%+v", u)
	}
}
