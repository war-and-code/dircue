package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/internal/reportdiff"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestFormatsCommandsAndComparison(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{"data.xml": "<records><record/></records>", "package.json": `{"name":"example"}`} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var standalone *profile.Report
	for _, args := range [][]string{{"analyze", "formats"}, {"analyze", "all", "--formats"}, {"analyze", "all", "--formats", "--declarations", "--discovery", "--graph"}} {
		var out, stderr bytes.Buffer
		if err := Execute(context.Background(), append(args, "--json", root), &out, &stderr); err != nil {
			t.Fatal(err)
		}
		var p profile.Report
		if err := json.Unmarshal(out.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		if p.SchemaVersion != "1.5.0" || p.Formats == nil || p.Formats.Coverage.InspectedFiles != 2 || stderr.Len() != 0 {
			t.Fatalf("unexpected report: %s; stderr %s", out.String(), stderr.String())
		}
		s, err := reportdiff.Load(bytes.NewReader(out.Bytes()))
		if err != nil {
			t.Fatalf("actual report failed import: %v", err)
		}
		compared, err := reportdiff.Compare(s, s)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, m := range compared.Modules {
			if m.Name == "formats" {
				found = true
				if m.Status != "unchanged" || m.Counts.Changed != 0 {
					t.Fatalf("self-comparison changed: %+v", m)
				}
			}
		}
		if !found {
			t.Fatal("formats comparison missing")
		}
		if standalone == nil {
			standalone = &p
			if len(p.Languages) != 0 || p.Declarations != nil {
				t.Fatal("standalone format inspection ran other profilers")
			}
		} else {
			a, _ := json.Marshal(standalone.Formats)
			b, _ := json.Marshal(p.Formats)
			if !bytes.Equal(a, b) {
				t.Fatal("combined format evidence differs")
			}
		}
	}
	var out, stderr bytes.Buffer
	if err := Execute(context.Background(), []string{"analyze", "formats", root}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "complete_validation") || !strings.Contains(out.String(), "Inspected 2 of 2") {
		t.Fatal(out.String())
	}
}

func TestContentOptionsStayExplicit(t *testing.T) {
	for _, args := range [][]string{{"--formats"}, {"--hotspots"}, {"analyze", "all", "--hotspots"}, {"analyze", "discovery", "--formats"}} {
		var out, stderr bytes.Buffer
		if err := Execute(context.Background(), args, &out, &stderr); err == nil || out.Len() != 0 {
			t.Fatalf("unexpected success/output for %v", args)
		}
	}
}

func TestContentRejectsInvalidSelections(t *testing.T) {
	for _, flag := range []string{"--tree=", "--rev=", "--source=", "--on-error=", "--top=101", "--top=0", "--suppress-names", "--max-file-bytes=-1"} {
		if out, _, err := invoke("analyze", "content", "--json", flag, t.TempDir()); err == nil || out != "" || !strings.Contains(err.Error(), strings.Split(flag, "=")[0]) {
			t.Errorf("%s: %s %v", flag, out, err)
		}
	}
}

func TestContentViewsAndMapBudgetReasons(t *testing.T) {
	root := t.TempDir()
	for name, data := range map[string]string{"test.jsonl": "{\"a\":123}\n", "bundle.pem": "-----BEGIN CERTIFICATE-----\n-----BEGIN PRIVATE KEY-----\n-----BEGIN PUBLIC KEY-----\n", "fake.jar": "PK\x03\x04", "a/package.json": "{}", "b/package.json": "{}", "a/.npmrc": "", "b/.npmrc": ""} {
		f := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(f), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	out, _, err := invoke("analyze", "content", "--shapes", "--artifacts", root)
	if err != nil || !strings.Contains(out, "records=1") || !strings.Contains(out, "fake.jar") {
		t.Fatalf("%v: %s", err, out)
	}
	for _, forest := range []bool{false, true} {
		args := []string{"map", "--source", "directory", "--json", "--set", "declarations.documents=1", "--set", "registries.max_configurations=1", root}
		if forest {
			args = append(args, "--forest")
		}
		out, _, err = invoke(args...)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"pem_certificate", "pem_private_key", "pem_public_key", "declarations_npm_documents_limit", `"zip"`} {
			if !strings.Contains(out, want) {
				t.Errorf("forest=%t, missing %s", forest, want)
			}
		}
		if !strings.Contains(out, "registries_npm_max_configurations_per_ecosystem_limit") {
			t.Error("lost registry omission")
		}
	}
}

func TestExactEcosystemReadLimitPreservesResolution(t *testing.T) {
	for name, data := range map[string]string{"package.json": "{}", "pom.xml": "<project><artifactId>a</artifactId></project>"} {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		args := []string{"map", "--source", "directory", "--resolution-units", "--json", root}
		before, _, err := invoke(args...)
		if err != nil {
			t.Fatal(err)
		}
		got, _, err := invoke(append(args, "--set", "declarations.input_bytes="+strconv.Itoa(len(data)))...)
		if err != nil || !sameMapAnswer(t, got, before) || strings.Contains(got, "input_oversize") {
			t.Fatalf("exact-size %s changed the map: %v", name, err)
		}
	}
}

func TestSkippedReportsKeepConfiguredBudgets(t *testing.T) {
	out, _, err := invoke("analyze", "lockfiles", "--source", "directory", "--tree-size", "1", "--declarations-per-ecosystem", "7", "--lockfiles-per-ecosystem", "3", "--json", fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	var p profile.Report
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatal(err)
	}
	if p.Declarations == nil || !p.Declarations.EcosystemBudgets || p.Declarations.Limits.Documents != 7 || p.Lockfiles == nil || !p.Lockfiles.Limits.EcosystemPools || p.Lockfiles.Limits.Lockfiles != 3 || p.Lockfiles.Status != "skipped" {
		t.Fatal(out)
	}
}

func TestMapJavaArchivePrefixesAndPEM(t *testing.T) {
	root := t.TempDir()
	want := map[string]string{"bom.pem": "pem_private_key"}
	if err := os.WriteFile(filepath.Join(root, "bom.pem"), []byte("\xef\xbb\xbf-----BEGIN PRIVATE KEY-----\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for kind, marker := range map[string]string{"jar": "META-INF/MANIFEST.MF", "war": "WEB-INF/web.xml", "ear": "META-INF/application.xml"} {
		var b bytes.Buffer
		w := zip.NewWriter(&b)
		// The writer uses data descriptors for deflated entries. Include
		// two before the marker and put the index outside the 64 KiB prefix.
		for _, member := range []string{"first", "second", marker} {
			if _, err := w.Create(member); err != nil {
				t.Fatal(err)
			}
		}
		f, err := w.CreateHeader(&zip.FileHeader{Name: "payload", Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(make([]byte, 80<<10)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		name := "service." + kind
		if err := os.WriteFile(filepath.Join(root, name), b.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		want[name] = kind
	}
	out, _, err := invoke("map", "--source", "directory", "--json", root)
	if err != nil {
		t.Fatal(err)
	}
	var doc mapdoc.Document
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if err := mapdoc.Validate(doc); err != nil {
		t.Fatal(err)
	}
	for _, n := range doc.Nodes {
		for _, e := range n.Evidence {
			if format, ok := want[e.Path]; ok && n.Properties["format"] == format {
				delete(want, e.Path)
			}
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing format evidence for %v", want)
	}
}
