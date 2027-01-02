package offlinebom

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func generous() *Budget { return &Budget{Components: 1000, Edges: 1000, Visits: 10000, Nodes: 100000} }
func cdx(components, metadata, dependencies string) string {
	s := `{"bomFormat":"CycloneDX","specVersion":"1.6"`
	if components != "" {
		s += `,"components":` + components
	}
	if metadata != "" {
		s += `,"metadata":` + metadata
	}
	if dependencies != "" {
		s += `,"dependencies":` + dependencies
	}
	return s + `}`
}
func decode(t *testing.T, body string) *Report {
	t.Helper()
	r, err := Decode("cyclonedx-json", []byte(body), generous())
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func component(ref, name string) string {
	return `{"type":"library","name":"` + name + `","bom-ref":"` + ref + `","purl":"pkg:npm/` + name + `@1"}`
}

func TestNormalization(t *testing.T) {
	cases := []struct{ input, purl, ecosystem, key, version string }{
		{"pkg:maven/org.example/demo@1?type=jar&classifier=sources", "pkg:maven/org.example/demo@1?classifier=sources", "maven", "org.example:demo", "1"},
		{"pkg:golang/example.org/lib@v1.2.3?type=module", "pkg:golang/example.org/lib@v1.2.3", "golang", "example.org/lib", "v1.2.3"},
		{"pkg:maven/org.example/demo@1?type=jar", "pkg:maven/org.example/demo@1", "maven", "org.example:demo", "1"},
		{"pkg:npm/%40Scope/Name@1", "pkg:npm/%40Scope/Name@1", "npm", "@Scope/Name", "1"},
		{"pkg:nuget/Newtonsoft.Json@13.0.3", "pkg:nuget/newtonsoft.json@13.0.3", "nuget", "newtonsoft.json", "13.0.3"},
		{"pkg:pypi/My_Package.Name@1", "pkg:pypi/my-package-name@1", "pypi", "my-package-name", "1"},
		{"pkg:cargo/My_Crate@1", "pkg:cargo/my-crate@1", "cargo", "my-crate", "1"},
		{"pkg:golang/GitHub.com/Acme/lib@v1", "pkg:golang/GitHub.com/Acme/lib@v1", "golang", "GitHub.com/Acme/lib", "v1"},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			p, e, k, v, ok := NormalizePURL(tc.input)
			if !ok || p != tc.purl || e != tc.ecosystem || k != tc.key || v != tc.version {
				t.Fatalf("got %q %q %q %q %v", p, e, k, v, ok)
			}
			p2, _, _, _, ok := NormalizePURL(p)
			if !ok || p2 != p {
				t.Fatal("normalization is not idempotent")
			}
		})
	}
	for _, input := range []string{
		"pkg:maven/g/%FF@1", "pkg:npm/a@%FF", "pkg:npm/a?token=secret", "pkg:maven/g/a?repository_url=https://user:secret@host", "pkg:maven/g/a?type=jar&type=jar", "pkg:maven/g/a?type=jar&token=secret", "pkg:maven/g/a?type=%6aar", "pkg:npm/a#secret", "pkg:npm/a%2fb", "pkg:npm/a%252fb", "pkg:npm/../a", "pkg:npm/a@", "pkg:npm/a@https%3A%2F%2Fsecret", "pkg:nuget/name%3Asecret%40host", "pkg:pypi/token%3Dsecret", "pkg:npm/name\n", "pkg:maven/g/a%3Fsecret", "pkg:npm/name@1@2", "pkg:INVALID/name@1",
	} {
		if _, _, _, _, ok := NormalizePURL(input); ok {
			t.Errorf("accepted unsafe/unsupported PURL %q", input)
		}
	}
}

func TestGraphCyclesSharedChildrenAndShortestPaths(t *testing.T) {
	r := decode(t, cdx("["+component("a", "a")+","+component("b", "b")+","+component("c", "c")+","+component("d", "d")+","+component("unreachable", "unreachable")+"]", `{"component":{"type":"application","name":"app","bom-ref":"root"}}`,
		`[{"ref":"root","dependsOn":["b","a"]},{"ref":"a","dependsOn":["c"]},{"ref":"b","dependsOn":["c","d"]},{"ref":"c","dependsOn":["a","d"]},{"ref":"d","dependsOn":[]},{"ref":"unreachable","dependsOn":[]}]`))
	if !r.Components[0].Root || !r.HasGraph || r.Edges != 7 {
		t.Fatalf("graph facts: %+v", r)
	}
	reached, complete := r.Reach(0, generous())
	want := []Reachable{{1, 1}, {2, 1}, {3, 2}, {4, 2}}
	if !complete || !reflect.DeepEqual(reached, want) {
		t.Fatalf("got %+v complete %v", reached, complete)
	}
	if r.Components[4].Adjacency != "empty" {
		t.Fatal("explicit empty adjacency lost")
	}
}

