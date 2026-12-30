package cli

import (
	"context"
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
	for _, field := range []string{"unattributed_sample"} {
		old := report[field]
		report[field] = []any{"a", "b", "c", "d", "e", "f", "g", "h", "i"}
		if schema.ValidateReconciliation(envelope) == nil {
			t.Fatal("schema accepted oversized sample")
		}
		report[field] = old
	}
	originalReports := envelope["reports"]
	envelope["reports"] = []any{}
	if schema.ValidateReconciliation(envelope) == nil {
		t.Fatal("schema accepted no reports")
	}
	envelope["reports"] = originalReports
	oldAttributions := report["attributions"]
	graph := map[string]any{"component": 0, "member_id": "package.json", "basis": "graph"}
	report["attributions"] = []any{graph}
	if schema.ValidateReconciliation(envelope) == nil {
		t.Fatal("graph attribution omitted its path evidence")
	}
	graph["root"], graph["depth"] = 0, 1
	if err := schema.ValidateReconciliation(envelope); err != nil {
		t.Fatalf("valid graph attribution: %v", err)
	}
	graph["depth"] = 0
	if schema.ValidateReconciliation(envelope) == nil {
		t.Fatal("graph attribution accepted zero depth")
	}
	report["attributions"] = oldAttributions
	oldRoots := report["rooted_units"]
	rootEvidence := map[string]any{"report_sha256": report["sha256"], "member_id": "package.json", "component": 0, "basis": "caller", "adjacency": "empty", "complete": true}
	report["rooted_units"] = []any{rootEvidence}
	if schema.ValidateReconciliation(envelope) == nil {
		t.Fatal("caller root omitted binding identity")
	}
	rootEvidence["binding_id"] = strings.Repeat("b", 64)
	if err := schema.ValidateReconciliation(envelope); err != nil {
		t.Fatalf("valid caller root: %v", err)
	}
	report["rooted_units"] = oldRoots

	if live != offline {
		t.Fatalf("live and saved results differ\nlive: %s\nsaved: %s", live, offline)
	}
	duplicate, stderr, err := invoke("reconcile", snapshot, "--attach", "cyclonedx-json="+bom, "--attach", "cyclonedx-json="+bom, "--json")
	if err != nil || !strings.Contains(duplicate, `"copies":2`) {
		t.Fatalf("cached repeated attachment: %v %s", err, stderr)
	}
	large := put("large-attachment.json", strings.Repeat(" ", dircuemap.MaxAttachmentBytes))
	args := []string{"reconcile", snapshot, "--json"}
	for i := 0; i < 5; i++ {
		args = append(args, "--attach", "cyclonedx-json="+large)
	}
	if text, _, err := invoke(args...); err == nil || text != "" || !strings.Contains(err.Error(), "total byte limit") {
		t.Fatalf("cached attachment bytes escaped aggregate budget: %v", err)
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

func TestReconcileMarkdownDifferentiatesTargetsAndVersions(t *testing.T) {
	var output strings.Builder
	r := &dircuemap.Reconciliation{Limits: dircuemap.ReconcileLimits{OutputBytes: 1 << 20}, Reports: []dircuemap.ReconciledReport{{
		SHA256: strings.Repeat("b", 64), Generator: "fixture", GeneratorVersion: "1", SpecVersion: "1.6",
	}, {
		SHA256: strings.Repeat("a", 64), SourceStatus: "matched_assertion", CompositionAggregates: []string{"incomplete_third_party_only"}, SpecVersion: "1.7", OmittedRows: 2,
		Bindings:    []dircuemap.BindingEvidence{{ID: "binding-one", SourceStatus: "matched_assertion", ContextStatus: "mismatch", RootStatus: "matched", SavedContextSHA256: "saved-context", Assertion: dircuemap.ReportBinding{MemberID: "App.csproj", TargetID: "artifact-one", Scope: "all", Framework: "net8.0", Runtime: "linux-x64", SourceTree: "asserted-tree", ContextSHA256: "asserted-context", Coverage: "complete"}}},
		Comparisons: []dircuemap.PackageComparison{{MemberID: "App.csproj", TargetID: "artifact-one", Framework: "net8.0", Runtime: "linux-x64", BindingID: "binding-one", DeclaredVersion: "1.0.0", ObservedVersion: "2.0.0", VersionSource: "Directory.Packages.props", DeclaredScope: "runtime", Status: "version_conflict", Reason: "different_literal_version"}, {MemberID: "App.csproj", Framework: "net9.0", Runtime: "win-x64", TargetID: "artifact-two", Status: "indeterminate"}},
	}}}
	if err := writeReconcileMarkdown(&output, r); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"generator `fixture`", "Report specification `1.7`", "incomplete_third_party_only", "net8.0", "net9.0", "linux-x64", "win-x64", "artifact-one", "artifact-two", "binding-one", "declared version `1.0.0`", "observed version `2.0.0`", "Directory.Packages.props", "different_literal_version", "asserted-tree", "saved-context", "asserted-context", "2 omitted rows"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("Markdown omitted %q", want)
		}
	}
}

