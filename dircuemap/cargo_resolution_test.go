package dircuemap_test

import (
	"os"
	"os/exec"
	"reflect"
	"slices"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func TestCargoResolutionSourceAndWorkerParity(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{"Cargo.toml": "[workspace]\nmembers=['crates/*']\n[workspace.dependencies]\nserde='1'\n", "Cargo.lock": "version = 3\n", "crates/app/Cargo.toml": "[package]\nname='app'\nversion='1.0.0'\n[dependencies]\nserde.workspace=true\n"})
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull, "commit", "-qm", "fixture"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v: %s", err, out)
		}
	}
	var prior any
	for _, source := range []string{"directory", "git"} {
		for _, workers := range []int{1, 4} {
			doc := buildInventory(t, root, dircuemap.Options{Source: source, Workers: workers})
			u := inventoryUnit(t, doc, "cargo:Cargo.toml")
			if u.Fingerprint.Status != "complete" || !slices.Contains(u.Members, "crates/app/Cargo.toml") {
				t.Fatalf("%s/%d: %+v", source, workers, u)
			}
			if prior != nil && !reflect.DeepEqual(prior, doc.ResolutionUnits) {
				t.Fatalf("resolution inventory differs for %s/%d", source, workers)
			}
			prior = doc.ResolutionUnits
		}
	}
}