func TestMissingEntryAndRecordedLeavesAreDistinct(t *testing.T) {
	for _, tc := range []struct {
		deps, state string
		complete    bool
	}{
		{"", "missing", false}, {`[{"ref":"a","dependsOn":[]}]`, "empty", true}, {`[{"ref":"a"}]`, "empty", true}, {`[{"ref":"a","provides":["other"]}]`, "empty", true},
	} {
		r := decode(t, cdx("["+component("a", "a")+"]", "", tc.deps))
		got, complete := r.Reach(0, generous())
		if len(got) != 0 || complete != tc.complete || r.Components[0].Adjacency != tc.state {
			t.Fatalf("%s: %+v %v %+v", tc.deps, got, complete, r.Components[0])
		}
	}
}

func TestAmbiguousAndDanglingGraphsDoNotProveAbsence(t *testing.T) {
	for _, deps := range []string{`[{"ref":"a","dependsOn":["missing"]}]`, `[{"ref":"a","dependsOn":[]},{"ref":"a","dependsOn":[]}]`, `[{"ref":"missing","dependsOn":["a"]}]`} {
		r := decode(t, cdx("["+component("a", "a")+"]", "", deps))
		if _, complete := r.Reach(0, generous()); complete {
			t.Fatalf("incomplete graph accepted: %s", deps)
		}
	}
	r := decode(t, cdx("["+component("duplicate", "a")+","+component("duplicate", "b")+"]", "", `[{"ref":"duplicate","dependsOn":[]}]`))
	if r.DuplicateRefs != 1 || !r.Components[0].Conflict || !r.Components[1].Conflict {
		t.Fatalf("duplicates coalesced: %+v", r)
	}
	for _, c := range r.Components {
		if c.RefSHA256 == "duplicate" || len(c.RefSHA256) != 64 {
			t.Fatal("raw reference escaped")
		}
	}
}

func TestSharedAggregateBudgets(t *testing.T) {
	body := cdx("["+component("a", "a")+","+component("b", "b")+"]", "", `[{"ref":"a","dependsOn":["b"]},{"ref":"b","dependsOn":[]}]`)
	b := generous()
	b.Components = 3
	b.Edges = 1
	first, err := Decode("cyclonedx-json", []byte(body), b)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Decode("cyclonedx-json", []byte(body), b)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Components) != 2 || len(second.Components) != 1 || second.OmittedComponents != 1 || second.OmittedEdges != 1 || b.Components != 0 || b.Edges != 0 {
		t.Fatalf("budgets not aggregate: %+v %+v %+v", b, first, second)
	}
	visits := generous()
	visits.Visits = 1
	if _, complete := first.Reach(0, visits); complete {
		t.Fatal("truncated traversal proved absence")
	}
	nodes := generous()
	nodes.Nodes = 1
	if _, err := Decode("cyclonedx-json", []byte(body), nodes); !errors.Is(err, ErrLimit) {
		t.Fatalf("node cap: %v", err)
	}
}

func TestStrictJSONEnvelopesAndShape(t *testing.T) {
	for _, body := range []string{
		`null`, `[]`, `{}`, `{"bomFormat":"CycloneDX","bomFormat":"CycloneDX"}`, `{"bomFormat":"CycloneDX","BOMFORMAT":"CycloneDX","specVersion":"1.6","components":[]}`,
		cdx(`null`, "", ""), cdx(`[null]`, "", ""), cdx(`[[]]`, "", ""), cdx(`[{}]`, "", ""), cdx(`[{"type":"library","name":"a","evidence":{"occurrences":[null]}}]`, "", ""),
		cdx(`[]`, "", `[{"ref":"a","dependsOn":null}]`), cdx(`[]`, "", `[{"ref":"a","dependsOn":[{}]}]`), cdx(`[]`, `{"tools":null}`, ""),
		cdx(`[]`, "", "") + `{}`, cdx(`[]`, "", "")[:20], strings.Replace(cdx(`[]`, "", ""), "1.6", "2.0", 1),
		`{"bomFormat":"CycloneDX","specVersion":"1.6","components":[],"extra":{"secret":1,"secret":2}}`,
		`{"bomFormat":"CycloneDX","specVersion":"1.6","components":[],"extra":"\ud800"}`,
	} {
		if _, err := Decode("cyclonedx-json", []byte(body), generous()); err == nil {
			t.Errorf("accepted invalid JSON: %s", body)
		}
	}
	body := cdx(`[]`, "", "")
	if _, err := Decode("cyclonedx-json", append([]byte{0xef, 0xbb, 0xbf}, []byte(body)...), generous()); err != nil {
		t.Fatalf("BOM: %v", err)
	}
	if _, err := Decode("cyclonedx-json", []byte(cdx("", `{"component":{"name":"app","type":"application"}}`, "")), generous()); err != nil {
		t.Fatalf("metadata-only inventory: %v", err)
	}
}

