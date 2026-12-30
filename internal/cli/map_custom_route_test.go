package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/customroute"
	"github.com/war-and-code/dircue/v2/internal/providerjoin"
)

const routeDescriptor = `{"version":"1.0.0","descriptors":[{"id":"audit","version":"1.0.0","tool":"audit","tool_version":"2.0.0","ecosystems":["maven"],"prerequisites":[],"expected_coverage":"runtime","output_kind":"audit-json","argv":["audit","{unit_root}"]}]}`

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
	path := filepath.Join(t.TempDir(), "route.json")
	if err := os.WriteFile(path, []byte(routeDescriptor), 0600); err != nil {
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

func TestMapRouteSnapshotBindings(t *testing.T) {
	root, saved := t.TempDir(), t.TempDir()
	put := func(name, body string) string {
		t.Helper()
		file := filepath.Join(saved, name)
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte(`<project><modelVersion>4.0.0</modelVersion><groupId>org.example</groupId><artifactId>demo</artifactId><version>1</version></project>`), 0600); err != nil {
		t.Fatal(err)
	}
	raw, stderr, err := invoke("snapshot", "--source=directory", "--resolution-units", root)
	if err != nil {
		t.Fatalf("%v %s", err, stderr)
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	descriptor := put("descriptor.json", routeDescriptor)
	for _, data := range []string{raw, raw + " \n"} {
		file := put("snapshot.json", data)
		want := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
		output, _, err := invoke("map", "route", "--json", file)
		var plans []providerjoin.Plan
		if err != nil || json.Unmarshal([]byte(output), &plans) != nil || len(plans) == 0 {
			t.Fatalf("default routes: %v %s", err, output)
		}
		for _, p := range plans {
			if p.ReportSHA256 != want {
				t.Fatalf("wrong digest %q", p.ReportSHA256)
			}
		}
		output, _, err = invoke("map", "route", "--json", file, "--descriptor", descriptor)
		var custom customroute.Result
		if err != nil || json.Unmarshal([]byte(output), &custom) != nil || len(custom.Proposals) != 1 || custom.ReportSHA256 != want || custom.Proposals[0].ReportSHA256 != want {
			t.Fatalf("descriptor routes: %v %s", err, output)
		}
	}
	bad := put("bad.json", strings.Replace(raw, "{", `{"unexpected":true,`, 1))
	for _, extra := range [][]string{nil, {"--descriptor", descriptor}} {
		output, _, err := invoke(append([]string{"map", "route", "--json", bad}, extra...)...)
		if err == nil || output != "" {
			t.Fatal("accepted invalid envelope")
		}
	}
}

func TestMapRouteRedactedDiagnostics(t *testing.T) {
	dir := t.TempDir()
	descriptor := filepath.Join(dir, "descriptor.json")
	if err := os.WriteFile(descriptor, []byte(routeDescriptor), 0600); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "SECRET_MARKER.json")
	for _, body := range []string{"", `{"kind":"SECRET_MARKER"}`, `{"kind":"map","SECRET_MARKER":true}`} {
		if body != "" {
			if err := os.WriteFile(name, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
		for _, args := range [][]string{
			{"map", "route", "--json", name},
			{"map", "route", "--json", "--descriptor", descriptor, name},
			{"map", "compare", "--json", name, name},
		} {
			out, stderr, err := invoke(args...)
			if err == nil || out != "" || strings.Contains(stderr+err.Error(), "SECRET_MARKER") {
				t.Errorf("%s: expected a redacted diagnostic, got %v %q", args[1], err, stderr)
			}
		}
	}
}
