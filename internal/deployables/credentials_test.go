package deployables

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCleanSource(t *testing.T) {
	for _, value := range []string{
		"", ".", "./app", "../modules/x", "services/api", "packages/@scope/app", "vendor/lib@1.2.0", "@stable", "alias:stable",
		"hashicorp/consul/aws", "app.terraform.io/org/mod/aws", "github.com/org/repo//sub", "github.com/org/repo?ref=v1.2.0",
		"https://charts.example.test/stable", "https://charts.example.test:8443/stable/", "http://localhost:8080/charts", "http://[::1]:8080/charts",
		"https://example.test/pkg@1.0.0/x.zip", "https://example.test/a%20b/x.zip", "HTTPS://Example.test/X", "oci://registry.example.test/charts",
		"file://../common", "file:///srv/charts", "s3://bucket/key.zip", "git::https://example.test/x.git//sub?ref=v1.2.0",
		"https://github.com/org/repo.git#main:docker", "https://${var.host}/x.zip", "https://{{ host }}/x", "${var.source}",
		"C:\\work\\app", "github.com:org/repo.git",
	} {
		if got, ok := cleanSource(value, revisionMark(value)); got != value || !ok {
			t.Errorf("changed %q to %q (%v)", value, got, ok)
		}
	}
	for value, want := range map[string]string{
		"https://oauth2:SECRET@example.test/x.git":                                 "https://example.test/x.git",
		"https://SECRET@example.test/x.git":                                        "https://example.test/x.git",
		"HTTPS://user:SECRET@example.test:8443/x":                                  "HTTPS://example.test:8443/x",
		"https://user:SEC@RET@example.test/x":                                      "https://example.test/x",
		"https://user%3ASECRET@example.test/x":                                     "https://example.test/x",
		"https://%gg:SECRET@example.test/x":                                        "https://example.test/x",
		"https://user:SECRET@example.test/x@sha256:0123":                           "https://example.test/x@sha256:0123",
		"//user:SECRET@example.test/x":                                             "//example.test/x",
		"https://example.test/x.tgz?token=SECRET":                                  "https://example.test/x.tgz",
		"https://example.test/x.tgz?ref=v1&token=SECRET#access_token=SECRET":       "https://example.test/x.tgz?ref=v1",
		"https://example.test/x.git#SECRET":                                        "https://example.test/x.git", // Terraform has no revision here.
		"https://example.test/x.tgz?ref=ghp_SECRET":                                "https://example.test/x.tgz",
		"git::https://oauth2:SECRET@example.test/x.git//sub?ref=v1":                "git::https://example.test/x.git//sub?ref=v1",
		"git::ssh://git:SECRET@example.test/x.git":                                 "git::ssh://example.test/x.git",
		"s3::https://s3.example.test/b/m.zip?aws_access_key_secret=SECRET":         "s3::https://s3.example.test/b/m.zip",
		"b.s3.example.test/m.zip?aws_access_key_id=A&aws_access_key_secret=SECRET": "b.s3.example.test/m.zip",
		"github.com/org/repo?ref=v1&sshkey=SECRET":                                 "github.com/org/repo?ref=v1",
		"git@github.com:org/repo.git":                                              "github.com:org/repo.git",
		"git::git@github.com:org/repo.git?ref=v1&sshkey=SECRET":                    "git::github.com:org/repo.git?ref=v1",
		"oauth2:SECRET@example.test:org/repo.git":                                  "example.test:org/repo.git",
		"SECRET@github.com/org/repo":                                               "github.com/org/repo",
		"https://${var.user}:${var.token}@example.test/x":                          "https://example.test/x",
		"https://user:SECRET@${var.host}/x":                                        "https://${var.host}/x",
	} {
		if got, ok := cleanSource(value, "?ref="); got != want || !ok {
			t.Errorf("%q: got %q (%v), want %q", value, got, ok, want)
		}
	}
	// The credential's extent is unclear in these.
	for _, value := range []string{
		"https://user:SEC/RET@example.test/x", "https://user:1/SECRET@example.test/x", "https://user:1?SECRET@example.test/x", "https://user/SECRET@example.test/x",
		"https://user:SECRET\\@example.test/x", "https://user:SECRET%40example.test/x", "https:/user:SECRET@example.test/x", "https:user:SECRET@example.test/x",
		"https://example.test/https://user:SECRET@other.test/x", "user:SECRET@example.test/x", "https:///x", "x y://user:SECRET@example.test/x",
		"ht\ntps:/\n/user:SECRET@example.test/x", "https://" + strings.Repeat("a", 300) + "/x",
	} {
		if got, ok := cleanSource(value, "?ref="); got != withheldText || ok {
			t.Errorf("%q: got %q (%v)", value, got, ok)
		}
	}
}

