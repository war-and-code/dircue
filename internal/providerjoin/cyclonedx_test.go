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

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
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
	attachment := Attachment{Kind: "cyclonedx-json", Path: path}
	opts := Options{PackageAssertions: map[string]PackageAssertion{hash: {SourceTree: tree}}}
	for _, tc := range []struct {
		tree string
		want Binding
	}{{tree, BindingVerified}, {strings.Repeat("b", 40), BindingMismatch}} {
		result, err := Join(context.Background(), Input{Snapshot: Snapshot{Mode: "git", Tree: tc.tree}}, []Attachment{attachment}, opts)
		if err != nil {
			t.Fatal(err)
		}
		if result.Ledger[0].Binding != tc.want {
			t.Fatalf("binding %s want %s", result.Ledger[0].Binding, tc.want)
		}
	}
	if _, err := Join(context.Background(), Input{}, []Attachment{attachment, attachment}, opts); err == nil {
		t.Fatal("accepted ambiguous report hash")
	}
	opts.PackageAssertions = map[string]PackageAssertion{strings.Repeat("0", 64): {SourceTree: tree}}
	if _, err := Join(context.Background(), Input{}, []Attachment{attachment}, opts); err == nil {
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
	if packageURL(typed) != typed || cycloneIdentityConflict(typed, "demo", "1") {
		t.Fatal("literal Maven type lost")
	}
	if packageURL(typed+"&auth=abc") != typed {
		t.Fatal("undeclared qualifier not stripped")
	}
}

func TestCycloneDXDoesNotAttributeIncompleteOccurrences(t *testing.T) {
	root := mapdoc.NewNode(mapdoc.NodeComponent, []string{"service"}, "service")
	for _, tc := range []struct {
		name, body string
		limit      int
	}{
		{"invalid location", `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[{"name":"x","evidence":{"occurrences":[{"location":"service/pom.xml"},{"location":"../private"}]}}]}`, 10},
		{"truncated", `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[{"name":"x","evidence":{"occurrences":[{"location":"service/pom.xml"}]}},{"name":"y"}]}`, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := ingestCycloneDX([]byte(tc.body), Input{Nodes: []mapdoc.Node{root}}, tc.limit, "x")
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range r.Edges {
				if e.Discriminator == "provider_location" {
					t.Fatalf("unsafe attribution: %+v", e)
				}
			}
		})
	}
}

