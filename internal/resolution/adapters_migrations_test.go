package resolution

import "testing"

func TestMigrationCandidatesRemainQualified(t *testing.T) {
	for _, tc := range []struct{ eco, config, input string }{{"flyway", "FLYWAY.conf", "db/migration/V1__init.sql"}, {"flyway", "flyway.conf", "db/migration/V1__init.sql"}, {"liquibase", "liquibase.properties", "db.changelog-master.yaml"}} {
		t.Run(tc.eco, func(t *testing.T) {
			if !AdapterManifest(tc.config) {
				t.Fatal("migration anchor missing from manifest accounting")
			}
			u := adapterUnit(t, map[string]string{tc.config: "", tc.input: "{}"}, tc.eco+":"+tc.config)
			if !hasAdapterInput(u, tc.input) || u.Coverage.LocalMembership != "partial" || u.Coverage.LocalInputs != "partial" {
				t.Fatalf("%+v", u)
			}
		})
	}
}
