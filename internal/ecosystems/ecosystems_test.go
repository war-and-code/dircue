package ecosystems

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestCatalogEntries(t *testing.T) {
	ids := map[string]bool{}
	code := regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	for _, m := range Managers {
		if ids[m.ID] || !code.MatchString(m.ID) || m.Name == "" || len(m.Languages) == 0 || len(m.Manifests) == 0 {
			t.Errorf("incomplete or duplicate entry %q", m.ID)
		}
		ids[m.ID] = true
		if !slices.Contains([]Support{Default, OptIn, None, Unknown}, m.Support) {
			t.Errorf("%s: support %q", m.ID, m.Support)
		}
		expected := slices.ContainsFunc(m.Locks, func(l Lock) bool { return l.Expected && !l.Partial })
		if expected != (m.Support != None) {
			t.Errorf("%s: lockfile support %q disagrees with its locks", m.ID, m.Support)
		}
		if m.Dedicated {
			continue
		}
		if m.Ecosystem != m.ID {
			t.Errorf("%s: a shared entry names its own ecosystem", m.ID)
		}
		if m.Format == "" || len(m.Keys) == 0 && m.Declares == nil && m.Declared == nil && m.ID != "terragrunt" {
			t.Errorf("%s: no way to read declared dependencies", m.ID)
		}
		for _, other := range m.Unless {
			if ByID(other) == nil {
				t.Errorf("%s: unknown manager %s", m.ID, other)
			}
		}
		for _, name := range m.Manifests {
			name = strings.ReplaceAll(name, "*", "x")
			if got := Find("dir/" + name); len(got) != 1 || got[0].Manager.ID != m.ID || got[0].Role != Manifest {
				t.Errorf("%s: %s is ambiguous: %+v", m.ID, name, got)
			}
			if LooksLikeLock(name) {
				t.Errorf("%s: %s looks like a lockfile", m.ID, name)
			}
		}
	}
}

func TestMatchPathUsesWholeSegments(t *testing.T) {
	for _, test := range []struct {
		pattern, name string
		want          bool
	}{
		{"Packages/manifest.json", "Packages/manifest.json", true}, {"Packages/manifest.json", "game/Packages/manifest.json", true},
		{"Packages/manifest.json", "MyPackages/manifest.json", false}, {"Packages/manifest.json", "manifest.json", false},
		{"*.opam", "a/x.opam", true}, {"*.opam", "a/.opam", false}, {"Manifest-v*.toml", "Manifest-v1.11.toml", true}, {"Manifest-v*.toml", "Manifest-v.toml", false},
		{"Manifest-v#.#.toml", "a/Manifest-v1.11.toml", true}, {"Manifest-v#.#.toml", "Manifest-v1.toml", false}, {"Manifest-v#.#.toml", "Manifest-v1.x.toml", false},
		{"Manifest-v#.#.toml", "Manifest-v1.2.3.toml", false}, {"Manifest-v#.#.toml", "Manifest-vendor.toml", false}, {"Manifest-v#.#.toml", "Manifest-v.2.toml", false},
	} {
		if got := MatchPath(test.pattern, test.name); got != test.want {
			t.Errorf("%s against %s: %t", test.pattern, test.name, got)
		}
	}
}

func TestLooksLikeLock(t *testing.T) {
	for name, want := range map[string]bool{
		"a/other.lock": true, "tool-lock.json": true, "Tool.Lock": true, "x.lock.yaml": true, "x-lock.toml": true, "x-lock.json5": true, "deps.lockfile": true, "lockfile": true,
		"lock": false, ".lock": false, "-lock.json": false, "lock.json": false, "block.json": false, "deadlock.yaml": false, "lock.go": false, "x.locked": false, "x.lock.go": false, "README.md": false,
	} {
		if got := LooksLikeLock(name); got != want {
			t.Errorf("%s: %t", name, got)
		}
	}
}

func BenchmarkFindMiss(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if len(Find("src/internal/server/handler.go")) != 0 || LooksLikeLock("src/internal/server/handler.go") {
			b.Fatal("unexpected match")
		}
	}
}
