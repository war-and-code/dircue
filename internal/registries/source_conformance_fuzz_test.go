package registries

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// FuzzSourceConformance builds small valid and deliberately unsupported source
// forms around fixed synthetic secrets. The bytes choose grammar, not raw paths.
func FuzzSourceConformance(f *testing.F) {
	for _, seed := range [][]byte{{0, 0, 0, 0}, {1, 1, 1, 1}, {2, 2, 2, 2}, {3, 3, 3, 3}, {255, 17, 5, 19}} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, choices []byte) {
		if len(choices) > 1024 {
			t.Skip()
		}
		pick := func(i, n int) int {
			if len(choices) == 0 {
				return 0
			}
			return int(choices[i%len(choices)]) % n
		}
		const secretUser = "usercanary987"
		const secretPass = "passcanary987"
		const secretPath = "pathcanary987"
		const secretQuery = "querycanary987"
		const secretFragment = "fragmentcanary987"
		const secretEnv = "ENV_CANARY_987"
		const endpointURL = "https://" + secretUser + ":" + secretPass + "@packages.example/" + secretPath + "?x=" + secretQuery + "#" + secretFragment
		urls := []string{endpointURL, "https://${" + secretEnv + "}/" + secretPath, "https://bad host/" + secretPath}
		u := urls[pick(0, len(urls))]
		repo := []string{"repositories", "pluginRepositories"}[pick(1, 2)]
		entry := "repository"
		if repo == "pluginRepositories" {
			entry = "pluginRepository"
		}
		body := fmt.Sprintf("<%s><%s><id>test-repo</id><url>%s</url></%s></%s>", repo, entry, u, entry, repo)
		if pick(2, 2) == 1 {
			body = "<profiles><profile><id>test</id>" + body + "</profile></profiles>"
		}
		pom := "<project>" + body + "</project>"
		if pick(3, 4) == 0 {
			pom = strings.TrimSuffix(pom, "</project>")
		}
		wrapper := []string{"\"%s\"", "uri(\"%s\")"}[pick(4, 2)]
		value := fmt.Sprintf(wrapper, u)
		suffix := []string{"", " + suffix", " ?: compute()", "\n ?: compute()"}[pick(5, 4)]
		gradle := "repositories { maven { url = " + value + suffix + " } }"
		pipKey := []string{"--index-url", "--extra-index-url", "-i"}[pick(6, 3)]
		pip := pipKey + []string{" ", "="}[pick(7, 2)] + u + "\n"
		secrets := []string{secretUser, secretPass, secretPath, secretQuery, secretFragment, secretEnv}
		for _, input := range []struct{ name, data string }{{"pom.xml", pom}, {"build.gradle.kts", gradle}, {"requirements.txt", pip}, {"pip.conf", "[global]\nindex-url = " + u + "\n"}} {
			a, err := Parse(input.name, []byte(input.data))
			if err != nil {
				t.Fatal(err)
			}
			b, err := Parse(input.name, []byte(input.data))
			if err != nil || !reflect.DeepEqual(a, b) {
				t.Fatalf("unstable %s", input.name)
			}
			if len(a.Declarations) > MaxDeclarationsPerConfiguration || a.ObservedDeclarations != int64(len(a.Declarations))+a.OmittedDeclarations {
				t.Fatalf("invalid bounds %s", input.name)
			}
			raw, err := json.Marshal(a)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range secrets {
				if strings.Contains(string(raw), secret) {
					t.Fatalf("%s disclosed synthetic sentinel %s", input.name, secret)
				}
			}
		}
		// A selected root can include a non-candidate requirements file, whose own
		// reference may form a cycle. Reverse insertion tests inventory determinism.
		cycle := ""
		if pick(8, 2) == 1 {
			cycle = "-r ../requirements.txt\n"
		}
		inputs := []struct{ name, data string }{{"requirements.txt", "-r sub/extra.in\n"}, {"sub/extra.in", pip + cycle}}
		collect := func(reverse bool) *Report {
			c, err := New(Source{Mode: "directory"}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			for i := range inputs {
				j := i
				if reverse {
					j = len(inputs) - 1 - i
				}
				item := inputs[j]
				data := item.data
				candidate := Candidate{Path: item.name, Size: int64(len(data)), Read: func(context.Context, int64) ([]byte, int64, error) { return []byte(data), int64(len(data)), nil }}
				if err := c.AddSource(candidate); err != nil {
					t.Fatal(err)
				}
				if err := c.Add(candidate); err != nil {
					t.Fatal(err)
				}
			}
			r, err := c.Finish(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			return r
		}
		first, second := collect(false), collect(true)
		if !reflect.DeepEqual(first, second) {
			t.Fatal("include report depends on inventory order")
		}
		raw, err := json.Marshal(first)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range secrets {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("include disclosed synthetic sentinel %s", secret)
			}
		}
		if len(first.Configurations) != 2 || first.Coverage.ReadFiles != 2 {
			t.Fatalf("include not observed: %+v", first.Coverage)
		}
		if cycle != "" && first.Status != "partial" {
			t.Fatal("include cycle unqualified")
		}
	})
}