func TestConflictingIdentityHashesAndSafeLocations(t *testing.T) {
	hash1 := strings.Repeat("a", 64)
	hash2 := strings.Repeat("b", 64)
	cs := `[{"type":"library","name":"My_Package","version":"1","purl":"pkg:pypi/My.Package","hashes":[{"alg":"SHA-256","content":"` + hash1 + `"}],"evidence":{"occurrences":[{"location":"src/requirements.txt"},{"location":"https://user:secret@example/a"}]}},{"type":"library","name":"my-package","purl":"pkg:pypi/my-package@1","hashes":[{"alg":"SHA-256","content":"` + hash2 + `"}]}]`
	r := decode(t, cdx(cs, `{"tools":[{"name":"token=secret","version":"secret/path"}]}`, ""))
	if r.Components[0].PURL != "pkg:pypi/my-package@1" || !r.Components[0].Conflict || !r.Components[1].Conflict || !r.Components[0].InvalidLocation || !r.HasOccurrences || r.Generator != "" {
		t.Fatalf("missing qualifications: %+v", r)
	}
	encoded, _ := json.Marshal(r)
	if strings.Contains(string(encoded), "secret") {
		t.Fatal("sensitive report fields escaped")
	}
	if !reflect.DeepEqual(r.Components[0].Locations, []string{"src/requirements.txt"}) {
		t.Fatal("unsafe location retained")
	}
}

func TestSyftNativeDirectionAndSchema(t *testing.T) {
	body := `{"schema":{"version":"16.1.10"},"descriptor":{"name":"syft","version":"1.52.0"},"source":{"id":"source-secret","type":"directory"},"artifacts":[{"id":"a","name":"a","version":"1","type":"npm","purl":"pkg:npm/a@1","locations":[{"path":"/web/package.json"}]},{"id":"b","name":"b","type":"npm","purl":"pkg:npm/b@1"}],"artifactRelationships":[{"parent":"a","child":"source-secret","type":"dependency-of"},{"parent":"b","child":"a","type":"dependency-of"}]}`
	r, err := Decode("syft-json", []byte(body), generous())
	if err != nil {
		t.Fatal(err)
	}
	got, complete := r.Reach(0, generous())
	if complete || !reflect.DeepEqual(got, []Reachable{{1, 1}, {2, 2}}) {
		t.Fatalf("direction or missing leaf qualification: %+v %v", got, complete)
	}
	if r.Generator != "syft" || r.SpecVersion != "16.1.10" || !reflect.DeepEqual(r.Components[1].Locations, []string{"web/package.json"}) {
		t.Fatalf("native metadata: %+v", r)
	}
	if _, err := Decode("syft-json", []byte(strings.Replace(body, "16.1.10", "17.0.0", 1)), generous()); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("schema: %v", err)
	}
}

func TestGeneratorsBothToolsShapes(t *testing.T) {
	for _, tools := range []string{`[{"name":"generator","version":"1"}]`, `{"components":[{"type":"application","name":"generator","version":"1"}]}`} {
		r := decode(t, cdx(`[]`, `{"tools":`+tools+`}`, ""))
		if r.Generator != "generator" || r.GeneratorVersion != "1" {
			t.Fatalf("generator: %+v", r)
		}
	}
	r := decode(t, cdx(`[]`, `{"tools":[{"name":"CycloneDX Maven plugin","version":"1.2.3"}]}`, ""))
	if r.Generator != "CycloneDX Maven plugin" {
		t.Fatal("safe producer spaces withheld")
	}
}

func TestPinnedProducerFixtures(t *testing.T) {
	for _, tc := range []struct{ kind, filename string }{
		{"syft-json", "../../tests/packageevidence/fixtures/syft-1.52.0.json"},
		{"syft-json", "../../tests/syft-oracle/fixtures/go-single.syft.json"},
		{"syft-json", "../../tests/syft-oracle/fixtures/multi.syft.json"},
		{"cyclonedx-json", "../providerjoin/testdata/cyclonedx/generator-a-1.5.json"},
		{"cyclonedx-json", "../providerjoin/testdata/cyclonedx/generator-b-1.6.json"},
	} {
		t.Run(tc.filename, func(t *testing.T) {
			data, err := os.ReadFile(tc.filename)
			if err != nil {
				t.Fatal(err)
			}
			r, err := Decode(tc.kind, data, generous())
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Components) == 0 || r.Generator == "" {
				t.Fatalf("producer inventory missing: %+v", r)
			}
		})
	}
}

