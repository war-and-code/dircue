package providerjoin

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestPackageEnvelopesRejectAmbiguousInput(t *testing.T) {
	const header = `{"bomFormat":"CycloneDX","specVersion":"1.6",`
	for _, tc := range []struct {
		kind   string
		bodies []string
	}{
		{"cyclonedx", []string{
			header + `"components":[null]}`,
			header + `"components":null}`,
			header + `"components":[],"Components":[]}`,
			header + `"components":[{"purl":"pkg:maven/g/x@1","p\u0075rl":"pkg:maven/g/y@1"}]}`,
			header + `"components":[{"name":"\ud800"}]}`,
			header + `"components":[],"version":0}`,
			header + `"components":[],"version":1.2}`,
			header + `"components":[],"version":"1"}`,
			header + `"components":[],"version":null}`,
			header + `"components":[` + strings.Repeat("{},", 250000) + `{}]}`,
		}},
		{"syft", []string{
			`null`, `{"artifacts":[],"artifacts":[]}`, `{"artifacts":[null]}`,
			`{"artifacts":[{"name":"x","Name":"y"}]}`,
			`{"artifacts":[{"locations":[null]}]}`,
			`{"artifacts":[{"name":"\ud800"}]}`,
			`{"artifacts":[],"unknown":` + strings.Repeat("[", 64) + strings.Repeat("]", 64) + "}",
		}},
	} {
		for i, body := range tc.bodies {
			ingest := ingestSyft
			if tc.kind == "cyclonedx" {
				ingest = ingestCycloneDX
			}
			_, err := ingest([]byte(body), Input{}, 2, "test")
			if err == nil || len(err.Error()) > 128 {
				t.Errorf("%s case %d should fail with bounded error: %v", tc.kind, i, err)
			}
		}
	}
}

func TestSyftArtifactIdentityDomains(t *testing.T) {
	result, err := ingestSyft([]byte(`{"artifacts":[{"name":"x"},{"name":"x","id":"ordinal:0"}]}`), Input{}, 10, "x")
	if err != nil || len(result.Nodes) != 3 || result.Nodes[1].ID == result.Nodes[2].ID {
		t.Fatalf("collision: %v", err)
	}
	for _, typ := range []string{"apk", "deb", "rpm", "unknown-type"} {
		if !syftMavenTypeConflict("pkg:maven/g/x@1", typ) {
			t.Errorf("accepted %q", typ)
		}
	}
}

func TestSyftLocationBudgetPreventsAttribution(t *testing.T) {
	c := mapdoc.NewNode(mapdoc.NodeComponent, []string{"a"}, "a")
	c.Facts = []mapdoc.Fact{{Kind: "declared_requirement", Name: "maven-dependency", Value: "g:x:1", State: "declared"}}
	in := Input{Nodes: []mapdoc.Node{c}, Snapshot: Snapshot{Mode: "git", Tree: "t"}, reportTree: "t"}
	r, err := ingestSyft([]byte(`{"artifacts":[{"name":"x","purl":"pkg:maven/g/x@1","locations":[{"path":"a/pom.xml"},{"path":"a/other"}]}]}`), in, 2, "x")
	if err != nil {
		t.Fatal(err)
	}
	if r.Ledger[0].Reason != "attachment_record_limit_reached" || len(r.Ledger[0].CoveredFiles) != 1 || len(r.Nodes[0].Facts) > 0 || len(r.Nodes[1].Facts) > 0 || len(r.Edges) != 1 {
		t.Fatalf("truncated locations used: %+v", r)
	}
}

func TestCycloneDXCredentialBearingFields(t *testing.T) {
	const canary = "canary8912"
	for _, value := range []string{"user:" + canary + "@host", "user%3A" + canary + "%40host", "path?key=" + canary, "path#" + canary, "%68ttps%3A%2F%2F" + canary + ".invalid/x"} {
		data, _ := json.Marshal(map[string]any{"bomFormat": "CycloneDX", "specVersion": "1.6", "components": []any{map[string]any{"name": value, "type": value, "version": value, "purl": "pkg:maven/g/" + value + "@1", "evidence": map[string]any{"occurrences": []any{map[string]any{"location": value}}}}}})
		r, err := ingestCycloneDX(data, Input{}, 10, "x")
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(r)
		if strings.Contains(string(raw), canary) {
			t.Errorf("retained credential in %q", value)
		}
	}
}

func TestSyftDoesNotClaimAbsenceWithoutScope(t *testing.T) {
	c := mapdoc.NewNode(mapdoc.NodeComponent, []string{"a"}, "maven")
	c.Facts = []mapdoc.Fact{{Kind: "declared_requirement", Name: "maven-dependency", Value: "g:lib:1", State: "declared"}}
	in := Input{Nodes: []mapdoc.Node{c}, Snapshot: Snapshot{Mode: "git", Tree: "t"}, reportTree: "t"}
	r, err := ingestSyft([]byte(`{"artifacts":[{"name":"other","type":"java-archive","purl":"pkg:maven/g/other@1","locations":[{"path":"a/pom.xml"}]}]}`), in, 10, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range r.Nodes {
		for _, f := range n.Facts {
			if strings.HasPrefix(f.State, "no_match") {
				t.Errorf("unscoped absence: %+v", f)
			}
		}
	}
	if !syftMavenTypeConflict("pkg:npm/lib@1", "java-archive") {
		t.Fatal("Java archive with npm URL treated as unrelated")
	}
}

func TestSyftWithholdsCredentialBearingMetadata(t *testing.T) {
	const data = `{"descriptor":{"name":"https://user:canary@host","version":"path?auth=canary"},"artifacts":[{"id":"canary","name":"user:canary@host","version":"https://canary.invalid/","type":"java-archive","purl":"pkg:maven/g/lib@1?repository_url=https://canary.invalid/","locations":[{"path":"a/manifest?key=canary"}]}]}`
	r, err := ingestSyft([]byte(data), Input{}, 10, "test")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "canary") {
		t.Error("raw provider values leaked")
	}
}