func TestDefinitionsWithholdCredentials(t *testing.T) {
	const url = "https://oauth2:SECRET@example.test/x.git"
	for _, tc := range []struct {
		name, file, content string
		want                []string // kind, value and qualification
	}{
		{"terraform", "main.tf", "module \"m\" {\n  source = \"git::" + url + "?ref=v1\"\n}\n", []string{"module_source git::https://example.test/x.git?ref=v1 external"}},
		{"terraform_clean", "main.tf", "module \"m\" {\n  source = \"hashicorp/consul/aws\"\n}\n", []string{"module_source hashicorp/consul/aws external"}},
		{"terraform_unclear", "main.tf", "module \"m\" {\n  source = \"https://user:SEC/RET@example.test/x\"\n}\n", []string{"module_source [value-withheld] withheld_value"}},
		{"helm", "Chart.yaml", "apiVersion: v2\nname: c\nversion: password=SECRET\nappVersion: ghp_SECRET\ndependencies:\n- name: d\n  version: token=SECRET\n  repository: " + url + "\n",
			[]string{"chart_dependency name:d external", "chart_dependency repository:https://example.test/x.git external", "chart_dependency version:[value-withheld] withheld_value"}},
		{"helm_clean", "Chart.yaml", "apiVersion: v2\nname: c\nversion: 1.0.0\ndependencies:\n- name: d\n  version: ^1.2.0\n  repository: \"@stable\"\n- name: e\n  repository: file://../e\n",
			[]string{"chart_dependency name:d external", "chart_dependency name:e external", "chart_dependency repository:@stable external", "chart_dependency repository:file://../e external", "chart_dependency version:^1.2.0 external"}},
		{"compose", "compose.yaml", "services:\n  a:\n    build: " + url + "#main\n  b:\n    build:\n      context: oauth2:SECRET@example.test:org/x.git\n  c:\n    build: ./c\n",
			[]string{"build_context https://example.test/x.git#main external", "build_context example.test:org/x.git external", "build_context ./c local"}},
		{"gitlab", ".gitlab-ci.yml", "include:\n- remote: " + url + "\n- remote: https://example.test/ci.yml\n- component: example.test/a/b@1.0\n  inputs:\n    token: SECRET\n- " + url + "\n- local: /ci/a.yml\n",
			[]string{"include component:example.test/a/b@1.0 external", "include https://example.test/x.git external", "include inputs:[value-withheld] withheld_value", "include local:/ci/a.yml local", "include remote:https://example.test/ci.yml external", "include remote:https://example.test/x.git external"}},
		{"github", ".github/workflows/a.yml", "name: Clone " + url + "\non: push\njobs:\n  a:\n    steps:\n    - uses: docker/build-push-action@v6\n      with:\n        context: " + url + "\n",
			[]string{"action docker/build-push-action@v6 external", "build_context https://example.test/x.git external"}},
		{"skaffold", "skaffold.yaml", "apiVersion: skaffold/v4beta1\nkind: Config\nbuild:\n  artifacts:\n  - image: a\n    context: " + url + "\n", []string{"image a declared", "build_context https://example.test/x.git external"}},
		{"skaffold_local", "skaffold.yaml", "apiVersion: skaffold/v4beta1\nkind: Config\nbuild:\n  artifacts:\n  - image: a\n    context: services/a\n", []string{"build_context services/a local"}},
		{"sam", "template.yaml", "AWSTemplateFormatVersion: \"2010-09-09\"\nResources:\n  A:\n    Type: AWS::Serverless::Function\n    Properties:\n      CodeUri: s3://bucket/a.zip?token=SECRET\n  B:\n    Type: AWS::Serverless::Function\n    Properties:\n      CodeUri: src/b\n", []string{"code_uri s3://bucket/a.zip external", "code_uri src/b local"}},
		{"kubernetes", "job.yaml", "apiVersion: batch/v1\nkind: Job\nmetadata:\n  name: a\nspec:\n  template:\n    spec:\n      containers:\n      - name: a\n        image: repo/a:1@sha256:" + strings.Repeat("0", 64) + "\n",
			[]string{"image repo/a:1@sha256:" + strings.Repeat("0", 64) + " external"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defs, _, err := parse(tc.file, []byte(tc.content))
			if err != nil || len(defs) == 0 {
				t.Fatalf("got %d definitions: %v", len(defs), err)
			}
			data, err := json.Marshal(defs)
			if err != nil {
				t.Fatal(err)
			}
			for _, text := range []string{"SECRET", "SEC/", "oauth2"} {
				if strings.Contains(string(data), text) {
					t.Errorf("%q retained: %s", text, data)
				}
			}
			got := map[string]bool{}
			for _, d := range defs {
				for _, r := range d.References {
					got[r.Kind+" "+r.Value+" "+r.Qualification] = true
				}
			}
			for _, want := range tc.want {
				if !got[want] {
					t.Errorf("missing %q in %v", want, got)
				}
			}
		})
	}
}