func TestSyftNestedAccessPathAndWithheldPaths(t *testing.T) {
	body := `{"descriptor":{"name":"syft"},"source":{"type":"directory"},"artifacts":[{"id":"a","name":"a","type":"java-archive","purl":"pkg:maven/g/a@1","locations":[{"path":"/lib/a.jar!/inside/a.class","accessPath":"/lib/a.jar"},{"path":"/unrelated/file","accessPath":"/lib/a.jar"},{"path":"/../secret"},{"path":"/token=secret"},{"path":"/lib/%2e%2e/secret"}]}]}`
	r, err := Decode("syft-json", []byte(body), generous())
	if err != nil {
		t.Fatal(err)
	}
	if !r.Components[0].InvalidLocation || !reflect.DeepEqual(r.Components[0].Locations, []string{"lib/a.jar"}) {
		t.Fatalf("access path handling: %+v", r.Components[0])
	}
}

func TestReferencesScopedToEachReportAndStable(t *testing.T) {
	a := cdx("["+component("same", "a")+"]", "", `[{"ref":"same","dependsOn":[]}]`)
	b := cdx("["+component("same", "b")+"]", "", `[{"ref":"same","dependsOn":[]}]`)
	first := decode(t, a)
	second := decode(t, b)
	if first.DuplicateRefs != 0 || second.DuplicateRefs != 0 || first.Components[0].Key == second.Components[0].Key {
		t.Fatal("report-local identity coalesced")
	}
	one, _ := json.Marshal(first)
	again, _ := json.Marshal(decode(t, a))
	if string(one) != string(again) {
		t.Fatal("decode is nondeterministic")
	}
}

func TestOtherSafePURLTypesRemainInventoryIdentities(t *testing.T) {
	digestVersion := "sha256:" + strings.Repeat("a", 64)
	for _, purl := range []string{"pkg:oci/alpine@" + digestVersion, "pkg:docker/alpine@" + digestVersion, "pkg:deb/debian/curl@7.88.1?arch=amd64&distro=debian-12", "pkg:gem/rake@13.0.0"} {
		p, ecosystem, key, version, ok := NormalizePURL(purl)
		if !ok || p == "" || ecosystem == "" || key == "" || version == "" {
			t.Fatalf("safe other PURL lost: %s", purl)
		}
		cs, _ := json.Marshal([]map[string]string{{"type": "library", "name": key, "version": version, "purl": purl}})
		r := decode(t, cdx(string(cs), "", ""))
		if r.OpaqueNodes != 0 || r.Components[0].Conflict {
			t.Fatalf("other inventory identity poisoned package coverage: %+v", r.Components[0])
		}
	}
	for _, purl := range []string{"pkg:oci/alpine@sha256:secret", "pkg:docker/alpine@sha256:secret", "pkg:deb/debian/curl?arch=user%3Asecret%40host", "pkg:oci/alpine?repository_url=private.example/repository", "pkg:gem/rake?token=secret", "pkg:npm/a?arch=amd64"} {
		if _, _, _, _, ok := NormalizePURL(purl); ok {
			t.Fatalf("unsafe other PURL accepted: %s", purl)
		}
	}
	r := decode(t, cdx(`[{"name":"a","type":"library","purl":"pkg:maven/g/a@1?type=jar"},{"name":"a","type":"library","purl":"pkg:maven/g/a@1"}]`, "", ""))
	if r.Components[0].PURL != r.Components[1].PURL {
		t.Fatal("default Maven jar did not canonicalize")
	}
}

func FuzzDecode(f *testing.F) {
	f.Add(cdx("["+component("a", "a")+"]", "", `[{"ref":"a","dependsOn":[]}]`))
	f.Add(`{"descriptor":{"name":"syft"},"artifacts":[]}`)
	f.Fuzz(func(t *testing.T, body string) {
		if len(body) > 1<<16 {
			t.Skip()
		}
		for _, kind := range []string{"cyclonedx-json", "syft-json"} {
			b := &Budget{Components: 20, Edges: 30, Visits: 100, Nodes: 1000}
			r, err := Decode(kind, []byte(body), b)
			if err != nil {
				continue
			}
			if len(r.Components) > 20 || r.Edges > 30 {
				t.Fatal("budget exceeded")
			}
			if len(r.Components) > 0 {
				_, _ = r.Reach(0, b)
			}
			if b.Components < 0 || b.Edges < 0 || b.Visits < 0 || b.Nodes < 0 {
				t.Fatal("negative counter")
			}
		}
	})
}

func TestCredentialMarkersAreWithheldAcrossSafeFields(t *testing.T) {
	for _, secret := range []string{"ghp_exampletoken", "github_pat_exampletoken", "glpat-exampletoken", "xoxb-exampletoken", "npm_exampletoken", "sk-exampletoken"} {
		t.Run(secret, func(t *testing.T) {
			for _, purl := range []string{"pkg:npm/%40" + secret + "/a@1", "pkg:npm/a@" + secret, "pkg:maven/" + secret + "/a@1", "pkg:maven/g/a@1?classifier=" + secret, "pkg:deb/debian/a@1?arch=" + secret} {
				if _, _, _, _, ok := NormalizePURL(purl); ok {
					t.Fatalf("credential identity accepted: %s", purl)
				}
			}
			components, _ := json.Marshal([]any{map[string]any{"type": "library", "name": "a", "purl": "pkg:npm/a@1", "version": secret, "evidence": map[string]any{"occurrences": []any{map[string]string{"location": "src/" + secret + "/package.json"}}}}})
			metadata, _ := json.Marshal(map[string]any{"tools": []map[string]string{{"name": secret, "version": secret}}})
			r := decode(t, cdx(string(components), string(metadata), ""))
			encoded, _ := json.Marshal(r)
			if strings.Contains(string(encoded), secret) || r.Generator != "" || r.GeneratorVersion != "" || !r.Components[0].Conflict || !r.Components[0].InvalidLocation {
				t.Fatalf("credential evidence escaped qualification: %s", encoded)
			}
		})
	}
}

