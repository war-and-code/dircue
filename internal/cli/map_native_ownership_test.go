package cli

import (
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestMapBuildTargetsDoNotCompeteForProjectOwnership(t *testing.T) {
	root := stagedFixture(t, map[string]string{
		"go.mod":                      "module example.org/demo\n\ngo 1.22\n",
		"Makefile":                    "special:\n\techo hi\ntwo:\n\techo bye\n",
		"main.go":                     "package main\nfunc main() {}\n",
		"api/svc.proto":               "syntax = \"proto3\";\npackage demo;\nservice Greeter {\n rpc Hello(Req) returns (Res);\n}\n",
		"Dockerfile":                  "FROM scratch\nEXPOSE 3100\n",
		"compose.yaml":                "services:\n  demo:\n    build: .\n",
		".github/workflows/check.yml": "name: CI\non: push\njobs:\n  test:\n    steps:\n      - run: go test ./...\n        working-directory: .\n",
	})
	out, _, err := invoke("map", "--json", "--source", "directory", root)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := mapdoc.UnmarshalStrict([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	nodes := make(map[string]mapdoc.Node)
	for _, n := range doc.Nodes {
		nodes[n.ID] = n
	}
	targets := 0
	seen := map[string]int{}
	for _, e := range doc.Edges {
		from, to := nodes[e.From], nodes[e.To]
		switch e.Type {
		case mapdoc.EdgeContains:
			if from.Properties["project_kind"] == "build-directory" && to.Properties["project_kind"] == "make-target" {
				targets++
			}
		case mapdoc.EdgeBuilds, mapdoc.EdgeRuns:
			if to.Properties["ecosystem"] != "go" {
				t.Errorf("unexpected %s target %s", e.Type, to.Name)
			}
			seen[string(e.Type)+":"+from.Properties["provider"]]++
		case mapdoc.EdgeDeclares:
			if from.Properties["ecosystem"] != "go" || e.Coverage.Status != mapdoc.CoveragePartial {
				t.Errorf("wrong ownership for %s", to.Name)
			}
			seen["declares:"+to.Name]++
		}
	}
	if targets != 2 {
		t.Errorf("retained %d native targets, want 2", targets)
	}
	for _, rel := range []string{"builds:dockerfile", "builds:compose", "runs:compose", "builds:github-actions", "declares:demo", "declares:port:3100", "declares:demo.Greeter", "declares:demo.Greeter/Hello"} {
		if seen[rel] != 1 {
			t.Errorf("want one %s, got %d", rel, seen[rel])
		}
	}
}