func revisionMark(value string) string {
	if strings.Contains(value, "#") {
		return "#"
	}
	return "?ref="
}

func TestRevisionBelongsToItsSource(t *testing.T) {
	const value = "https://example.test/x.git?ref=v1#main"
	for mark, want := range map[string]string{"": "https://example.test/x.git", "?ref=": "https://example.test/x.git?ref=v1", "#": "https://example.test/x.git#main"} {
		if got, ok := cleanSource(value, mark); got != want || !ok {
			t.Errorf("%q: got %q (%v)", mark, got, ok)
		}
	}
}

func FuzzCleanSource(f *testing.F) {
	for _, seed := range []string{"x", "git::", "#f", "?ref=v1", ":8443", "\\", "//", "%40", "${v}"} {
		f.Add(seed, seed)
	}
	f.Fuzz(func(t *testing.T, before, after string) {
		// Text next to a complete userinfo must not bring it back.
		value := before + "https://user:SECRET@example.test/" + after
		for _, mark := range []string{"", "?ref=", "#"} {
			got, ok := cleanSource(value, mark)
			if strings.Contains(got, "SECRET") && !strings.Contains(before+after, "SECRET") {
				t.Fatalf("%q kept %q", value, got)
			}
			if again, _ := cleanSource(got, mark); ok && again != got {
				t.Fatalf("%q is not stable: %q then %q", value, got, again)
			}
		}
	})
}

func TestSecondarySourceEvidence(t *testing.T) {
	defs, _, err := parse("skaffold.yaml", []byte("apiVersion: skaffold/v4beta1\nkind: Config\nbuild:\n  artifacts:\n  - image: demo\n    context: https://example.test/m?token=CANARY_CONTEXT\n"))
	if err != nil || len(defs) != 1 {
		t.Fatalf("Skaffold fixture: %v", err)
	}
	data, err := json.Marshal(defs)
	if err != nil || strings.Contains(string(data), "CANARY_") {
		t.Error("Skaffold definition retained query credentials")
	}
	refs := parseHelmValuesRefs([]byte("image:\n  repository: https://user:CANARY_USER@example.test/path?token=CANARY_QUERY\n  tag: v1\nother:\n  repository: org/project\n  tag: ghp_CANARY_TAG\n"))
	if len(refs) != 2 || refs[0].Value != "https://example.test/path:v1" || refs[0].Evidence.Value != "https://example.test/path" || refs[1].Qualification != withheldState || refs[1].Value != withheldText {
		t.Fatal("Helm enrichment skipped source or tag screening")
	}
}

func TestMavenArchiveNameBounds(t *testing.T) {
	props := map[string]string{"version": "${revision}", "revision": "ghp_CANARY", "long": strings.Repeat("a", DefaultStringBytes)}
	for _, name := range []string{"app-${version}", "${long}x", "x${long}", "${long}${long}"} {
		if expandArchiveName(name, props) != withheldText {
			t.Fatal("retained sensitive or oversized archive name")
		}
	}
	if len(expandArchiveName("${long}", props)) != DefaultStringBytes {
		t.Fatal("discarded a value at the bound")
	}
}

