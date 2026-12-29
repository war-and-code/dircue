package resolution

import (
	"reflect"
	"testing"
)

func TestComposerLiteralPathInputs(t *testing.T) {
	files := map[string]string{"app/composer.json": `{"name":"example/app","repositories":[{"type":"path","url":"../lib"}]}`, "app/composer.lock": `{"packages":[]}`, "lib/composer.json": `{"name":"example/lib"}`}
	u := adapterUnit(t, files, "composer:app/composer.json")
	if u.AdapterVersion != "composer-local-inputs-v1" || u.Fingerprint.Status != "complete" || !hasAdapterInput(u, "app/composer.lock") || !hasAdapterInput(u, "lib/composer.json") || len(u.Relationships) != 1 || u.Relationships[0].Kind != "composer-path-repository" {
		t.Fatalf("%+v", u)
	}
	before := u.Fingerprint.Digest
	files["lib/composer.json"] = `{"name":"example/lib","version":"1.0"}`
	if got := adapterUnit(t, files, u.ID).Fingerprint.Digest; before == got || got == "" {
		t.Fatal("path manifest omitted from digest")
	}
}
func TestComposerUncertainInputs(t *testing.T) {
	for _, body := range []string{`{"repositories":[{"type":"path","url":"../packages/*"}]}`, `{"scripts":{"post-install-cmd":"x"}}`, `{"type":"composer-plugin"}`, `{"repositories":[{"type":"path","url":"../missing"}]}`, `{"repositories":"bad"}`, `{`} {
		u := adapterUnit(t, map[string]string{"app/composer.json": body}, "composer:app/composer.json")
		if u.Fingerprint.Status != "partial" {
			t.Fatalf("%s: %+v", body, u)
		}
	}
}
func TestComposerDeterministicInputOrder(t *testing.T) {
	files := adapterFiles(map[string]string{"composer.json": `{"repositories":{"b":{"type":"path","url":"b"},"a":{"type":"path","url":"a"}}}`, "a/composer.json": "{}", "b/composer.json": "{}"})
	a, _ := Adapters(files, nil)
	for i, j := 0, len(files)-1; i < j; i, j = i+1, j-1 {
		files[i], files[j] = files[j], files[i]
	}
	b, _ := Adapters(files, nil)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("nondeterministic: %+v / %+v", a, b)
	}
}

func TestComposerIgnoresDependencyRepositories(t *testing.T) {
	files := map[string]string{
		"composer.json":       `{"repositories":[{"type":"path","url":"lib"}]}`,
		"lib/composer.json":   `{"repositories":[{"type":"path","url":"../other"}]}`,
		"other/composer.json": `{}`,
	}
	u := adapterUnit(t, files, "composer:composer.json")
	if !hasAdapterInput(u, "lib/composer.json") || hasAdapterInput(u, "other/composer.json") || len(u.Relationships) != 1 {
		t.Fatalf("dependency repositories should not be loaded: %+v", u)
	}
}