func TestReconcileRejectsIgnoredFlagsAndCancelledContext(t *testing.T) {
	for _, flag := range []string{"--breakdown", "--strategies"} {
		for _, args := range [][]string{{"reconcile", "missing.json", flag, "--attach", "cyclonedx-json=missing-bom.json"}, {"reconcile", "--source", "directory", "missing-root", flag, "--attach", "cyclonedx-json=missing-bom.json"}} {
			out, _, err := invoke(args...)
			if err == nil || out != "" || !strings.Contains(err.Error(), "does not apply") {
				t.Fatalf("ignored flag: %v %q", err, out)
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, stderr strings.Builder
	if err := Execute(ctx, []string{"reconcile", "missing.json", "--attach", "cyclonedx-json=missing.json"}, &out, &stderr); err == nil || !strings.Contains(err.Error(), "canceled") || out.Len() != 0 {
		t.Fatalf("cancelled reconcile: %v %q", err, out.String())
	}
}

func TestReconcileValidatesInputsBeforeLiveScan(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "no-checkout")
	bom := filepath.Join(dir, "bom.json")
	if err := os.WriteFile(bom, []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6","components":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "invalid-bindings.json")
	if err := os.WriteFile(bad, []byte(`[{"report_sha256":"SECRET_MARKER"}`), 0600); err != nil {
		t.Fatal(err)
	}
	large := filepath.Join(dir, "oversized.json")
	if err := os.WriteFile(large, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(large, dircuemap.MaxAttachmentBytes+1); err != nil {
		t.Fatal(err)
	}

	for _, source := range []string{"directory", "git"} {
		for _, tc := range []struct {
			name string
			args []string
			want string
		}{
			{"negative rows", []string{"--max-rows=-1"}, "reconciliation rows"},
			{"oversized edges", []string{"--max-edges=250001"}, "reconciliation edges"},
			{"oversized visits", []string{"--max-visits=1000001"}, "reconciliation visits"},
			{"oversized components", []string{"--max-components=100001"}, "reconciliation components"},
			{"oversized output", []string{"--max-output-bytes=8388609"}, "reconciliation output bytes"},
			{"empty binding path", []string{"--bindings", ""}, "--bindings requires a value"},
			{"missing bindings", []string{"--bindings", missing}, "cannot open bindings"},
			{"malformed binding JSON", []string{"--bindings", bad}, "report binding"},
			{"wrong binding schema", []string{"--bindings", bom}, "report binding"},
			{"oversized bindings", []string{"--bindings", large}, "bindings file exceeds byte limit"},
			{"unreadable attachment", []string{"--attach", "syft-json=" + missing}, "cannot open attachment"},
			{"oversized attachment", []string{"--attach", "cyclonedx-json=" + large}, "attachment[1] exceeds byte limit"},
			{"incompatible kinds", []string{"--attach", "syft-json=" + bom}, "attachment[1] sha256="},
			{"invalid kind", []string{"--attach", "SECRET_MARKER=" + bom}, "attachment[1]"},
		} {
			t.Run(source+"/"+tc.name, func(t *testing.T) {
				args := []string{"reconcile", "--source", source, missing, "--attach", "cyclonedx-json=" + bom, "--json"}
				out, stderr, err := invoke(append(args, tc.args...)...)
				if err == nil || out != "" || !strings.Contains(err.Error(), tc.want) || strings.Contains(stderr+err.Error(), "SECRET_MARKER") {
					t.Errorf("expected %q before source access, got %v %q %q", tc.want, err, stderr, out)
				}
			})
		}
	}
}