func TestArchiveNamesWithholdSensitiveVersions(t *testing.T) {
	for _, tc := range []struct{ kind, body, want, coverage string }{
		{"war", "<version>ghp_CANARY_APP</version>", "[value-withheld].war", "qualified"},
		{"ear", "<parent><version>ghp_CANARY_PARENT</version></parent>", "[value-withheld].ear", "qualified"},
		{"war", "<properties><revision>ghp_CANARY_REV</revision></properties><build><finalName>app-${revision}</finalName></build>", "[value-withheld].war", "qualified"},
		{"war", "<version>1.0</version>", "sk-normal-1.0.war", "complete"},
	} {
		body := "<project><artifactId>sk-normal</artifactId><packaging>" + tc.kind + "</packaging>" + tc.body + "</project>"
		r := observeOne(t, "pom.xml", body)
		data, err := json.Marshal(r)
		if err != nil || strings.Contains(string(data), "CANARY_") {
			t.Fatal("archive evidence retained sensitive text or failed to serialize")
		}
		if len(r.Definitions) != 1 || r.Definitions[0].Name != tc.want || r.Definitions[0].Coverage != tc.coverage {
			t.Errorf("expected %s (%s)", tc.want, tc.coverage)
		}
	}
}

func TestMakefileRemoteSourcesAreNotLocalBuilds(t *testing.T) {
	for _, args := range []string{
		"-f Dockerfile https://user:CANARY@example.test/repo",
		"-f Dockerfile git@example.test:org/repo",
		"-f https://example.test/Dockerfile .",
	} {
		if r := observeOne(t, "Makefile", "image:\n\tdocker build "+args+"\n"); len(r.BuildContexts) != 0 {
			t.Fatal("remote source entered local context resolution")
		}
	}
}

func TestAmbiguousSourceCredentials(t *testing.T) {
	for _, raw := range []string{
		"git::https://ghp_CANARYA.dot/part@github.com/org/repo.git?ref=main",
		"https://eyJhbGci.eyJzdWI.CANARYC?x=1@github.com/org/repo.git",
		"https://user.dot#part@github.com/org/repo.git",
		"https://token.dot/CANARYG@github.com/org/repo.git#main",
		"https://other.dot/CANARY@host.test:8443",
		"https://ghp_CANARY.example/path",
		"https://token.dot/CANARY_BARE@localhost/path",
		"https://token.dot/CANARY_IP@192.0.2.1/path",
		"https://token.dot/CANARY_IPV@[2001:db8::1]/path",
	} {
		for _, mark := range []string{"?ref=", "#", ""} {
			if got, ok := cleanSource(raw, mark); ok || got != withheldText {
				t.Error("ambiguous credential retained")
			}
		}
	}
}

func TestEmbeddedSourceCredentials(t *testing.T) {
	const raw = "https://user:CANARY_USER@reg.example.com/app:1.0?token=CANARY_QUERY#CANARY_FRAGMENT"
	for _, tc := range []struct{ file, body string }{
		{"compose.yaml", "services:\n  app:\n    image: " + raw + "\n"},
		{"pod.yaml", "apiVersion: v1\nkind: Pod\nmetadata:\n  name: app\nspec:\n  containers:\n  - name: demo\n    image: " + raw + "\n"},
		{"skaffold.yaml", "apiVersion: skaffold/v4beta1\nkind: Config\nbuild:\n  artifacts:\n  - image: " + raw + "\n"},
		{".github/workflows/build.yml", "name: Use " + raw + "\non: push\njobs:\n  test:\n    steps:\n      - uses: docker://user:CANARY_USER@reg.example.com/app:1.0#CANARY_FRAGMENT\n"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			r := observeOne(t, tc.file, tc.body)
			data, err := json.Marshal(r)
			if err != nil || strings.Contains(string(data), "CANARY_") || !strings.Contains(string(data), "reg.example.com/app:1.0") {
				t.Error("expected a sanitized reference and evidence")
			}
		})
	}
}

func TestSourceScreenBounds(t *testing.T) {
	// Truncating before the @ hides the information needed to recognize
	// split userinfo. The retained prefix must not become a source.
	raw := "https://token.dot/CANARY_" + strings.Repeat("x", DefaultStringBytes) + "@example.test/repo"
	defs, _, err := parse("compose.yaml", []byte("services:\n  app:\n    build: "+raw+"\n    image: "+raw+"\n"))
	if err != nil || len(defs) != 1 || len(defs[0].References) != 2 {
		t.Fatalf("Compose fixture: %v", err)
	}
	for _, r := range defs[0].References {
		if r.Qualification != withheldState || r.Value != withheldText || r.Evidence.Value != withheldText {
			t.Error("oversized URL retained as a partial source")
		}
	}
	// Replacing short malformed URLs with a placeholder can grow a name.
	if got := scrubURLs(strings.Repeat("a://? ", DefaultStringBytes/6)); len(got) > DefaultStringBytes {
		t.Error("screening expanded a value beyond the string budget")
	}
}

