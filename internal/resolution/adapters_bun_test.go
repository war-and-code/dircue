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
