package providerjoin

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/packageevidence"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestArchiveLocationUsesOuterFile(t *testing.T) {
	root := mapdoc.NewNode(mapdoc.NodeComponent, []string{"service"}, "service")
	for _, tc := range []struct {
		nested, outer string
		valid         bool
	}{
		{"service/app.jar/META-INF/maven/g/a/pom.xml", "service/app.jar", true},
		{"./service/app.jar/META-INF/x", "./service/app.jar", true},
		{"service/app.war!/WEB-INF/lib/a.jar", "service/app.war", true},
		{"/service/app.ear/META-INF/x", "/service/app.ear", true},
		{"service/app.jar", "service/app.jar", true},
		{"service/app.jar/../other", "service/app.jar", false},
		{"service/app.jar/%2e%2e/other", "service/app.jar", false},
		{"service/app.jar!/", "service/app.jar", false},
		{"service/app.jar2/path", "service/app.jar", false},
		{"service/file.txt/path", "service/file.txt", false},
		{"service/app.jar/x", "service/other.jar", false},
		{"service/app.jar/x", "service/../service/app.jar", false},
		{"service/app.jar/x?token=canary", "service/app.jar", false},
	} {
		location := map[string]string{"path": tc.nested, "accessPath": tc.outer}
		body, err := json.Marshal(map[string]any{
			"source":    map[string]string{"type": "directory"},
			"artifacts": []any{map[string]any{"name": "x", "locations": []any{location}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		r, err := ingestSyft(body, Input{Nodes: []mapdoc.Node{root}}, 20, "x")
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, e := range r.Edges {
			if e.Discriminator == "provider_location" {
				paths = append(paths, e.Evidence[0].Path)
			}
		}
		if (len(paths) > 0) != tc.valid {
			t.Errorf("%q: edges %v", tc.nested, paths)
		}
		if tc.valid && len(paths) > 0 && paths[0] != strings.TrimPrefix(strings.TrimPrefix(tc.outer, "/"), "./") {
			t.Errorf("%q yielded %q", tc.nested, paths[0])
		}
	}
}

func TestOccurrenceOwnersMixedUnownedAndAmbiguous(t *testing.T) {
	idx := packageevidence.OwnerIndex{}
	idx.Add("a", "A")
	got, complete := occurrenceOwners(idx, []string{"a/pom.xml", "outside/file"})
	if !complete || len(got["A"]) != 1 {
		t.Fatalf("mixed paths %v %v", got, complete)
	}
	idx.Add("dup", "A")
	idx.Add("dup", "B")
	_, complete = occurrenceOwners(idx, []string{"a/pom.xml", "dup/file"})
	if complete {
		t.Fatal("ambiguous path accepted")
	}
	_, complete = occurrenceOwners(idx, []string{"outside/file"})
	if complete {
		t.Fatal("entirely unowned accepted")
	}
}

func TestNonMavenDigestPURLCoordinates(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, tc := range []struct{ raw, want string }{
		{"pkg:docker/library/ubuntu@sha256:" + digest + "?repository_url=https://user:canary@host", "pkg:docker/library/ubuntu"},
		{"pkg:oci/alpine@sha256%3A" + digest + "?arch=amd64", "pkg:oci/alpine"},
		{"pkg:oci/alpine@sha256:0123456789abcdef", "pkg:oci/alpine"},
		{"pkg:oci/alpine@sha1%3A0123", "pkg:oci/alpine"},
		{"pkg:oci/alpine@md5:0123", "pkg:oci/alpine"},
		{"pkg:oci/alpine@sha384%3A0123", "pkg:oci/alpine"},
		{"pkg:oci/alpine@sha512:0123", "pkg:oci/alpine"},
		{"pkg:oci/user:canary@sha256:" + digest, ""},
		{"pkg:oci/user%253Acanary@sha256:" + digest, ""},
		{"pkg:maven/g/a@sha256:0123", ""},
		{"pkg:oci/image@sha256:", ""},
		{"pkg:oci/image@sha256:" + strings.Repeat("b", 129), ""},
		{"pkg:oci/image@sha256:canary", ""},
		{"pkg:oci/image@sha256%253A" + digest, ""},
	} {
		if got := packageURL(tc.raw); got != tc.want {
			t.Errorf("%s => %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestMixedOccurrencesRetainDefiniteOwner(t *testing.T) {
	root := mapdoc.NewNode(mapdoc.NodeComponent, []string{"service"}, "service")
	for _, tc := range []struct {
		kind, body string
		ingest     func([]byte, Input, int, string) (Result, error)
	}{
		{"syft", `{"artifacts":[{"name":"x","locations":[{"path":"service/pom.xml"},{"path":"external/file"}]}]}`, ingestSyft},
		{"cyclonedx", `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[
			{"name":"x","evidence":{"occurrences":[{"location":"service/pom.xml"},{"location":"external/file"}]}}]}`, ingestCycloneDX},
	} {
		r, err := tc.ingest([]byte(tc.body), Input{Nodes: []mapdoc.Node{root}}, 20, "x")
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(r.Nodes[1].Coverage.Reasons, "component_unassigned") {
			t.Fatalf("%s: mixed paths marked unassigned", tc.kind)
		}
		if !slices.ContainsFunc(r.Edges, func(e mapdoc.Edge) bool {
			return e.Discriminator == "provider_location" && e.To == root.ID
		}) {
			t.Fatalf("%s: owner missing", tc.kind)
		}
		// A producer's explicit "." cannot be distinguished from the
		// synthetic map root after normalization. Preserve that uncertainty.
		body := strings.Replace(tc.body, "external/file", ".", 1)
		r, err = tc.ingest([]byte(body), Input{Nodes: []mapdoc.Node{root}}, 20, "x")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(r.Nodes[1].Coverage.Reasons, "component_location_withheld_or_unconfined") {
			t.Fatalf("%s: root-only location lost", tc.kind)
		}
	}
}