func TestTraversalBudgetCountsOnlyActualOmission(t *testing.T) {
	r := decode(t, cdx("["+component("a", "a")+","+component("b", "b")+"]", "", `[{"ref":"a","dependsOn":["b"]},{"ref":"b","dependsOn":[]}]`))
	exact := generous()
	exact.Visits = 3
	reached, complete := r.Reach(0, exact)
	if !complete || len(reached) != 1 || exact.Visits != 0 || exact.OmittedTraversals != 0 {
		t.Fatalf("exact budget counted as omission: %+v %v %+v", reached, complete, exact)
	}
	partial := generous()
	partial.Visits = 2
	reached, complete = r.Reach(0, partial)
	if complete || len(reached) != 1 || partial.Visits != 0 || partial.OmittedTraversals != 1 {
		t.Fatalf("real omission not recorded: %+v %v %+v", reached, complete, partial)
	}
	missing := decode(t, cdx("["+component("a", "a")+"]", "", ""))
	exact = generous()
	exact.Visits = 1
	if _, complete = missing.Reach(0, exact); complete || exact.OmittedTraversals != 0 {
		t.Fatal("missing adjacency confused with budget omission")
	}
}

func TestSyftWithheldOccurrencesStillObserved(t *testing.T) {
	data := `{"descriptor":{"name":"syft"},"artifacts":[{"id":"a","name":"a","type":"npm","purl":"pkg:npm/a@1","locations":[{"path":"unrelated/package.json","accessPath":"lib/a.jar"}]}]}`
	r, err := Decode("syft-json", []byte(data), generous())
	if err != nil {
		t.Fatal(err)
	}
	if !r.HasOccurrences || !r.Components[0].InvalidLocation || len(r.Components[0].Locations) != 0 {
		t.Fatalf("observed unsafe paths became absent occurrences: %+v", r)
	}
}

func TestIdentityConflictsQualifyGraphBeforeAdjacency(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	cs := `[{"type":"library","name":"a","bom-ref":"a","purl":"pkg:npm/a@1","hashes":[{"alg":"SHA-256","content":"` + a + `"}]},{"type":"library","name":"a","bom-ref":"b","purl":"pkg:npm/a@1","hashes":[{"alg":"SHA-256","content":"` + b + `"}]}]`
	r := decode(t, cdx(cs, `{"component":{"type":"application","name":"root","bom-ref":"root"}}`, `[{"ref":"root","dependsOn":["a"]},{"ref":"a","dependsOn":[]},{"ref":"b","dependsOn":[]}]`))
	if _, complete := r.Reach(0, generous()); complete || r.UnresolvedRefs == 0 || !r.Components[1].Conflict || r.Components[1].Adjacency == "empty" {
		t.Fatalf("conflicting identity retained complete graph evidence: %+v", r)
	}
}

func TestMalformedEnvelopeIsNotUnsupportedVersion(t *testing.T) {
	for _, tc := range []struct{ kind, body string }{
		{"unknown", "{}"},
		{"cyclonedx-json", `{"specVersion":"1.7","components":[]}`},
		{"cyclonedx-json", `{"bomFormat":"CycloneDX","components":[]}`},
		{"cyclonedx-json", `{"bomFormat":"other","specVersion":"1.7","components":[]}`},
		{"syft-json", `{"descriptor":{"name":"syft"},"schema":{},"artifacts":[]}`},
	} {
		if _, err := Decode(tc.kind, []byte(tc.body), generous()); !errors.Is(err, ErrInvalid) {
			t.Errorf("expected invalid format for %s: %v", tc.body, err)
		}
	}
}

func TestMalformedProducerFields(t *testing.T) {
	for _, tc := range []struct{ kind, body string }{
		{"cyclonedx-json", cdx(`[{"type":" ","name":"a"}]`, "", "")},
		{"cyclonedx-json", cdx(`[{"type":null,"name":"a"}]`, "", "")},
		{"syft-json", `{"descriptor":{"name":"syft"},"artifacts":[{"id":"a","name":"a","type":42}]}`},
		{"syft-json", `{"descriptor":{"name":"syft"},"artifacts":[],"artifactRelationships":[{"parent":"a","child":"b","type":null}]}`},
		{"syft-json", `{"descriptor":{"name":"syft"},"artifacts":[],"source":{"id":"source","ID":"other"}}`},
	} {
		if _, err := Decode(tc.kind, []byte(tc.body), generous()); err == nil {
			t.Fatalf("malformed producer evidence accepted: %s", tc.body)
		}
	}
}

