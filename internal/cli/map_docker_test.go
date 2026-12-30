package cli

import (
	"maps"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestMapDockerActionReferences(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	root := stagedFixture(t, map[string]string{
		".github/workflows/build.yml": `name: Build
on: push
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: docker://alpine:3.18
      - uses: docker://busybox:latest
      - uses: docker://alpine` + digest + `
      - uses: docker://localhost/team/worker` + digest + `
      - uses: docker://user:CANARY_USER@registry.example:8443/team/app:v1` + digest + `?token=CANARY_QUERY#CANARY_FRAGMENT
      - uses: docker://token.dot/CANARY_SPLIT@registry.example/app` + digest + `
      - uses: docker://org/image:ghp_CANARY_TAG
`,
		"Dockerfile":    "FROM ghcr.io/team/base:v2" + digest + "\n",
		"compose.yaml":  "services:\n  app:\n    image: localhost:5000/app:stable" + digest + "\n",
		"skaffold.yaml": "apiVersion: skaffold/v4beta1\nkind: Config\nbuild:\n  artifacts:\n  - image: team/app:latest\n",
	})
	type ref struct{ provider, name, value, state string }
	want := map[ref]int{
		{"github-actions", "action", "actions/checkout@v4", "external"}:                                 1,
		{"github-actions", "action", "docker://alpine:3.18", "external"}:                                1,
		{"github-actions", "action", "docker://busybox:latest", "external"}:                             1,
		{"github-actions", "action", "docker://alpine" + digest, "external"}:                            1,
		{"github-actions", "action", "docker://localhost/team/worker" + digest, "external"}:             1,
		{"github-actions", "action", "docker://registry.example:8443/team/app:v1" + digest, "external"}: 1,
		{"github-actions", "action", "[value-withheld]", "withheld_value"}:                              2,
		{"dockerfile", "base_image_or_stage", "ghcr.io/team/base:v2" + digest, "external"}:              1,
		{"compose", "image", "localhost:5000/app:stable" + digest, "external"}:                          1,
		{"skaffold", "image", "team/app:latest", "declared"}:                                            1,
	}
	git := historyGit(t, root)
	git("add", ".")
	git("commit", "-qm", "fixture")
	for _, source := range []string{"directory", "git"} {
		t.Run(source, func(t *testing.T) {
			out, stderr, err := invoke("map", "--json", "--source", source, root)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out, "CANARY_") || strings.Contains(stderr, "CANARY_") {
				t.Fatal("Docker reference retained a credential marker")
			}
			doc, err := mapdoc.UnmarshalStrict([]byte(out))
			if err != nil {
				t.Fatal(err)
			}
			got := map[ref]int{}
			for _, node := range doc.Nodes {
				for _, fact := range node.Facts {
					if fact.Kind != "deployable_reference" {
						continue
					}
					switch fact.Name {
					case "action", "base_image_or_stage", "image":
						got[ref{node.Properties["provider"], fact.Name, fact.Value, fact.State}]++
					}
				}
			}
			if !maps.Equal(got, want) {
				t.Errorf("Docker references = %v, want %v", got, want)
			}
		})
	}
}
