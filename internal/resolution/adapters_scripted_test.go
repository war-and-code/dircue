package resolution

import "testing"

func TestScriptedPackageInputsRemainQualified(t *testing.T) {
	for _, tc := range []struct{ eco, manifest, aux, body string }{
		{"swift", "Package.swift", "Package.resolved", `import PackageDescription`},
		{"mix", "mix.exs", "mix.lock", `defmodule X do end`},
		{"sbt", "build.sbt", "project/build.properties", `name := "example"`},
	} {
		t.Run(tc.eco, func(t *testing.T) {
			files := map[string]string{tc.manifest: tc.body, tc.aux: "input"}
			u := adapterUnit(t, files, tc.eco+":"+tc.manifest)
			if !hasAdapterInput(u, tc.aux) || u.Coverage.LocalInputs != "partial" || u.Coverage.LocalMembership != "partial" || u.Fingerprint.Status != "partial" {
				t.Fatalf("%+v", u)
			}
		})
	}
}

func TestScriptedLiteralPathReferences(t *testing.T) {
	for _, tc := range []struct{ eco, root, line, target string }{{"swift", "app/Package.swift", `.package(path: "../lib"),`, "lib/Package.swift"}, {"mix", "app/mix.exs", `{:lib, path: "../lib"},`, "lib/mix.exs"}, {"sbt", "app/build.sbt", `lazy val lib = RootProject(file("../lib"))`, "lib/build.sbt"}} {
		t.Run(tc.eco, func(t *testing.T) {
			u := adapterUnit(t, map[string]string{tc.root: tc.line, tc.target: ""}, tc.eco+":"+tc.root)
			if !hasAdapterInput(u, tc.target) || len(u.Relationships) != 1 || u.Coverage.LocalInputs != "partial" {
				t.Fatalf("%+v", u)
			}
			u = adapterUnit(t, map[string]string{tc.root: "/*\n" + tc.line + "\n*/", tc.target: ""}, tc.eco+":"+tc.root)
			if hasAdapterInput(u, tc.target) {
				t.Fatalf("comment inferred: %+v", u)
			}
		})
	}
}

func TestMixSingleQuotedHeredocDoesNotDeclareDependency(t *testing.T) {
	body := "text = '''\n{:lib, path: \"../lib\"},\n'''\n"
	u := adapterUnit(t, map[string]string{"app/mix.exs": body, "lib/mix.exs": ""}, "mix:app/mix.exs")
	if hasAdapterInput(u, "lib/mix.exs") || len(u.Relationships) != 0 {
		t.Fatalf("heredoc inferred as dependency: %+v", u)
	}
}

func TestSbtMetaBuildIsNotStandalone(t *testing.T) {
	files := map[string]string{"build.sbt": "name := \"app\"\n", "project/build.sbt": "name := \"meta\"\n"}
	units, _ := Adapters(adapterFiles(files), nil)
	if len(units) != 1 || units[0].ID != "sbt:build.sbt" || !hasAdapterInput(units[0], "project/build.sbt") {
		t.Fatalf("expected exactly one sbt owner with its meta-build: %+v", units)
	}
}