func TestSyftDoesNotAttributeAmbiguousLocations(t *testing.T) {
	a := mapdoc.NewNode(mapdoc.NodeComponent, []string{"a"}, "a")
	b := mapdoc.NewNode(mapdoc.NodeComponent, []string{"b"}, "b")
	for _, tc := range []struct{ name, locations string }{{"invalid", `{"path":"a/pom.xml"},{"path":"../private"}`}} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"artifacts":[{"name":"x","locations":[` + tc.locations + `]}]}`
			r, err := ingestSyft([]byte(body), Input{Nodes: []mapdoc.Node{a, b}}, 10, "x")
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range r.Edges {
				if e.Discriminator == "provider_location" {
					t.Fatalf("unsafe attribution: %+v", e)
				}
			}
		})
	}
}

func TestPackageOwnerRequiresUnambiguousActualLocation(t *testing.T) {
	root := mapdoc.NewNode(mapdoc.NodeComponent, []string{"."}, "root")
	for _, tc := range []struct {
		name      string
		nodes     []mapdoc.Node
		locations []string
		want      string
	}{
		{"root present", []mapdoc.Node{root}, []string{"pom.xml"}, root.ID},
		{"root missing", nil, []string{"pom.xml"}, ""},
		{"synthetic dot", []mapdoc.Node{root}, []string{"."}, ""},
		{"duplicate roots", []mapdoc.Node{root, mapdoc.NewNode(mapdoc.NodeComponent, []string{"."}, "other"), root}, []string{"pom.xml"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			owners, complete := occurrenceOwners(componentOwners(tc.nodes), tc.locations)
			if tc.want == "" {
				if complete || len(owners) != 0 {
					t.Fatalf("unexpected owners %v", owners)
				}
			} else if !complete || len(owners) != 1 || len(owners[tc.want]) != 1 {
				t.Fatalf("owners %v, want %q", owners, tc.want)
			}
		})
	}
}

func TestSyftConflictingMavenIdentityUnassigned(t *testing.T) {
	root := mapdoc.NewNode(mapdoc.NodeComponent, []string{"service"}, "service")
	for _, tc := range []struct {
		name, version string
		conflict      bool
	}{{"demo", "2", true}, {"wrong", "1", true}, {"Demo", "1", true}, {"demo", "1", false}, {"org.example:demo", "1", false}} {
		data, _ := json.Marshal(map[string]any{"artifacts": []any{map[string]any{"id": "x", "name": tc.name, "version": tc.version, "purl": "pkg:maven/org.example/demo@1", "locations": []any{map[string]string{"path": "service/pom.xml"}}}}})
		r, err := ingestSyft(data, Input{Nodes: []mapdoc.Node{root}}, 10, "x")
		if err != nil {
			t.Fatal(err)
		}
		conflict := strings.Contains(strings.Join(r.Nodes[1].Coverage.Reasons, ","), "conflicting_component_identity")
		attributed := false
		for _, e := range r.Edges {
			if e.Discriminator == "provider_location" {
				attributed = true
			}
		}
		if conflict != tc.conflict || attributed == tc.conflict {
			t.Fatalf("name %q version %q: conflict %v attributed %v", tc.name, tc.version, conflict, attributed)
		}
	}
	if syftMavenIdentityConflict("pkg:npm/demo@1", "wrong", "2") {
		t.Fatal("changed non-Maven behavior")
	}
	if !cycloneIdentityConflict("pkg:maven/org.example/demo@1", "Demo", "1") {
		t.Fatal("Maven name case ignored")
	}
}

func TestSyftDuplicateArtifactIDsRetainedUnassigned(t *testing.T) {
	a := mapdoc.NewNode(mapdoc.NodeComponent, []string{"a"}, "a")
	b := mapdoc.NewNode(mapdoc.NodeComponent, []string{"b"}, "b")
	for _, second := range []string{"a/pom.xml", "b/pom.xml"} {
		data, _ := json.Marshal(map[string]any{"artifacts": []any{map[string]any{"id": "same", "name": "demo", "purl": "pkg:maven/g/demo@1", "locations": []any{map[string]string{"path": "a/pom.xml"}}}, map[string]any{"id": "same", "name": "demo", "purl": "pkg:maven/g/demo@1", "locations": []any{map[string]string{"path": second}}}}})
		r, err := ingestSyft(data, Input{Nodes: []mapdoc.Node{a, b}}, 10, "x")
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Nodes) != 3 || r.Nodes[1].ID == r.Nodes[2].ID {
			t.Fatal("duplicate artifacts collapsed")
		}
		for _, n := range r.Nodes[1:] {
			if !strings.Contains(strings.Join(n.Coverage.Reasons, ","), "duplicate_component_reference") {
				t.Fatal("duplicate not qualified")
			}
		}
		for _, e := range r.Edges {
			if e.Discriminator == "provider_location" || strings.HasPrefix(e.Discriminator, "declared_requirement:") {
				t.Fatal("duplicate artifact attributed")
			}
		}
	}
	if !syftMavenTypeConflict("pkg:maven/g/demo@1", "npm") || syftMavenTypeConflict("pkg:maven/g/demo@1", "java-archive") {
		t.Fatal("Maven type compatibility")
	}
}

func TestSyftDistinctAttachmentsKeepSeparateArtifacts(t *testing.T) {
	data := []byte(`{"artifacts":[{"id":"same","name":"demo","purl":"pkg:maven/g/demo@1","locations":[{"path":"a/pom.xml"}]}]}`)
	a := mapdoc.NewNode(mapdoc.NodeComponent, []string{"a"}, "a")
	p := filepath.Join(t.TempDir(), "syft.json")
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other.json")
	if err := os.WriteFile(other, append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Join(context.Background(), Input{Nodes: []mapdoc.Node{a}}, []Attachment{{Kind: "syft-json", Path: p}, {Kind: "syft-json", Path: other}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, node := range r.Nodes {
		if node.Kind == mapdoc.NodePackage {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("got %d packages across 2 reports", n)
	}
}

func TestCycloneDXMavenGroupConflict(t *testing.T) {
	root := mapdoc.NewNode(mapdoc.NodeComponent, []string{"a"}, "a")
	for _, tc := range []struct {
		group    string
		conflict bool
	}{{"", false}, {"g", false}, {"G", true}, {"other", true}} {
		data, _ := json.Marshal(map[string]any{"bomFormat": "CycloneDX", "specVersion": "1.6", "components": []any{map[string]any{"name": "demo", "group": tc.group, "purl": "pkg:maven/g/demo@1", "evidence": map[string]any{"occurrences": []any{map[string]string{"location": "a/pom.xml"}}}}}})
		r, err := ingestCycloneDX(data, Input{Nodes: []mapdoc.Node{root}}, 10, "x")
		if err != nil {
			t.Fatal(err)
		}
		conflict := strings.Contains(strings.Join(r.Nodes[1].Coverage.Reasons, ","), "conflicting_component_identity")
		if conflict != tc.conflict {
			t.Fatalf("group %q conflict %v", tc.group, conflict)
		}
		for _, e := range r.Edges {
			if tc.conflict && e.Discriminator == "provider_location" {
				t.Fatal("conflicting group attributed")
			}
		}
	}
}

func TestCycloneDXWithheldIdentityUnassigned(t *testing.T) {
	root := mapdoc.NewNode(mapdoc.NodeComponent, []string{"a"}, "a")
	for _, field := range []string{"name", "version"} {
		component := map[string]any{"name": "demo", "version": "1", "purl": "pkg:maven/g/demo@1", "evidence": map[string]any{"occurrences": []any{map[string]string{"location": "a/pom.xml"}}}}
		component[field] = "https://user:secret-value@example.test"
		data, _ := json.Marshal(map[string]any{"bomFormat": "CycloneDX", "specVersion": "1.6", "components": []any{component}})
		r, err := ingestCycloneDX(data, Input{Nodes: []mapdoc.Node{root}}, 10, "x")
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range r.Edges {
			if e.Discriminator == "provider_location" {
				t.Fatal("withheld identity attributed")
			}
		}
		encoded, _ := json.Marshal(r)
		if strings.Contains(string(encoded), "secret-value") {
			t.Fatal("withheld identity leaked")
		}
	}
}

func TestSanitizedPackageURLs(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"pkg:maven/io.jsonwebtoken/jjwt-api@1?type=jar&repository_url=https://user:canary@example.test", "pkg:maven/io.jsonwebtoken/jjwt-api@1?type=jar"},
		{"pkg:deb/debian/openssl@3%3A1?arch=amd64&token=canary", "pkg:deb/debian/openssl"},
		{"pkg:golang/example.com/x@1#private-canary", "pkg:golang/example.com/x@1"},
		{"pkg:maven/g/a@1?type=jar&type=war", ""},
		{"pkg:maven/g/a@1?type=jar&TYPE=jar", ""},
		{"pkg:maven/g/a@1?classifier=", ""},
		{"pkg:maven/g/a@1?classifier=tests&vcs_url=https://private.example/repo", "pkg:maven/g/a@1?classifier=tests"},
		{"pkg:rpm/rhel/glibc@2.34?arch=x86_64&distro=rhel-9", "pkg:rpm/rhel/glibc@2.34"},
		{"pkg:apk/alpine/musl@1.2.4?arch=x86_64", "pkg:apk/alpine/musl@1.2.4"},
		{"pkg:maven/g/a@1?type=jar%26classifier=canary", ""},
		{"pkg:npm/user%3Acanary@host", ""},
	} {
		if got := packageURL(tc.input); got != tc.want {
			t.Errorf("packageURL(%q)=%q want %q", tc.input, got, tc.want)
		}
	}
	for _, name := range []string{"jjwt-token", "secretsmanager", "authorization-server"} {
		if safeCycloneField(name) != name {
			t.Errorf("rejected %q", name)
		}
	}
}

func TestMultipleOwnerOccurrenceEvidence(t *testing.T) {
	a := mapdoc.NewNode(mapdoc.NodeComponent, []string{"a"}, "a")
	b := mapdoc.NewNode(mapdoc.NodeComponent, []string{"b"}, "b")
	for _, tc := range []struct{ kind, body string }{
		{"cyclonedx", `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[{"name":"x","evidence":{"occurrences":[{"location":"a/pom.xml"},{"location":"b/pom.xml"}]}}]}`},
		{"syft", `{"artifacts":[{"name":"x","locations":[{"path":"a/pom.xml"},{"path":"b/pom.xml"}]}]}`},
	} {
		var r Result
		var err error
		if tc.kind == "syft" {
			r, err = ingestSyft([]byte(tc.body), Input{Nodes: []mapdoc.Node{a, b}}, 20, "x")
		} else {
			r, err = ingestCycloneDX([]byte(tc.body), Input{Nodes: []mapdoc.Node{a, b}}, 20, "x")
		}
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]string{}
		for _, e := range r.Edges {
			if e.Discriminator == "provider_location" {
				if len(e.Evidence) != 1 {
					t.Fatalf("bad evidence: %+v", e)
				}
				seen[e.To] = e.Evidence[0].Path
			}
		}
		if seen[a.ID] != "a/pom.xml" || seen[b.ID] != "b/pom.xml" {
			t.Fatalf("%s: %+v", tc.kind, seen)
		}
	}
}

func TestSyftIDsStableAcrossUnrelatedEdits(t *testing.T) {
	first := `{"artifacts":[{"id":"a","name":"a"},{"id":"b","name":"b"}]}`
	second := `{"artifacts":[{"id":"z","name":"z"},{"id":"a","name":"a"},{"id":"b","name":"b"}]}`
	a, _ := ingestSyft([]byte(first), Input{}, 20, "attachment:0")
	b, _ := ingestSyft([]byte(second), Input{}, 20, "attachment:0")
	if a.Nodes[1].ID != b.Nodes[2].ID || a.Nodes[2].ID != b.Nodes[3].ID {
		t.Fatal("unrelated edit changed package IDs")
	}
	c, _ := ingestSyft([]byte(first), Input{}, 20, "attachment:1")
	if a.Nodes[1].ID == c.Nodes[1].ID {
		t.Fatal("reports share package IDs")
	}
}

func TestCycloneDXNonMavenEpochDoesNotConflict(t *testing.T) {
	body := `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[{"type":"library","name":"openssl","version":"3:3.0.11","purl":"pkg:deb/debian/openssl@3%3A3.0.11?arch=amd64&distro=debian-12"}]}`
	r, err := ingestCycloneDX([]byte(body), Input{}, 20, "attachment:0")
	if err != nil {
		t.Fatal(err)
	}
	n := r.Nodes[1]
	if n.Properties["purl"] != "pkg:deb/debian/openssl" || strings.Contains(strings.Join(n.Coverage.Reasons, ","), "conflicting_component_identity") {
		t.Fatalf("epoch package: %+v", n)
	}
}

func TestSyftDuplicateProducerIDsRemainDistinct(t *testing.T) {
	body := `{"artifacts":[{"id":"same","name":"a"},{"id":"same","name":"b"},{"id":"same","name":"a"}]}`
	r, err := ingestSyft([]byte(body), Input{}, 20, "attachment:0")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, n := range r.Nodes[1:] {
		if seen[n.ID] {
			t.Fatalf("unsafe ID: %+v", n)
		}
		seen[n.ID] = true
		if !strings.Contains(strings.Join(n.Coverage.Reasons, ","), "duplicate_component_reference") {
			t.Fatal("missing duplicate reference reason")
		}
	}
}

func TestOccurrencePathsRejectEncodedTraversal(t *testing.T) {
	root := mapdoc.NewNode(mapdoc.NodeComponent, []string{"a"}, "a")
	for _, p := range []string{"a/%2e%2e/b/pom.xml", "a/%252e%252e/b/pom.xml", "a%2fb/pom.xml", "a/%2E/pom.xml", "a/%255cb/pom.xml"} {
		for _, kind := range []string{"cyclonedx", "syft"} {
			var body []byte
			var r Result
			var err error
			if kind == "cyclonedx" {
				body, _ = json.Marshal(map[string]any{"bomFormat": "CycloneDX", "specVersion": "1.6", "components": []any{map[string]any{"name": "x", "evidence": map[string]any{"occurrences": []any{map[string]string{"location": p}}}}}})
				r, err = ingestCycloneDX(body, Input{Nodes: []mapdoc.Node{root}}, 20, "x")
			} else {
				body, _ = json.Marshal(map[string]any{"artifacts": []any{map[string]any{"name": "x", "locations": []any{map[string]string{"path": p}}}}})
				r, err = ingestSyft(body, Input{Nodes: []mapdoc.Node{root}}, 20, "x")
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range r.Edges {
				if e.Discriminator == "provider_location" {
					t.Fatalf("%s accepted %q", kind, p)
				}
			}
			if !strings.Contains(strings.Join(r.Nodes[1].Coverage.Reasons, ","), "component_location_withheld_or_unconfined") {
				t.Fatalf("%s failed to qualify %q", kind, p)
			}
		}
	}
}

func TestSyftAccessPathMustAgree(t *testing.T) {
	root := mapdoc.NewNode(mapdoc.NodeComponent, []string{"a"}, "a")
	for _, tc := range []struct {
		access   string
		assigned bool
	}{
		{"a/pom.xml", true}, {"b/pom.xml", false}, {"a/pom.xml:inside.jar", false}, {"a/pom.xml%3Ainside.jar", false}, {"a/%2e%2e/b/pom.xml", false},
	} {
		body, _ := json.Marshal(map[string]any{"artifacts": []any{map[string]any{"name": "x", "locations": []any{map[string]string{"path": "a/pom.xml", "accessPath": tc.access}}}}})
		r, err := ingestSyft(body, Input{Nodes: []mapdoc.Node{root}}, 20, "x")
		if err != nil {
			t.Fatal(err)
		}
		assigned := false
		for _, e := range r.Edges {
			if e.Discriminator == "provider_location" {
				assigned = true
			}
		}
		if assigned != tc.assigned {
			t.Errorf("access %q: assigned %v", tc.access, assigned)
		}
	}
}

func TestGenericJavaArchivePURLDoesNotConflict(t *testing.T) {
	for _, tc := range []struct {
		purl, typ string
		conflict  bool
	}{
		{"pkg:generic/legacy@1", "java-archive", false},
		{"pkg:npm/x@1", "java-archive", true},
		{"pkg:maven/g/x@1", "npm", true},
		{"pkg:maven/g/x@1", "java-archive", false},
	} {
		if got := syftMavenTypeConflict(tc.purl, tc.typ); got != tc.conflict {
			t.Errorf("%s %s: conflict %v", tc.purl, tc.typ, got)
		}
	}
}
