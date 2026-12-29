package customroute

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v5"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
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

func TestParseJSONKeyAndUnicodeAmbiguity(t *testing.T) {
	for name, input := range map[string]string{
		"escaped duplicate key": strings.Replace(descriptor, `"id":"jvm"`, `"id":"jvm","\u0069d":"other"`, 1),
		"omitted prerequisites": strings.Replace(descriptor, `"prerequisites":["local_inputs"],`, "", 1),
		"null prerequisites":    strings.Replace(descriptor, `["local_inputs"]`, "null", 1),
		"null argument":         strings.Replace(descriptor, `"{report}"`, "null", 1),
		"case alias":            strings.Replace(descriptor, `"id":"jvm"`, `"ID":"jvm"`, 1),
		"unpaired surrogate":    strings.Replace(descriptor, `"analyzer","--input`, `"analyzer\ud800","--input`, 1),
	} {
		if _, err := Parse([]byte(input)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	valid := strings.Replace(descriptor, `"analyzer","--input`, `"analyzer\ud83d\ude80","--input`, 1)
	if _, err := Parse([]byte(valid)); err != nil {
		t.Fatalf("valid surrogate pair rejected: %v", err)
	}
}
func TestUnitRoutesEvidenceAndBindings(t *testing.T) {
	file, err := Parse([]byte(descriptor))
	if err != nil {
		t.Fatal(err)
	}
	doc := mapdoc.Document{ResolutionUnits: &mapdoc.ResolutionReport{Version: "1", RuleSet: "maven-local-inputs-v1", Units: []mapdoc.ResolutionUnit{
		{ID: "workspace", Root: ".", Ecosystem: "maven", Members: []string{"a/pom.xml", "b/pom.xml"}, Coverage: mapdoc.ResolutionCoverage{LocalInputs: "complete"}, Fingerprint: mapdoc.ResolutionFingerprint{Status: "complete", RuleSet: mapdoc.ResolutionFingerprintRuleSet, Digest: strings.Repeat("a", 64)}},
		{ID: "unknown", Root: "other", Ecosystem: "maven", Coverage: mapdoc.ResolutionCoverage{LocalInputs: "complete", ExternalInputs: "partial"}, Fingerprint: mapdoc.ResolutionFingerprint{Status: "partial"}},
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
	for i := range doc.ResolutionUnits.Units {
		doc.ResolutionUnits.Units[i].Ecosystem = "maven"
	}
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
	proposal := proposals[0].(map[string]any)
	proposal["state"] = "proposed"
	if err := outputSchema.Validate(raw); err == nil {
		t.Fatal("schema accepted proposed state without a digest")
	}
	proposal["input_digest"] = strings.Repeat("a", 64)
	if err := outputSchema.Validate(raw); err == nil {
		t.Fatal("schema accepted unknown prerequisites for a proposed route")
	}
	proposal["prerequisites"] = []any{}
	if err := outputSchema.Validate(raw); err != nil {
		t.Fatal(err)
	}
	proposal["executable"] = true
	if err := outputSchema.Validate(raw); err == nil {
		t.Fatal("schema accepted executable proposal")
	}
}

func TestRoutingStateIndependentOfPrerequisiteOrder(t *testing.T) {
	file, err := Parse([]byte(descriptor))
	if err != nil {
		t.Fatal(err)
	}
	doc := mapdoc.Document{Source: mapdoc.Source{Mode: "git", Tree: strings.Repeat("1", 40)}, Coverage: []mapdoc.QuestionCoverage{{Question: mapdoc.QuestionSourceBinding, Scope: ".", Coverage: mapdoc.Coverage{Status: mapdoc.CoverageComplete}}}, ResolutionUnits: &mapdoc.ResolutionReport{Version: "1", RuleSet: "maven-local-inputs-v1", Units: []mapdoc.ResolutionUnit{{ID: "unit", Ecosystem: "maven", Coverage: mapdoc.ResolutionCoverage{LocalInputs: "partial"}, Fingerprint: mapdoc.ResolutionFingerprint{Status: "complete", RuleSet: mapdoc.ResolutionFingerprintRuleSet, Digest: strings.Repeat("a", 64)}}}}}
	for _, prerequisites := range [][]string{{"external_inputs", "tool_available"}, {"tool_available", "external_inputs"}} {
		file.Descriptors[0].Prerequisites = prerequisites
		result, err := Build(doc, nil, nil, file, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := result.Proposals[0].State; got != "unknown" {
			t.Errorf("prerequisites %v: got %s, want unknown", prerequisites, got)
		}
	}
}

func TestNonmatchingUnitRemainsNotApplicableWithDigestMismatch(t *testing.T) {
	file, err := Parse([]byte(descriptor))
	if err != nil {
		t.Fatal(err)
	}
	doc := mapdoc.Document{ResolutionUnits: &mapdoc.ResolutionReport{Version: "1", RuleSet: "multi-ecosystem-local-inputs-v1", Units: []mapdoc.ResolutionUnit{{ID: "npm:package.json", Ecosystem: "npm", AdapterVersion: "npm-local-inputs-v1", Fingerprint: mapdoc.ResolutionFingerprint{Status: "complete", RuleSet: mapdoc.ResolutionFingerprintRuleSet, Digest: strings.Repeat("a", 64)}}}}}
	result, err := Build(doc, nil, nil, file, map[string]string{"npm:package.json": strings.Repeat("b", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Proposals[0].State; got != "not_applicable" {
		t.Fatalf("got %s, want not_applicable", got)
	}
}

func TestEscapedDuplicateDescriptorKeys(t *testing.T) {
	input := strings.Replace(descriptor, `"id":"jvm"`, `"id":"jvm","\u0069d":"other"`, 1)
	if _, err := Parse([]byte(input)); err == nil {
		t.Fatal("accepted duplicate escaped key")
	}
}

func TestUnknownAdapterCannotProduceProposal(t *testing.T) {
	file, err := Parse([]byte(descriptor))
	if err != nil {
		t.Fatal(err)
	}
	file.Descriptors[0].Ecosystems = []string{"future"}
	doc := mapdoc.Document{Source: mapdoc.Source{Mode: "git", Tree: strings.Repeat("1", 40)}, Coverage: []mapdoc.QuestionCoverage{{Question: mapdoc.QuestionSourceBinding, Scope: ".", Coverage: mapdoc.Coverage{Status: mapdoc.CoverageComplete}}}, ResolutionUnits: &mapdoc.ResolutionReport{Version: "1", RuleSet: "multi-ecosystem-local-inputs-v1", Units: []mapdoc.ResolutionUnit{{ID: "future:manifest", Ecosystem: "future", AdapterVersion: "future-local-inputs-v1", Coverage: mapdoc.ResolutionCoverage{LocalInputs: "complete"}, Fingerprint: mapdoc.ResolutionFingerprint{Status: "complete", RuleSet: mapdoc.ResolutionFingerprintRuleSet, Digest: strings.Repeat("a", 64)}}}}}
	result, err := Build(doc, nil, nil, file, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p := result.Proposals[0]; p.State != "unknown" || !slices.Contains(p.Reasons, "unsupported_resolution_version") {
		t.Fatalf("unknown adapter treated as supported: %+v", p)
	}
}

func TestPinnedVersionWithDottedBuildMetadata(t *testing.T) {
	input := strings.Replace(descriptor, `"1.2.3"`, `"1.2.3+linux.amd64"`, 1)
	if _, err := Parse([]byte(input)); err != nil {
		t.Fatalf("valid pinned semantic version rejected: %v", err)
	}
}

func TestUnsupportedInventoryVersionsRemainUnknown(t *testing.T) {
	file, err := Parse([]byte(descriptor))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ version, rule, adapter string }{
		{"2", "maven-local-inputs-v1", ""},
		{"1", "future-local-inputs-v1", ""},
		{"1", "multi-ecosystem-local-inputs-v1", "maven-local-inputs-v2"},
		{"1", "maven-local-inputs-v1", "maven-local-inputs-v1"},
	} {
		doc := mapdoc.Document{Source: mapdoc.Source{Mode: "git", Tree: strings.Repeat("1", 40)}, Coverage: []mapdoc.QuestionCoverage{{Question: mapdoc.QuestionSourceBinding, Scope: ".", Coverage: mapdoc.Coverage{Status: mapdoc.CoverageComplete}}}, ResolutionUnits: &mapdoc.ResolutionReport{Version: tc.version, RuleSet: tc.rule, Units: []mapdoc.ResolutionUnit{{ID: "unit", Ecosystem: "maven", AdapterVersion: tc.adapter, Coverage: mapdoc.ResolutionCoverage{LocalInputs: "complete"}, Fingerprint: mapdoc.ResolutionFingerprint{Status: "complete", RuleSet: mapdoc.ResolutionFingerprintRuleSet, Digest: strings.Repeat("a", 64)}}}}}
		result, err := Build(doc, nil, nil, file, nil)
		if err != nil {
			t.Fatal(err)
		}
		if p := result.Proposals[0]; p.State != "unknown" || !slices.Contains(p.Reasons, "unsupported_resolution_version") {
			t.Errorf("%+v produced %+v", tc, p)
		}
	}
}

func TestDescriptorSchemaAndParserBoundaries(t *testing.T) {
	schema, err := jsonschema.Compile("../../docs/examples/unit-route-descriptor-v1.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	example, err := os.ReadFile("../../docs/examples/unit-route-descriptor-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, data []byte, want bool) {
		t.Helper()
		var doc any
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(doc); (err == nil) != want {
			t.Errorf("schema: want valid=%t, err=%v", want, err)
		}
		if _, err := Parse(data); (err == nil) != want {
			t.Errorf("parser: want valid=%t, err=%v", want, err)
		}
	}
	check(t, example, true)
	for _, tc := range []struct {
		from, to string
		valid    bool
	}{
		{"1.2.3", "1.2.3-rc.1+build.123", true},
		{"1.2.3", "1.2.3-01", false},
		{"1.2.3", "1.2.3-rc..1", false},
		{"1.2.3", "1.2.3+foo.", false},
		{"{report}", "{unknown}", false},
		{"{report}", "{{source}}", false},
		{"{report}", `a\u0000b`, false},
		{"{report}", `a\nb`, false},
		{"{report}", "{source}/{unit_root}", true},
		{`"argv":["analyzer"`, `"argv":["{unit_root}/tool"`, false},
		{"--input={unit_root}", "--{unit_root}=value", false},
		{"{report}", strings.Repeat("x", 1024), true},
		{"{report}", strings.Repeat("x", 1025), false},
	} {
		t.Run(tc.to[:min(len(tc.to), 32)], func(t *testing.T) {
			data := strings.Replace(descriptor, tc.from, tc.to, 1)
			if data == descriptor {
				t.Fatal("test replacement did not match")
			}
			check(t, []byte(data), tc.valid)
		})
	}
	// JSON Schema counts characters. The runtime also limits encoded bytes.
	if _, err := Parse([]byte(strings.Replace(descriptor, "{report}", strings.Repeat("é", 513), 1))); err == nil {
		t.Fatal("argument exceeded UTF-8 byte limit")
	}
}

func TestSourceBindingRequiresSupportedIdentity(t *testing.T) {
	file, err := Parse([]byte(descriptor))
	if err != nil {
		t.Fatal(err)
	}
	file.Descriptors[0].Prerequisites = []string{"source_binding"}
	doc := mapdoc.Document{
		Coverage: []mapdoc.QuestionCoverage{{Question: mapdoc.QuestionSourceBinding, Scope: ".", Coverage: mapdoc.Coverage{Status: mapdoc.CoverageComplete}}},
		ResolutionUnits: &mapdoc.ResolutionReport{Version: "1", RuleSet: "maven-local-inputs-v1", Units: []mapdoc.ResolutionUnit{{
			ID: "maven:pom.xml", Root: ".", Ecosystem: "maven", Fingerprint: mapdoc.ResolutionFingerprint{Status: "complete", RuleSet: mapdoc.ResolutionFingerprintRuleSet, Digest: strings.Repeat("a", 64)},
		}}},
	}
	for _, tc := range []struct {
		name string
		src  mapdoc.Source
		want string
	}{
		{"Git SHA-1", mapdoc.Source{Mode: "git", Tree: strings.Repeat("a", 40)}, "proposed"},
		{"Git SHA-256", mapdoc.Source{Mode: "git", Tree: strings.Repeat("b", 64)}, "proposed"},
		{"bad tree", mapdoc.Source{Mode: "git", Tree: "HEAD"}, "unknown"},
		{"nonhex tree", mapdoc.Source{Mode: "git", Tree: strings.Repeat("x", 40)}, "unknown"},
		{"raw", mapdoc.Source{Mode: "directory", Digest: &mapdoc.Digest{Algorithm: "git-sha256", Scope: "all_entries", Normalization: "raw", Value: strings.Repeat("a", 64)}}, "proposed"},
		{"normalized", mapdoc.Source{Mode: "directory", Digest: &mapdoc.Digest{Algorithm: "git-sha1", Scope: "gitignore_filtered", Normalization: "git_normalized", Value: strings.Repeat("a", 40)}}, "proposed"},
		{"unsupported algorithm", mapdoc.Source{Mode: "directory", Digest: &mapdoc.Digest{Algorithm: "future", Scope: "all_entries", Normalization: "raw", Value: strings.Repeat("a", 40)}}, "unknown"},
		{"wrong width", mapdoc.Source{Mode: "directory", Digest: &mapdoc.Digest{Algorithm: "git-sha256", Scope: "all_entries", Normalization: "raw", Value: strings.Repeat("a", 40)}}, "unknown"},
		{"unsupported scope", mapdoc.Source{Mode: "directory", Digest: &mapdoc.Digest{Algorithm: "git-sha1", Scope: "metadata", Normalization: "raw", Value: strings.Repeat("a", 40)}}, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc.Source = tc.src
			r, err := Build(doc, nil, nil, file, nil)
			if err != nil {
				t.Fatal(err)
			}
			p := r.Proposals[0]
			if p.State != tc.want || (p.Prerequisites[0].Status == "complete") != (tc.want == "proposed") {
				t.Errorf("got %s with prerequisite %s, want %s", p.State, p.Prerequisites[0].Status, tc.want)
			}
		})
	}
}

func TestRoutingFiltersNonmatchingPairs(t *testing.T) {
	f, _ := Parse([]byte(descriptor))
	for i := 0; i < 41; i++ {
		d := f.Descriptors[0]
		d.ID = fmt.Sprintf("other-%d", i)
		d.Ecosystems = []string{"go"}
		f.Descriptors = append(f.Descriptors, d)
	}
	doc := mapdoc.Document{ResolutionUnits: &mapdoc.ResolutionReport{Units: make([]mapdoc.ResolutionUnit, 100)}}
	for i := range doc.ResolutionUnits.Units {
		doc.ResolutionUnits.Units[i] = mapdoc.ResolutionUnit{ID: fmt.Sprint(i), Ecosystem: "maven"}
	}
	result, err := Build(doc, nil, nil, f, nil)
	if err != nil || len(result.Proposals) != 100 || !strings.Contains(strings.Join(result.Reasons, ","), "non_applicable_pairs_omitted") {
		t.Fatalf("result: %+v, error: %v", result, err)
	}
}

func TestPrerequisiteReasonsAndPartialState(t *testing.T) {
	f, _ := Parse([]byte(descriptor))
	doc := mapdoc.Document{Source: mapdoc.Source{Mode: "git", Tree: strings.Repeat("a", 40)}, Coverage: []mapdoc.QuestionCoverage{{Question: mapdoc.QuestionSourceBinding, Scope: ".", Coverage: mapdoc.Coverage{Status: mapdoc.CoverageComplete}}}, ResolutionUnits: &mapdoc.ResolutionReport{Version: "1", RuleSet: "maven-local-inputs-v1", Units: []mapdoc.ResolutionUnit{{ID: "maven:pom.xml", Ecosystem: "maven", Coverage: mapdoc.ResolutionCoverage{LocalInputs: "partial"}, Fingerprint: mapdoc.ResolutionFingerprint{Status: "partial"}}}}}
	result, err := Build(doc, nil, nil, f, nil)
	if err != nil || result.Proposals[0].State != "blocked" || !strings.Contains(strings.Join(result.Proposals[0].Reasons, ","), "prerequisite_unmet") {
		t.Fatalf("result: %+v, error: %v", result, err)
	}
	f.Descriptors[0].Prerequisites = []string{"tool_available"}
	result, err = Build(doc, nil, nil, f, nil)
	if err != nil || result.Proposals[0].State != "unknown" || !strings.Contains(strings.Join(result.Proposals[0].Reasons, ","), "prerequisite_not_established") {
		t.Fatalf("result: %+v, error: %v", result, err)
	}
}
