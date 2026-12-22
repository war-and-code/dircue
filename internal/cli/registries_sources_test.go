package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/registries"
)

func TestRegistrySourceTextWithholdsCredentials(t *testing.T) {
	inputs := map[string]string{
		"pom.xml":          `<project><repositories><repository><id>safe</id><url>https://user:password-secret@repo.example/path-secret?token=query-secret#fragment-secret</url></repository></repositories></project>`,
		"build.gradle":     `repositories { maven { url = uri("https://user:password-secret@repo.example/path-secret?token=query-secret#fragment-secret") } }`,
		"requirements.txt": "--index-url=https://user:password-secret@repo.example/path-secret?token=query-secret#fragment-secret\n",
	}
	for name, input := range inputs {
		cfg, err := registries.Parse(name, []byte(input))
		if err != nil {
			t.Fatal(err)
		}
		r := &registries.Report{Configurations: []registries.Configuration{cfg}}
		var text bytes.Buffer
		if err := writeRegistries(&text, r); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		for _, out := range []string{text.String(), string(raw)} {
			for _, secret := range []string{"password-secret", "path-secret", "query-secret", "fragment-secret"} {
				if strings.Contains(out, secret) {
					t.Fatalf("%s leaked %s: %s", name, secret, out)
				}
			}
		}
	}
}
