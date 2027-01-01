package dircuemap_test

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func TestUnownedInputsCompareWithoutTargets(t *testing.T) {
	locks := strings.Fields(`package-lock.json npm-shrinkwrap.json yarn.lock pnpm-lock.yaml bun.lock deno.lock
		Cargo.lock go.sum poetry.lock uv.lock pdm.lock Pipfile.lock pylock.toml conda-lock.yml gradle.lockfile
		maven_install.json packages.lock.json paket.lock Gemfile.lock composer.lock mix.lock pubspec.lock
		Podfile.lock Package.resolved conan.lock renv.lock Chart.lock .terraform.lock.hcl flake.lock
		gems.locked pixi.lock stack.yaml.lock shard.lock buildscript-gradle.lockfile tool.py.lock`)
	manifests := []string{"libs.versions.toml"}
	unknown := []string{"other.lock", "tool-lock.json", "tool.lock.yaml"}
	before, after := map[string]string{}, map[string]string{}
	want := map[string]string{}
	for reason, names := range map[string][]string{"unowned_lockfile": locks, "unmodeled_manifest": manifests, "unrecognized_lockfile_name": unknown} {
		for i, name := range names {
			path := fmt.Sprintf("%s/%02d/%s", reason, i, name)
			before[path], after[path], want[path] = name+"1", name+"2", reason
		}
	}
	opts := dircuemap.SnapshotOptions{Map: dircuemap.Options{Source: "directory", ResolutionUnits: true}}
	base := saveFixture(t, before, opts)
	s, err := dircuemap.ReadSnapshot(base)
	if err != nil {
		t.Fatal(err)
	}
	if s.Targets != nil || len(s.Map.ResolutionUnits.Units) != 0 {
		t.Fatal("unowned inputs created targets or units")
	}
	for _, u := range s.Map.ResolutionUnits.Unassigned {
		if u.Reason != want[u.Path] || u.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(before[u.Path]))) {
			t.Errorf("unassigned input: %+v", u)
		}
		delete(want, u.Path)
	}
	if len(want) != 0 {
		t.Fatalf("unaccounted: %v", want)
	}
	head := saveFixture(t, after, opts)
	for _, test := range []struct {
		data             []byte
		status, observed string
	}{{base, "unchanged", "equal"}, {head, "changed", "different"}} {
		got := compareSaved(t, base, test.data).Unassigned
		if len(got.Entries) != len(before) || got.Coverage != "complete" {
			t.Fatal(got)
		}
		for _, row := range got.Entries {
			if row.Status != test.status || row.ObservedBytes != test.observed {
				t.Errorf("unassigned comparison: %+v", row)
			}
		}
	}
}

func TestUnownedInputsRespectOwnershipLimitsAndDigestConsistency(t *testing.T) {
	opts := snapshotOptions()
	base := saveFixture(t, map[string]string{
		"app/go.mod": "module example.org/app\ngo 1.23\n", "app/go.sum": "",
		"build/settings.gradle": "rootProject.name='app'", "build/gradle.lockfile": "empty=", "build/gradle/libs.versions.toml": "[versions]",
		"vendor/poetry.lock": "version = 1",
	}, opts)
	s, err := dircuemap.ReadSnapshot(base)
	if err != nil {
		t.Fatal(err)
	}
	u := s.Map.ResolutionUnits.Unassigned
	if len(u) != 1 || u[0].Path != "vendor/poetry.lock" || u[0].SHA256 == "" {
		t.Fatalf("unexpected ownership: %+v", u)
	}
	for _, digest := range []string{strings.Repeat("A", 64), strings.Repeat("a", 64)} {
		u[0].SHA256 = digest
		if _, err := dircuemap.ReadSnapshot(snapshotBytes(t, s)); err == nil {
			t.Errorf("accepted malformed or contradictory digest: %s", digest)
		}
	}
	opts.Targets = nil
	opts.Map.ResolutionUnits = true
	opts.Map.ResolutionLockfileBytes = 1
	limited := saveFixture(t, map[string]string{"poetry.lock": "123"}, opts)
	got := compareSaved(t, limited, limited).Unassigned
	if got.Coverage != "partial" || len(got.Entries) != 1 || got.Entries[0].Status != "unverified" || got.Entries[0].ObservedBytes != "unavailable" {
		t.Fatal(got)
	}
	opts.Map.ResolutionMaxFiles = 1
	limited = saveFixture(t, map[string]string{"a/poetry.lock": "1", "b/poetry.lock": "2"}, opts)
	s, err = dircuemap.ReadSnapshot(limited)
	if err != nil {
		t.Fatal(err)
	}
	if r := s.Map.ResolutionUnits; r.InventoryComplete || r.OmittedManifests != 1 || len(r.Unassigned) != 1 || r.Unassigned[0].Path != "a/poetry.lock" {
		t.Fatal(r)
	}
}
