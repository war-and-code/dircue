package customroute

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/santhosh-tekuri/jsonschema/v5"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/pkg/mapdoc"
)

const descriptor = `{"version":"1.0.0","descriptors":[{"id":"jvm","version":"1.2.3","tool":"analyzer","tool_version":"2.0.0","ecosystems":["maven"],"prerequisites":["local_inputs"],"expected_coverage":"runtime","output_kind":"example-json","argv":["analyzer","--input={unit_root}","{report}"]}]}`

func TestParseStrictDescriptors(t *testing.T) {
	if _, err := Parse([]byte(descriptor)); err != nil {
		t.Fatal(err)
	}
	cases := []string{strings.Replace(descriptor, `"version":"1.0.0"`, `"version":"1.0.0","version":"1.0.0"`, 1), strings.Replace(descriptor, `{unit_root}`, `{shell}`, 1), strings.Replace(descriptor, `"1.2.3"`, `"latest"`, 1), strings.Replace(descriptor, `"id":"jvm"`, `"id":"jvm","unknown":1`, 1), descriptor + ` {}`, strings.Repeat(" ", MaxBytes+1)}
	for _, input := range cases {
		if _, err := Parse([]byte(input)); err == nil {
			t.Fatalf("accepted invalid input %.100s", input)
		}
	}
	var parsed File
	if err := json.Unmarshal([]byte(descriptor), &parsed); err != nil {
		t.Fatal(err)
	}
	parsed.Descriptors = append(parsed.Descriptors, parsed.Descriptors[0])
	raw, _ := json.Marshal(parsed)
	if _, err := Parse(raw); err == nil {
		t.Fatal("accepted duplicate IDs")
	}
}
func TestUnitRoutesEvidenceAndBindings(t *testing.T) {
	file, err := Parse([]byte(descriptor))
	if err != nil {
		t.Fatal(err)
	}
	doc := mapdoc.Document{ResolutionUnits: &mapdoc.ResolutionReport{Version: "1", RuleSet: "maven-local-inputs-v1", Units: []mapdoc.ResolutionUnit{
		{ID: "workspace", Root: ".", Ecosystem: "maven", Members: []string{"a/pom.xml", "b/pom.xml"}, Coverage: mapdoc.ResolutionCoverage{LocalInputs: "complete"}, Fingerprint: mapdoc.ResolutionFingerprint{Status: "complete", RuleSet: mapdoc.ResolutionFingerprintRuleSet, Digest: strings.Repeat("a", 64)}},
		{ID: "unknown", Root: "other", Ecosystem: "maven", Coverage: mapdoc.ResolutionCoverage{LocalInputs: "partial"}, Fingerprint: mapdoc.ResolutionFingerprint{Status: "partial"}},
		{ID: "other", Root: "third", Ecosystem: "npm", Fingerprint: mapdoc.ResolutionFingerprint{Status: "partial"}},
	}}}
	result, err := Build(doc, []byte("map"), []byte(descriptor), file, map[string]string{"workspace": strings.Repeat("b", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Proposals) != 3 || len(result.ReportSHA256) != 64 || len(result.DescriptorSHA256) != 64 {
		t.Fatalf("bad result %+v", result)
	}
	byID := map[string]Proposal{}
	for _, p := range result.Proposals {
		byID[p.UnitID] = p
		if p.Executable || p.ObservedCoverage != "unknown" || p.Argv[1] != "--input={unit_root}" {
			t.Fatalf("unsafe result %+v", p)
		}
	}
	if byID["workspace"].State != "blocked" || byID["unknown"].State != "unknown" || byID["other"].State != "not_applicable" {
		t.Fatalf("bad states: %+v", byID)
	}
	doc.ResolutionUnits.Version = "2"
	updated, err := Build(doc, []byte("map"), []byte(descriptor), file, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := updated.Proposals[2]
	if p.State != "unknown" {
		t.Fatalf("unsupported version: %+v", p)
	}
}

func TestRoutingOutputBounds(t *testing.T) {
	f, err := Parse([]byte(descriptor))
	if err != nil {
		t.Fatal(err)
	}
	doc := mapdoc.Document{ResolutionUnits: &mapdoc.ResolutionReport{Version: "1", RuleSet: "maven-local-inputs-v1", Units: make([]mapdoc.ResolutionUnit, MaxProposals+1)}}
	if _, err := Build(doc, nil, nil, f, nil); err == nil {
		t.Fatal("accepted too many proposals")
	}
	doc.ResolutionUnits.Units = doc.ResolutionUnits.Units[:300]
	for i := range doc.ResolutionUnits.Units {
		doc.ResolutionUnits.Units[i] = mapdoc.ResolutionUnit{ID: fmt.Sprintf("unit-%d", i), Ecosystem: "maven"}
	}
	f.Descriptors[0].Argv = make([]string, 32)
	for i := range f.Descriptors[0].Argv {
		f.Descriptors[0].Argv[i] = strings.Repeat("x", 1024)
	}
	if _, err := Build(doc, nil, nil, f, nil); err == nil || !strings.Contains(err.Error(), "output exceeds") {
		t.Fatalf("expected output byte limit, got %v", err)
	}
}

func TestJSONStrictnessAndMissingFingerprint(t *testing.T) {
	for _, raw := range [][]byte{[]byte(strings.Replace(descriptor, `"id":"jvm"`, `"id":"jvm","ID":"other"`, 1)), []byte(strings.Replace(descriptor, `"argv":[`, `"argv":null,"x":[`, 1)), append([]byte(descriptor), 0xff), []byte(`{"outer":{"x":1,"x":2}}`)} {
		if _, err := Parse(raw); err == nil {
			t.Fatalf("accepted malformed descriptor: %q", raw)
		}
	}
	f, err := Parse([]byte(descriptor))
	if err != nil {
		t.Fatal(err)
	}
	doc := mapdoc.Document{ResolutionUnits: &mapdoc.ResolutionReport{Version: "1", RuleSet: "maven-local-inputs-v1", Units: []mapdoc.ResolutionUnit{{ID: "maven:pom.xml", Ecosystem: "maven", Fingerprint: mapdoc.ResolutionFingerprint{Status: "partial"}}}}}
	got, err := Build(doc, []byte("map"), []byte(descriptor), f, map[string]string{"maven:pom.xml": strings.Repeat("a", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if got.Proposals[0].State != "unknown" || !slices.Contains(got.Proposals[0].Reasons, "expected_input_digest_unavailable") {
		t.Fatalf("missing fingerprint misclassified: %+v", got.Proposals[0])
	}
}

func TestVersionedSchemasMatchRuntime(t *testing.T) {
	descSchema, err := jsonschema.Compile("../../docs/examples/unit-route-descriptor-v1.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	outputSchema, err := jsonschema.Compile("../../docs/examples/unit-routes-v1.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var raw any
	if err := json.Unmarshal([]byte(descriptor), &raw); err != nil {
		t.Fatal(err)
	}
	if err := descSchema.Validate(raw); err != nil {
		t.Fatal(err)
	}
	f, err := Parse([]byte(descriptor))
	if err != nil {
		t.Fatal(err)
	}
	doc := mapdoc.Document{ResolutionUnits: &mapdoc.ResolutionReport{Version: "1", RuleSet: "maven-local-inputs-v1", Units: []mapdoc.ResolutionUnit{{ID: "maven:pom.xml", Root: ".", Ecosystem: "maven"}}}}
	output, err := Build(doc, []byte("map"), []byte(descriptor), f, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(output)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if err := outputSchema.Validate(raw); err != nil {
		t.Fatal(err)
	}
	object := raw.(map[string]any)
	proposals := object["proposals"].([]any)
	proposals[0].(map[string]any)["executable"] = true
	if err := outputSchema.Validate(raw); err == nil {
		t.Fatal("schema accepted executable proposal")
	}
}
