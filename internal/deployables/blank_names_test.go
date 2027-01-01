package deployables

import (
	"strings"
	"testing"
)

// A definition without a usable name is not reported, and its neighbors stay.
func TestBlankNamesAreNotReported(t *testing.T) {
	for _, test := range []struct{ name, body, want string }{
		{"Chart.yaml", "apiVersion: v2\nname: NAME\nversion: 1.0.0\n", ""},
		{"compose.yaml", "services:\n  NAME:\n    image: a:1\n  api:\n    image: b:1\n", "api"},
		{"serverless.yaml", "service: NAME\nprovider:\n  name: aws\nfunctions:\n  a:\n    handler: b\n", ""},
		{"template.yaml", "AWSTemplateFormatVersion: '2010-09-09'\nResources:\n  NAME:\n    Type: AWS::S3::Bucket\n  Api:\n    Type: AWS::S3::Bucket\n", "Api"},
		{"deployment.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: NAME\n", ""},
		{"skaffold.yaml", "apiVersion: skaffold/v4beta1\nkind: Config\nbuild:\n  artifacts:\n  - image: NAME\n  - image: api\n", "api"},
	} {
		for _, name := range []string{`""`, `" "`, `"\t"`, `"\u0001"`, `"\u200b"`, "usable"} {
			definitions, _, err := parse(test.name, []byte(strings.Replace(test.body, "NAME", name, 1)))
			if err != nil {
				t.Errorf("%s with %s: %v", test.name, name, err)
			}
			found := false
			for _, d := range definitions {
				found = found || d.Name == "usable"
				if d.Name != "usable" && d.Name != test.want {
					t.Errorf("%s with %s: reported %q", test.name, name, d.Name)
				}
			}
			if want := map[bool]int{true: 1}[name == "usable"] + map[bool]int{true: 1}[test.want != ""]; len(definitions) != want || found != (name == "usable") {
				t.Errorf("%s with %s: %d definitions, want %d", test.name, name, len(definitions), want)
			}
		}
	}
}

// GitHub runs a workflow without a usable name, so it keeps the default one.
func TestBlankWorkflowNameUsesDefault(t *testing.T) {
	for name, want := range map[string]string{`""`: "workflow", `" "`: "workflow", `"\u0001"`: "workflow", "ci": "ci"} {
		definitions, _, err := parse(".github/workflows/a.yml", []byte("name: "+name+"\non: push\njobs:\n  a:\n    runs-on: b\n"))
		if err != nil || len(definitions) != 1 || definitions[0].Name != want {
			t.Errorf("%s: %+v, %v", name, definitions, err)
		}
	}
}
