package cli

import (
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestMapWithholdsSensitiveDeployableInputs(t *testing.T) {
	root := stagedFixture(t, map[string]string{
		"main.tf":        "module \"app\" {\n  source = \"git::https://user:CANARY_USER@example.invalid/m.git?ref=v1&token=CANARY_QUERY\"\n}\n",
		"compose.yaml":   "services:\n  app:\n    build: https://user:CANARY_BUILD@example.invalid/app.git#main\n",
		".gitlab-ci.yml": "include:\n  - component: example.invalid/pkg@1\n    inputs:\n      key: CANARY_INPUT\nbuild:\n  script: make\n",
		"app/pom.xml":    `<project><groupId>g</groupId><artifactId>app</artifactId><packaging>war</packaging><version>ghp_CANARY_APP</version></project>`,
		"child/pom.xml":  `<project><parent><groupId>g</groupId><artifactId>base</artifactId><version>ghp_CANARY_PARENT</version></parent><artifactId>child</artifactId><packaging>ear</packaging></project>`,
		"custom/pom.xml": `<project><groupId>g</groupId><artifactId>demo</artifactId><version>1</version><properties><revision>ghp_CANARY_REV</revision></properties><packaging>war</packaging><build><finalName>demo-${revision}</finalName></build></project>`,
		"bad.tf":         "module \"bad\" {\n  source = \"https://eyJhbGci.eyJzdWI.CANARY_JWT?x=1@example.invalid/repo.git\"\n}\n",
		"skaffold.yaml":  "apiVersion: skaffold/v4beta1\nkind: Config\nbuild:\n  artifacts:\n  - image: https://user:CANARY_IMG@reg.example.com/app:1.0?token=CANARY_QUERY\n    context: https://token.dot/CANARY_PART@github.com/org/repo.git#main\n",
		"pyproject.toml": "[project]\nname='app'\ndependencies=[\"requests==1; python_version == 'ghp_CANARY_MARKER'\"]\n",
		"ok/pom.xml":     `<project><groupId>g</groupId><artifactId>ordinary</artifactId><packaging>war</packaging><version>1.2</version></project>`,
	})
	git := historyGit(t, root)
	git("add", ".")
	git("commit", "-qm", "fixture")
	for _, mode := range []string{"directory", "git"} {
		for _, units := range []string{"false", "true"} {
			t.Run(mode+"/units="+units, func(t *testing.T) {
				out, stderr, err := invoke("map", "--json", "--source", mode, "--resolution-units="+units, root)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(out, "CANARY_") || strings.Contains(stderr, "CANARY_") {
					t.Error("sensitive value retained")
				}
				if _, err := mapdoc.UnmarshalStrict([]byte(out)); err != nil {
					t.Fatal(err)
				}
				for _, want := range []string{"git::https://example.invalid/m.git?ref=v1", "https://example.invalid/app.git#main", "inputs:[value-withheld]", "[value-withheld].war", "[value-withheld].ear", "ordinary-1.2.war", "https://reg.example.com/app:1.0"} {
					if !strings.Contains(out, want) {
						t.Errorf("missing %q", want)
					}
				}
			})
		}
	}
}
