package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/customroute"
)

func TestCustomUnitRouteCLI(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "app=example"), 0700); err != nil {
		t.Fatal(err)
	}
	pom := `<project><modelVersion>4.0.0</modelVersion><groupId>example</groupId><artifactId>demo</artifactId><version>1</version></project>`
	if err := os.WriteFile(filepath.Join(root, "app=example", "pom.xml"), []byte(pom), 0600); err != nil {
		t.Fatal(err)
	}
	mapJSON, stderr, err := invoke("map", "--source", "directory", "--resolution-units", "--json", root)
	if err != nil {
		t.Fatalf("map: %v: %s", err, stderr)
	}
	saved := filepath.Join(t.TempDir(), "map.json")
	if err := os.WriteFile(saved, []byte(mapJSON), 0600); err != nil {
		t.Fatal(err)
	}
	desc := `{"version":"1.0.0","descriptors":[{"id":"audit","version":"1.0.0","tool":"audit","tool_version":"2.0.0","ecosystems":["maven"],"prerequisites":[],"expected_coverage":"runtime","output_kind":"audit-json","argv":["audit","{unit_root}"]}]}`
	path := filepath.Join(t.TempDir(), "route.json")
	if err := os.WriteFile(path, []byte(desc), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "")
	output, stderr, err := invoke("map", "route", "--descriptor", path, "--json", saved)
	if err != nil {
		t.Fatalf("route: %v: %s", err, stderr)
	}
	var result customroute.Result
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Proposals) != 1 || result.Proposals[0].Executable || result.Proposals[0].Argv[1] != "{unit_root}" {
		t.Fatalf("bad plans: %+v", result)
	}
	unit := result.Proposals[0].UnitID
	if !strings.Contains(unit, "=") {
		t.Fatalf("expected unit ID containing '=': %q", unit)
	}
	matchingDigest := result.Proposals[0].InputDigest
	same, stderr, err := invoke("map", "route", "--descriptor", path, "--expect-unit-input", unit+"="+matchingDigest, "--json", saved)
	if err != nil {
		t.Fatalf("matching route: %v: %s", err, stderr)
	}
	if err := json.Unmarshal([]byte(same), &result); err != nil {
		t.Fatal(err)
	}
	if result.Proposals[0].State == "blocked" || !slices.Contains(result.Proposals[0].Reasons, "source_freshness_not_checked") {
		t.Fatalf("bad freshness claim: %+v", result.Proposals[0])
	}
	duplicated := strings.Replace(mapJSON, `"kind": "map"`, `"kind": "map", "kind": "map"`, 1)
	if duplicated == mapJSON {
		t.Fatal("fixture does not expose kind")
	}
	if err := os.WriteFile(saved, []byte(duplicated), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := invoke("map", "route", "--descriptor", path, "--json", saved); err == nil {
		t.Fatal("duplicate report key accepted")
	}
	if err := os.WriteFile(saved, []byte(mapJSON), 0600); err != nil {
		t.Fatal(err)
	}
	stale, stderr, err := invoke("map", "route", "--descriptor", path, "--expect-unit-input", unit+"="+strings.Repeat("0", 64), "--json", saved)
	if err != nil {
		t.Fatalf("stale route: %v: %s", err, stderr)
	}
	if err := json.Unmarshal([]byte(stale), &result); err != nil {
		t.Fatal(err)
	}
	if result.Proposals[0].State != "blocked" {
		t.Fatalf("expected blocked: %+v", result)
	}
	if _, _, err := invoke("map", "route", "--descriptor", path, "--expect-unit-input", "unknown="+strings.Repeat("0", 64), "--json", saved); err == nil {
		t.Fatal("unknown unit accepted")
	}
	if _, _, err := invoke("map", "route", "--descriptor", path, "--expect-unit-input", unit+"="+matchingDigest, "--expect-unit-input", unit+"="+matchingDigest, "--json", saved); err == nil {
		t.Fatal("duplicate expectation accepted")
	}
	badUnicode := strings.ReplaceAll(mapJSON, "app=example", `app=exam\ud800ple`)
	if err := os.WriteFile(saved, []byte(badUnicode), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := invoke("map", "route", "--descriptor", path, "--json", saved); err == nil || !strings.Contains(err.Error(), "invalid Unicode") {
		t.Fatalf("unpaired surrogate in report not rejected as invalid Unicode: %v", err)
	}
}

func TestCustomRoutingFlagDiscovery(t *testing.T) {
	help, stderr, err := invoke("map", "route", "--help")
	if err != nil {
		t.Fatalf("help: %v: %s", err, stderr)
	}
	for _, flag := range []string{"--descriptor", "--expect-unit-input"} {
		if !strings.Contains(help, flag) {
			t.Fatalf("help omits %s", flag)
		}
	}
	capabilities, stderr, err := invoke("capabilities", "--cli", "--json")
	if err != nil {
		t.Fatalf("capabilities: %v: %s", err, stderr)
	}
	for _, flag := range []string{"descriptor", "expect-unit-input"} {
		if !strings.Contains(capabilities, flag) {
			t.Fatalf("capabilities omit %s", flag)
		}
	}
}

func TestCustomRouteValidatesDescriptorFirst(t *testing.T) {
	descriptor := filepath.Join(t.TempDir(), "descriptor.json")
	if err := os.WriteFile(descriptor, []byte(`{"bad":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, err := invoke("map", "route", "--descriptor", descriptor, "--json", filepath.Join(t.TempDir(), "missing-map.json"))
	if err == nil || !strings.Contains(err.Error(), "descriptor") {
		t.Fatalf("descriptor was not validated first: %v", err)
	}
}

func TestCustomRouteTextReportsOmittedPairs(t *testing.T) {
	var out bytes.Buffer
	result := customroute.Result{Reasons: []string{"non_applicable_pairs_omitted"}, Proposals: []customroute.Proposal{{DescriptorID: "a", UnitID: "b", State: "unknown", UnitRoot: "."}}}
	if err := writeCustomUnitRoutes(&out, result); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Non-applicable descriptor and unit pairs omitted") {
		t.Fatalf("missing omission: %q", out.String())
	}
}
