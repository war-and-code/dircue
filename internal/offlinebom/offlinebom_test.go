package offlinebom

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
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
		"pkg:npm/a?token=secret", "pkg:maven/g/a?repository_url=https://user:secret@host", "pkg:maven/g/a?type=jar&type=jar", "pkg:maven/g/a?type=jar&token=secret", "pkg:maven/g/a?type=%6aar", "pkg:npm/a#secret", "pkg:npm/a%2fb", "pkg:npm/a%252fb", "pkg:npm/../a", "pkg:npm/a@", "pkg:npm/a@https%3A%2F%2Fsecret", "pkg:nuget/name%3Asecret%40host", "pkg:pypi/token%3Dsecret", "pkg:npm/name\n", "pkg:maven/g/a%3Fsecret", "pkg:npm/name@1@2", "pkg:INVALID/name@1",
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

func TestMissingAndExplicitEmptyAreDistinct(t *testing.T) {
	for _, tc := range []struct {
		deps, state string
		complete    bool
	}{
		{"", "missing", false}, {`[{"ref":"a","dependsOn":[]}]`, "empty", true}, {`[{"ref":"a"}]`, "missing", false}, {`[{"ref":"a","provides":["other"]}]`, "missing", false},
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
	for _, purl := range []string{"pkg:oci/alpine@" + digestVersion, "pkg:deb/debian/curl@7.88.1?arch=amd64&distro=debian-12", "pkg:gem/rake@13.0.0"} {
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
	for _, purl := range []string{"pkg:oci/alpine@sha256:secret", "pkg:deb/debian/curl?arch=user%3Asecret%40host", "pkg:oci/alpine?repository_url=private.example/repository", "pkg:gem/rake?token=secret", "pkg:npm/a?arch=amd64"} {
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
