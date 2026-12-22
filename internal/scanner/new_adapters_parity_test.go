package scanner

import (
	"reflect"
	"testing"
)

func TestAdditionalAdaptersGitDirectoryParity(t *testing.T) {
	files := map[string]string{"swift/Package.swift": "// swift-tools-version: 5.9", "swift/Package.resolved": "{}", "mix/mix.exs": "defmodule X do end", "mix/mix.lock": "%{}", "sbt/build.sbt": `name := "app"`, "sbt/project/build.properties": "sbt.version=1.9", "tf/main.tf": "terraform {}", "tf/.terraform.lock.hcl": "", "helm/Chart.yaml": "name: example", "helm/Chart.lock": "", "dbt/dbt_project.yml": "name: example", "dbt/dependencies.yml": "packages: []", "js/package.json": `{"packageManager":"bun@1.1.0"}`, "js/bun.lock": "{}"}
	root, _, _ := gitFixture(t, files)
	var reports [2]interface{}
	for i, source := range []string{"git", "directory"} {
		r, err := Scan(t.Context(), root, Options{Source: source, ResolutionUnits: true})
		if err != nil {
			t.Fatal(err)
		}
		if r.ResolutionUnits == nil || len(r.ResolutionUnits.Units) != 7 {
			t.Fatalf("%s: %+v", source, r.ResolutionUnits)
		}
		reports[i] = r.ResolutionUnits.Units
	}
	if !reflect.DeepEqual(reports[0], reports[1]) {
		t.Fatalf("source mismatch")
	}
}
