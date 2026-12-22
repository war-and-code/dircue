package resolution

import "testing"

func TestInfrastructureInputs(t *testing.T) {
	for _, tc := range []struct{ eco, manifest, input string }{{"terraform", "a.tf", ".terraform.lock.hcl"}, {"helm", "Chart.yaml", "Chart.lock"}, {"dbt", "dbt_project.yml", "dependencies.yml"}} {
		t.Run(tc.eco, func(t *testing.T) {
			files := map[string]string{tc.manifest: "{}", tc.input: "{}"}
			if tc.eco == "terraform" {
				files["b.tf"] = "{}"
			}
			u := adapterUnit(t, files, tc.eco+":"+tc.manifest)
			if !hasAdapterInput(u, tc.input) || u.Coverage.LocalInputs != "partial" || u.Coverage.LocalMembership != "partial" {
				t.Fatalf("%+v", u)
			}
			if tc.eco == "terraform" && !hasAdapterInput(u, "b.tf") {
				t.Fatal("missing companion tf")
			}
		})
	}
}
