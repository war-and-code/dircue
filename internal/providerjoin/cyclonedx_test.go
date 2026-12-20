package providerjoin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/pkg/mapdoc"
)

func TestCycloneDXFixtures(t *testing.T) {
	for _, fixture := range []string{"generator-a-1.5.json", "generator-b-1.6.json"} {
		t.Run(fixture, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", "cyclonedx", fixture))
			if err != nil {
				t.Fatal(err)
			}
			root := mapdoc.NewNode(mapdoc.NodeComponent, []string{"service"}, "node")
			result, err := ingestCycloneDX(data, Input{Nodes: []mapdoc.Node{root}}, 100, "attachment:0")
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Nodes) < 3 || result.Ledger[0].Binding != BindingUnknown {
				t.Fatalf("unexpected result: %+v", result)
			}
			encoded, _ := json.Marshal(result)
			if strings.Contains(string(encoded), "secret") || strings.Contains(string(encoded), "https://") {
				t.Fatalf("sensitive data leaked: %s", encoded)
			}
			again, err := ingestCycloneDX(data, Input{Nodes: []mapdoc.Node{root}}, 100, "attachment:0")
			if err != nil {
				t.Fatal(err)
			}
			other, _ := json.Marshal(again)
			if string(encoded) != string(other) {
				t.Fatal("nondeterministic result")
			}
			if fixture == "generator-a-1.5.json" {
				if len(result.Nodes) != 5 {
					t.Fatalf("nested components lost: %d", len(result.Nodes))
				}
				if !strings.Contains(string(encoded), "duplicate_component_reference") {
					t.Fatal("duplicate ref not qualified")
				}
			}
			if fixture == "generator-b-1.6.json" && !strings.Contains(string(encoded), "conflicting_component_identity") {
				t.Fatal("conflict not qualified")
			}
		})
	}
}
func TestCycloneDXBoundsAndEnvelope(t *testing.T) {
	cases := []string{`{}`, `{"bomFormat":"CycloneDX","specVersion":"1.4","components":[]}`, `{"bomFormat":"CycloneDX","specVersion":"1.6","components":{}}`, `{"bomFormat":"CycloneDX","specVersion":"1.6"} {}`, strings.Repeat("[", 65) + strings.Repeat("]", 65)}
	for _, input := range cases {
		if _, err := ingestCycloneDX([]byte(input), Input{}, 10, "x"); err == nil {
			t.Fatalf("accepted %s", input)
		}
	}
	data := []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6","components":[{"name":"a"},{"name":"b"}]}`)
	result, err := ingestCycloneDX(data, Input{}, 1, "x")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Nodes) != 2 || result.Ledger[0].Reason != "attachment_record_limit_reached" {
		t.Fatalf("bad record limit: %+v", result)
	}
	path := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Join(context.Background(), Input{}, []Attachment{{Kind: "cyclonedx-json", Path: path}}, Options{MaxReportBytes: 4}); err == nil {
		t.Fatal("byte limit ignored")
	}
}

func TestCycloneDXBinding(t *testing.T) {
	data := []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6","components":[]}`)
	cases := []struct {
		name string
		in   Input
		want Binding
	}{
		{"unknown", Input{Snapshot: Snapshot{Mode: "git", Tree: "tree"}}, BindingUnknown},
		{"verified", Input{Snapshot: Snapshot{Mode: "git", Tree: "tree"}, reportTree: "tree"}, BindingVerified},
		{"mismatch", Input{Snapshot: Snapshot{Mode: "git", Tree: "tree"}, reportTree: "other"}, BindingMismatch},
		{"asserted", Input{Snapshot: Snapshot{Mode: "directory", Digest: &mapdoc.Digest{Value: "abc"}, DigestComplete: true, CallerAsserted: true}}, BindingCallerAsserted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := ingestCycloneDX(data, tc.in, 100, "x")
			if err != nil {
				t.Fatal(err)
			}
			if r.Ledger[0].Binding != tc.want {
				t.Fatalf("binding %s want %s", r.Ledger[0].Binding, tc.want)
			}
		})
	}
}

func TestCycloneDXAttestedJoinChecksReportHash(t *testing.T) {
	data := []byte(`{"bomFormat":"CycloneDX","specVersion":"1.5","components":[]}`)
	path := filepath.Join(t.TempDir(), "bom.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	tree := strings.Repeat("a", 40)
	attachment := Attachment{Kind: "cyclonedx-json", Path: path, ReportSHA256: hash, SourceTree: tree}
	for _, tc := range []struct {
		tree string
		want Binding
	}{{tree, BindingVerified}, {strings.Repeat("b", 40), BindingMismatch}} {
		result, err := Join(context.Background(), Input{Snapshot: Snapshot{Mode: "git", Tree: tc.tree}}, []Attachment{attachment}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if result.Ledger[0].Binding != tc.want {
			t.Fatalf("binding %s want %s", result.Ledger[0].Binding, tc.want)
		}
	}
	attachment.ReportSHA256 = strings.Repeat("0", 64)
	if _, err := Join(context.Background(), Input{}, []Attachment{attachment}, Options{}); err == nil {
		t.Fatal("accepted wrong report hash")
	}
}

func TestBoundPackageInventoriesAndTypedCoordinates(t *testing.T) {
	in := Input{reportTree: strings.Repeat("a", 40)}
	if _, err := ingestCycloneDX([]byte(`{"bomFormat":"CycloneDX","specVersion":"1.6"}`), in, 10, "x"); err == nil {
		t.Fatal("missing components treated as empty inventory")
	}
	if _, err := ingestSyft([]byte(`{}`), in, 10, "x"); err == nil {
		t.Fatal("missing artifacts treated as empty inventory")
	}
	typed := "pkg:maven/org.example/demo@1?type=war"
	if safeCyclonePURL(typed) != typed || cycloneIdentityConflict(typed, "demo", "1") {
		t.Fatal("literal Maven type lost")
	}
	if safeCyclonePURL(typed+"&auth=abc") != "" {
		t.Fatal("undeclared qualifier survived")
	}
}