func TestDockerActionTagsAndDigests(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	for _, image := range []string{
		"alpine:3.18", "busybox:latest", "alpine" + digest, "alpine:3.18" + digest,
		"registry.example:8443/acme/a" + digest, "localhost/acme/a" + digest,
	} {
		want := "docker://" + image
		for _, input := range []string{want, "docker://user:CANARY_USER@" + image + "?token=CANARY_QUERY#CANARY_FRAGMENT"} {
			if got := scrubURLs(input); got != want {
				t.Errorf("could not retain sanitized Docker action %q", want)
			}
		}
	}
	for _, input := range []string{"docker://alpine@sha256:abc123", "docker://nginx:1.27@sha256:invalid", "docker://org/worker@sha384:00", "docker://host.test/image@sha512:abc"} {
		if got := scrubURLs(input); got != withheldText {
			t.Errorf("malformed digest became %q", got)
		}
	}
	for _, input := range []string{"docker://token.dot/CANARY@host.test/image" + digest, "docker://alpine:ghp_CANARY", "docker://ghcr.io/acme/app:ghp_CANARY" + digest, "docker://acme/app:ghp_CANARY", "docker://user:CANARY?x=1@host/image"} {
		if got := scrubURLs(input); strings.Contains(got, "CANARY") {
			t.Error("Docker action retained credential marker")
		}
	}
}

func TestHelmRepositoryDigest(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	refs := parseHelmValuesRefs([]byte("image:\n  repository: nginx\n  tag: stable" + digest + "\n"))
	if len(refs) != 1 || refs[0].Value != "nginx:stable"+digest || refs[0].Evidence.Value != "nginx" {
		t.Fatalf("tag with digest: %+v", refs)
	}
	for _, tc := range []struct{ repo, want string }{
		{"nginx" + digest, "nginx" + digest},
		{"registry.test:5000/team/nginx:v1" + digest, "registry.test:5000/team/nginx:v1" + digest},
		{"nginx" + digest + "?redirect=https://example.test", "nginx" + digest},
		{"nginx@sha256:abcd", withheldText},
		{"token.dot/CANARY@registry.test/nginx" + digest, withheldText},
	} {
		refs := parseHelmValuesRefs([]byte("image:\n  repository: " + tc.repo + "\n  tag: stable\n"))
		if len(refs) != 1 || refs[0].Value != tc.want || refs[0].Evidence.Value != tc.want || (refs[0].Qualification == withheldState) != (tc.want == withheldText) {
			t.Errorf("repository %q: %+v", tc.repo, refs)
		}
	}
}

func TestHelmInvalidImageTagsWithheld(t *testing.T) {
	for _, tag := range []string{"https://user:CANARY@example.org/token", strings.Repeat("x", DefaultStringBytes) + "@host", "bad tag"} {
		refs := parseHelmValuesRefs([]byte("image:\n  repository: team/nginx\n  tag: " + tag + "\n"))
		if len(refs) != 1 || refs[0].Value != withheldText || refs[0].Qualification != withheldState || refs[0].Evidence.Value != "team/nginx" {
			t.Error("invalid Helm tag was retained or lost its qualification")
		}
	}
}

func TestImageCredentials(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, image := range []string{"u:CANARY@reg.example.com/app:1", "u:CANARY@localhost:5000/app", "u:CANARY@h/app@" + digest} {
		if got := scrubText(image); got != withheldText {
			t.Errorf("%s: got %q", image, got)
		}
	}
	for _, image := range []string{"alpine", "alpine:3.18@" + digest, "reg.example.com:5000/a/b:1.2@" + digest, "${BASE}:${TAG}@${DIGEST}", "alpine:3@sha256:abc", "{{ .image }}:{{ .tag }}@{{ .digest }}", "actions/checkout@v4"} {
		if got := scrubText(image); got != image {
			t.Errorf("%s: got %q", image, got)
		}
	}
}