func TestSafeNumericEpochsRetainInventoryIdentity(t *testing.T) {
	for _, purl := range []string{"pkg:deb/debian/curl@1%3A7.88.1", "pkg:rpm/fedora/pkg@2%3A1.0-1"} {
		normalized, _, _, version, ok := NormalizePURL(purl)
		if !ok || normalized == "" || !strings.Contains(version, ":") {
			t.Fatalf("safe epoch discarded %s", purl)
		}
	}
	for _, purl := range []string{"pkg:deb/debian/curl@secret%3Aversion", "pkg:rpm/fedora/pkg@1%3Aghp_exampletoken"} {
		if _, _, _, _, ok := NormalizePURL(purl); ok {
			t.Fatalf("unsafe epoch accepted %s", purl)
		}
	}
}

func TestObservedOccurrencesSurviveComponentOmissions(t *testing.T) {
	cases := []struct{ kind, body string }{
		{"cyclonedx-json", cdx(`[{"type":"library","name":"a","purl":"pkg:npm/a@1"},{"type":"library","name":"b","evidence":{"occurrences":[{"location":"src/package.json"}]}}]`, "", "")},
		{"syft-json", `{"descriptor":{"name":"syft"},"artifacts":[{"id":"a","name":"a","type":"npm","purl":"pkg:npm/a@1"},{"id":"b","name":"b","type":"npm","locations":[{"path":"src/package.json"}]}]}`},
	}
	for _, tc := range cases {
		b := generous()
		b.Components = 1
		r, err := Decode(tc.kind, []byte(tc.body), b)
		if err != nil {
			t.Fatal(err)
		}
		if !r.HasOccurrences || r.OmittedComponents != 1 {
			t.Fatalf("omission erased occurrence fact: %+v", r)
		}
	}
}

func TestRejectMissingOccurrenceLocation(t *testing.T) {
	for _, occurrence := range []string{`{}`, `{"location":""}`} {
		body := cdx(`[{"name":"x","type":"library","evidence":{"occurrences":[`+occurrence+`]}}]`, "", "")
		if _, err := Decode("cyclonedx-json", []byte(body), generous()); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted invalid occurrence %s", occurrence)
		}
	}
}

func TestComponentIdentityUsesEcosystemGroupSemantics(t *testing.T) {
	const module = "pkg:golang/example.org/lib/v2@v2.3.4"
	for _, tc := range []struct {
		purl, group, name string
		conflict          bool
	}{
		{module, "example.org", "lib/v2", false},
		{module, "example.org/lib", "v2", false},
		{module, "", "example.org/lib/v2", false},
		{module, "", "v2", false},
		{module, "other.org", "v2", true},
		{module, "other.org", "example.org/lib/v2", true},
		{module, "example.org", "Lib/v2", true},
		{"pkg:pypi/requests@2.31.0", "other", "requests", true},
		{"pkg:nuget/Example.Core@1", "other", "example.core", true},
		{"pkg:cargo/my-crate@1", "other", "my_crate", true},
		{"pkg:pypi/some-pkg@1", "", "Some._Pkg", false},
		{"pkg:nuget/Example.Core@1", "", "example.core", false},
		{"pkg:cargo/my-crate@1", "", "my_crate", false},
		{"pkg:npm/%40org/lib@1", "@org", "lib", false},
		{"pkg:npm/%40org/lib@1", "@other", "lib", true},
		{"pkg:maven/g/lib@1", "g", "lib", false},
		{"pkg:maven/g/lib@1", "other", "lib", true},
	} {
		cs, _ := json.Marshal([]map[string]string{{"type": "library", "name": tc.name, "group": tc.group, "purl": tc.purl}})
		r := decode(t, cdx(string(cs), "", ""))
		if c := r.Components[0]; c.Conflict != tc.conflict || c.PURL == "" || c.Key == "" {
			t.Errorf("identity %+v: %+v", tc, c)
		}
	}
}