// TestSourceConformanceMatrix checks the expected evidence, so a parser that
// simply drops all inputs cannot satisfy the redaction and determinism checks.
func TestSourceConformanceMatrix(t *testing.T) {
	const url = "https://usr:passsentinel@repo.example/private-sentinel?token=querysentinel#fragmentsentinel"
	for _, tc := range []struct{ name, input, section string }{
		{"pom.xml", `<project><repositories><repository><id>repo</id><url>` + url + `</url></repository></repositories></project>`, "repositories"},
		{"pom.xml", `<project><pluginRepositories><pluginRepository><id>repo</id><url>` + url + `</url></pluginRepository></pluginRepositories></project>`, "pluginRepositories"},
		{"build.gradle", `repositories { maven { url = "` + url + `" } }`, "gradleRepositories"},
		{"settings.gradle.kts", `pluginManagement { repositories { maven { url = uri("` + url + `") } } }`, "gradleRepositories"},
		{"requirements.txt", "--index-url " + url + "\n", "pipIndex"},
		{"requirements-dev.txt", "--extra-index-url=" + url + "\n", "pipIndex"},
		{"pip.conf", "[install]\nindex-url = " + url + "\n", "pipIndex"},
	} {
		t.Run(tc.name+"/"+tc.section, func(t *testing.T) {
			c, err := Parse(tc.name, []byte(tc.input))
			if err != nil {
				t.Fatal(err)
			}
			if len(c.Declarations) != 1 || c.Declarations[0].Section != tc.section || c.Declarations[0].Endpoint == nil || c.Declarations[0].Endpoint.Origin != "https://repo.example" {
				t.Fatalf("missing or incorrect evidence: %+v", c)
			}
		})
	}
}

func TestSourceConformanceIncludeEdgeBudget(t *testing.T) {
	root := strings.Repeat("-r extra.in\n", 129)
	inputs := []struct{ name, data string }{{"requirements.txt", root}, {"extra.in", "--index-url https://repo.example/private\n"}}
	c, err := New(Source{Mode: "directory"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range inputs {
		data := input.data
		item := Candidate{Path: input.name, Size: int64(len(data)), Read: func(context.Context, int64) ([]byte, int64, error) { return []byte(data), int64(len(data)), nil }}
		if err := c.AddSource(item); err != nil {
			t.Fatal(err)
		}
		if err := c.Add(item); err != nil {
			t.Fatal(err)
		}
	}
	r, err := c.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "partial" || r.Coverage.ReadFiles != 2 {
		t.Fatalf("incorrect budget coverage: %+v", r.Coverage)
	}
	for _, cfg := range r.Configurations {
		if cfg.Path == "requirements.txt" {
			if cfg.Omissions["pip_include_limit"] != 1 || cfg.DeclarationCountComplete {
				t.Fatalf("include bound not qualified: %+v", cfg)
			}
			return
		}
	}
	t.Fatal("missing root")
}
