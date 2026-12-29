package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/schema"
)

func TestReconcileCLI(t *testing.T) {
	root, output := t.TempDir(), t.TempDir()
	put := func(name, body string) string {
		t.Helper()
		path := filepath.Join(output, name)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"fixture","dependencies":{"example":"1.0.0"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	bom := put("bom.json", `{"bomFormat":"CycloneDX","specVersion":"1.5","version":1,"components":[{"type":"library","name":"example","version":"1.0.0","purl":"pkg:npm/example@1.0.0"}]}`)
	saved, stderr, err := invoke("snapshot", "--source", "directory", "--targets", root)
	if err != nil {
		t.Fatalf("snapshot: %v %s", err, stderr)
	}
	snapshot := put("snapshot.json", saved)
	other := put("other.json", `{"bomFormat":"CycloneDX","specVersion":"1.6","version":1,"components":[]}`)
	forward, stderr, err := invoke("reconcile", snapshot, "--attach", "cyclonedx-json="+bom, "--attach", "cyclonedx-json="+other, "--json")
	if err != nil {
		t.Fatalf("forward: %v %s", err, stderr)
	}
	reverse, stderr, err := invoke("reconcile", snapshot, "--attach", "cyclonedx-json="+other, "--attach", "cyclonedx-json="+bom, "--json")
	if err != nil || forward != reverse {
		t.Fatalf("reverse: %v %s", err, stderr)
	}
	live, stderr, err := invoke("reconcile", "--source", "directory", "--attach", "cyclonedx-json="+bom, "--json", root)
	if err != nil {
		t.Fatalf("live: %v %s", err, stderr)
	}
	offline, stderr, err := invoke("reconcile", snapshot, "--attach", "cyclonedx-json="+bom, "--json")
	if err != nil {
		t.Fatalf("saved: %v %s", err, stderr)
	}
	var result any
	if err := json.Unmarshal([]byte(offline), &result); err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateReconciliation(result); err != nil {
		t.Fatalf("reconciliation schema: %v", err)
	}
	envelope := result.(map[string]any)
	for name, bad := range map[string]any{"kind": "wrong", "coverage": "unknown", "unexpected": true} {
		previous, exists := envelope[name]
		envelope[name] = bad
		if err := schema.ValidateReconciliation(envelope); err == nil {
			t.Errorf("schema accepted invalid %s", name)
		}
		if exists {
			envelope[name] = previous
		} else {
			delete(envelope, name)
		}
	}
	report := envelope["reports"].([]any)[0].(map[string]any)
	previous := report["shape"]
	report["shape"] = "guess"
	if err := schema.ValidateReconciliation(envelope); err == nil {
		t.Error("schema accepted invalid shape")
	}
	report["shape"] = previous

	if live != offline {
		t.Fatalf("live and saved results differ\nlive: %s\nsaved: %s", live, offline)
	}

	reportBytes, err := os.ReadFile(bom)
	if err != nil {
		t.Fatal(err)
	}
	reportHash := fmt.Sprintf("%x", sha256.Sum256(reportBytes))
	snapshotHash := fmt.Sprintf("%x", sha256.Sum256([]byte(saved)))
	binding := put("binding.json", fmt.Sprintf(`[{"report_sha256":%q,"snapshot_sha256":%q}]`, reportHash, snapshotHash))
	matched, stderr, err := invoke("reconcile", snapshot, "--attach", "cyclonedx-json="+bom, "--bindings", binding, "--json")
	if err != nil || !strings.Contains(matched, `"source_status":"matched_assertion"`) {
		t.Fatalf("exact snapshot binding: %v %s %s", err, stderr, matched)
	}
	// Omitting the final newline changes the hash of the supplied snapshot bytes.
	withoutNewlineHash := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSuffix(saved, "\n"))))
	mismatch := put("mismatch.json", fmt.Sprintf(`[{"report_sha256":%q,"snapshot_sha256":%q}]`, reportHash, withoutNewlineHash))
	mismatchMD, stderr, err := invoke("reconcile", snapshot, "--attach", "cyclonedx-json="+bom, "--bindings", mismatch)
	if err != nil || !strings.Contains(mismatchMD, "mismatch") {
		t.Fatalf("mismatch Markdown: %v %s %s", err, stderr, mismatchMD)
	}
	invalid := put("invalid-bindings.json", `[{"report_sha256":"SECRET_MARKER"}]`)
	badOutput, badErr, err := invoke("reconcile", snapshot, "--attach", "cyclonedx-json="+bom, "--bindings", invalid)
	if err == nil || badOutput != "" || strings.Contains(badErr+err.Error(), "SECRET_MARKER") {
		t.Fatalf("invalid bindings: %v %s %s", err, badErr, badOutput)
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	after, stderr, err := invoke("reconcile", snapshot, "--attach", "cyclonedx-json="+bom, "--json")
	if err != nil || after != offline {
		t.Fatalf("after removal: %v %s", err, stderr)
	}
	md, stderr, err := invoke("reconcile", snapshot, "--attach", "cyclonedx-json="+bom)
	if err != nil || !strings.Contains(md, "Reconciliation") {
		t.Fatalf("markdown: %v %s %s", err, stderr, md)
	}
	link := filepath.Join(output, "link")
	if err := os.Symlink(bom, link); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"reconcile", snapshot}, {"reconcile", snapshot, "--attach", "cyclonedx-json=" + bom, "--target-rows", "1"}, {"reconcile", snapshot, "--attach", "cyclonedx-json=" + bom, "--git-shared-read-bytes", "0"}, {"reconcile", snapshot, "--attach", "bad=SECRET_MARKER"}, {"reconcile", snapshot, "--attach", "cyclonedx-json=" + link}, {"reconcile", snapshot, "--attach", "cyclonedx-json=" + output}, {"reconcile", snapshot, "--attach", "cyclonedx-json=" + bom, "--bindings", link}, {"reconcile", snapshot, "--attach", "cyclonedx-json=" + bom, "--rev", "HEAD"},
	} {
		out, stderr, err := invoke(args...)
		if err == nil || out != "" || strings.Contains(stderr+err.Error(), "SECRET_MARKER") {
			t.Errorf("args %q: %v %s %s", args, err, stderr, out)
		}
	}
}

func TestReconcileMarkdownRespectsOutputBudget(t *testing.T) {
	var output strings.Builder
	r := &dircuemap.Reconciliation{Limits: dircuemap.ReconcileLimits{OutputBytes: 1}}
	if err := writeReconcileMarkdown(&output, r); err == nil || output.Len() != 0 {
		t.Fatal("Markdown exceeded its output budget")
	}
}