func TestServiceAndScopedGenerators(t *testing.T) {
	for _, tc := range []struct{ tools, name, version string }{
		{`{"services":[{"name":"snyk-saas","version":"2026.1"}]}`, "snyk-saas", "2026.1"},
		{`{"components":[{"type":"application","name":"@cyclonedx/cdxgen","version":"11.0.0"}]}`, "@cyclonedx/cdxgen", "11.0.0"},
		{`{"components":[{"type":"application","group":"@cyclonedx","name":"cdxgen","version":"11.0.0"}]}`, "@cyclonedx/cdxgen", "11.0.0"},
		{`[{"name":"@cyclonedx/cdxgen","version":"11.0.0"}]`, "@cyclonedx/cdxgen", "11.0.0"},
		{`{"components":[{"type":"application","name":"tool"}],"services":[{"name":"tool"}]}`, "tool", ""},
		{`{"components":[{"type":"application","name":"tool"}],"services":[{"name":"other"}]}`, "multiple", ""},
		{`{"services":[{"name":"@org/tool","version":"ghp_exampletoken"}]}`, "@org/tool", ""},
	} {
		r := decode(t, cdx("[]", `{"tools":`+tc.tools+`}`, ""))
		if r.Generator != tc.name || r.GeneratorVersion != tc.version || len(r.Components) != 0 {
			t.Errorf("tools %s: %q %q, %d components", tc.tools, r.Generator, r.GeneratorVersion, len(r.Components))
		}
	}
}

func TestGeneratorInputBoundaries(t *testing.T) {
	for _, fields := range []string{`"name":42`, `"Name":"spoof"`, `"name":"tool","version":null`, `"name":"tool","group":[]`, `"version":"1"`} {
		doc := cdx("[]", `{"tools":{"services":[{`+fields+`}]}}`, "")
		if _, err := Decode("cyclonedx-json", []byte(doc), generous()); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted malformed service: %s", fields)
		}
	}
	for _, tc := range []struct{ group, name string }{
		{"", "@org/../secret"}, {"", "@org/part..name"}, {"", "@org/user:pw@host"}, {"", "@org/foo%2fsecret"},
		{"", "@org/ghp_exampletoken"}, {"", "@github_pat_exampletoken/tool"}, {"", "@org/unsafe\nname"}, {"", "@org/https://example.org/tool"},
		{"", "@org/" + strings.Repeat("x", 252)}, {"@ghp_exampletoken", "tool"}, {"@org", "npm_exampletoken"}, {"@org", "@other/tool"},
	} {
		metadata, _ := json.Marshal(map[string]any{"tools": map[string]any{"components": []map[string]string{{"type": "application", "name": tc.name, "group": tc.group, "version": "1"}}}})
		r := decode(t, cdx("[]", string(metadata), ""))
		if r.Generator != "" || r.GeneratorVersion != "" {
			t.Errorf("unsafe producer retained: %q %q", r.Generator, r.GeneratorVersion)
		}
	}
}

func TestCycloneDX17AndOpaqueComponents(t *testing.T) {
	const components = `[{"type":"platform","name":"a","purl":"pkg:npm/a@1","scope":"optional"},
	{"type":"cryptographic-asset","name":"b","purl":"pkg:npm/b@1","scope":"required"},
	{"type":"password=SECRET","name":"new","bom-ref":"n","purl":"pkg:npm/new@1","scope":"excluded",
	"components":[{"type":"library","name":"child","purl":"pkg:npm/child@1"}]}]`
	doc := cdx(components, "", "")
	old := decode(t, doc)
	r := decode(t, strings.Replace(doc, "1.6", "1.7", 1))
	if r.SpecVersion != "1.7" || !reflect.DeepEqual(r.Components, old.Components) {
		t.Fatal("1.7 facts differ from 1.6")
	}
	if len(r.Components) != 4 || r.Components[0].Kind != "platform" || r.Components[0].Scope != "optional" ||
		r.Components[1].Kind != "cryptographic-asset" || r.Components[1].Scope != "required" ||
		r.Components[3].Key != "child" || r.OpaqueNodes != 1 {
		t.Fatalf("lost component facts: %+v", r)
	}
	unknown := r.Components[2]
	if unknown.Kind != "opaque" || unknown.Key != "" || unknown.PURL != "" || unknown.Scope != "excluded" || unknown.RefSHA256 != digest("n") {
		t.Fatalf("unknown type gained a comparable identity or lost reference: %+v", unknown)
	}
}

func TestStrictCompositionAndScope(t *testing.T) {
	for _, value := range []string{`null`, `{}`, `[null]`, `[{}]`, `[{"Aggregate":"complete"}]`,
		`[{"aggregate":"complete","Aggregate":"incomplete"}]`, `[{"aggregate":true}]`,
		`[{"aggregate":"unknown","dependencies":[{}]}]`, `[{"aggregate":""}]`} {
		body := strings.TrimSuffix(cdx("[]", "", ""), "}") + `,"compositions":` + value + "}"
		if _, err := Decode("cyclonedx-json", []byte(body), generous()); !errors.Is(err, ErrInvalid) {
			t.Errorf("invalid compositions accepted: %s", value)
		}
	}
	for _, value := range []string{`null`, `""`, `[]`, `"unknown"`, `"excluded","Scope":"required"`} {
		body := cdx(`[{"type":"library","name":"lib","scope":`+value+`}]`, "", "")
		if _, err := Decode("cyclonedx-json", []byte(body), generous()); !errors.Is(err, ErrInvalid) {
			t.Errorf("invalid scope accepted: %s", value)
		}
	}
}

// A later revision can add a value. It must limit the report, not reject it.
func TestUnknownCompositionAggregate(t *testing.T) {
	body := strings.TrimSuffix(cdx(`[{"type":"library","name":"a","purl":"pkg:npm/a@1"}]`, "", ""), "}") + `,"compositions":[{"aggregate":"complete"},{"aggregate":"password=SECRET"}]}`
	r := decode(t, body)
	if len(r.Components) != 1 || !reflect.DeepEqual(r.CompositionAggregates, []string{"complete"}) ||
		!slices.Contains(r.Reasons, "composition_incomplete") || !slices.Contains(r.Reasons, "unsupported_composition_aggregate") {
		t.Fatalf("unexpected composition evidence: %+v", r)
	}
	if strings.Contains(fmt.Sprintf("%+v", r), "SECRET") {
		t.Fatal("aggregate text retained")
	}
}

func TestSyft16SchemaCompatibility(t *testing.T) {
	const report = `{"descriptor":{"name":"syft"},"schema":{"version":"VERSION"},"artifacts":[{"id":"1","name":"a","type":"npm","purl":"pkg:npm/a@1"}]}`
	for _, version := range []string{"16.0.0", "16.1.9", "16.1.10", "16.1.11", "16.2.0", "16.10.10"} {
		r, err := Decode("syft-json", []byte(strings.Replace(report, "VERSION", version, 1)), generous())
		if err != nil || r.SpecVersion != version || len(r.Components) != 1 || r.Components[0].Key != "a" {
			t.Fatalf("schema %s: %v %+v", version, err, r)
		}
		reasons := []string{"report_schema_untested"}
		if version == "16.1.10" {
			reasons = []string{}
		}
		if !reflect.DeepEqual(r.Reasons, reasons) || r.UntestedRevision == strings.HasPrefix(version, "16.1.") {
			t.Errorf("schema %s: reasons %v, untested revision %v", version, r.Reasons, r.UntestedRevision)
		}
	}
	for _, version := range []string{"15.1.10", "17.0.0", "16.", "16.1", "16.1.0-rc", "16.2.00", "16.1.2.3", "16.1." + strings.Repeat("2", 130)} {
		if _, err := Decode("syft-json", []byte(strings.Replace(report, "VERSION", version, 1)), generous()); !errors.Is(err, ErrUnsupported) {
			t.Errorf("unsupported schema %s: %v", version, err)
		}
	}
	bad := strings.Replace(strings.Replace(report, "VERSION", "16.2.0", 1), `"id":"1"`, `"id":1`, 1)
	if _, err := Decode("syft-json", []byte(bad), generous()); !errors.Is(err, ErrInvalid) {
		t.Errorf("schema compatibility relaxed shape checks: %v", err)
	}
}

func TestGoModulePURLQualifiers(t *testing.T) {
	const base = "pkg:golang/example.org/lib@v1.2.3"
	for _, tc := range []struct{ query, canonical string }{
		{"goarch=386", "goarch=386"},
		{"goos=windows", "goos=windows"},
		{"goos=linux&type=module&goarch=amd64", "goarch=amd64&goos=linux"},
	} {
		purl, eco, key, version, ok := NormalizePURL(base + "?" + tc.query)
		if !ok || purl != base+"?"+tc.canonical || eco != "golang" || key != "example.org/lib" || version != "v1.2.3" {
			t.Errorf("lost module identity for %s: %s", tc.query, purl)
		}
	}
	for _, query := range []string{"goos=", "goarch", "goarch=amd64&goarch=arm64", "goos=linux&goos=linux", "type=package",
		"type=module&type=module", "type=module&token=SECRET", "goos=ghp_secret", "goarch=abc%2Fsecret",
		"goarch=abc=token", "goos=linux&arch=arm64", "goarch=https://example.org"} {
		if _, _, _, _, ok := NormalizePURL(base + "?" + query); ok {
			t.Errorf("unexpected qualifier accepted: %s", query)
		}
	}
}

func TestGraphEcosystemsIncludeBothEndpoints(t *testing.T) {
	body := cdx(`[{"type":"library","name":"a","bom-ref":"a","purl":"pkg:npm/a@1"},
	{"type":"library","name":"b","bom-ref":"b","purl":"pkg:golang/b@v1.0.0"},
	{"type":"library","name":"c","bom-ref":"c","purl":"pkg:pypi/c@1"}]`, "", `[{"ref":"a","dependsOn":["absent","b"]}]`)
	b := generous()
	b.Edges = 1
	r, err := Decode("cyclonedx-json", []byte(body), b)
	if err != nil || !reflect.DeepEqual(r.GraphEcosystems, map[string]bool{"npm": true, "golang": true}) {
		t.Fatalf("lost endpoints or included an unrelated ecosystem: %+v %v", r, err)
	}
}
