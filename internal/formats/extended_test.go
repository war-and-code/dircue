package formats

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"testing"
)

func TestExtendedSignatures(t *testing.T) {
	for _, tc := range []struct {
		format string
		bytes  []byte
	}{{"bzip2", []byte("BZh9")}, {"xz", []byte{0xfd, 0x37, 0x7a, 0x58, 0x5a, 0}}, {"zstd", []byte{0x28, 0xb5, 0x2f, 0xfd}}, {"rar", []byte{0x52, 0x61, 0x72, 0x21, 0x1a, 7, 1, 0}}, {"pem_private_key", []byte("-----BEGIN PRIVATE KEY-----\nsecret\n")}, {"pem_certificate", []byte("-----BEGIN CERTIFICATE-----\nanything\n")}} {
		o := inspect("file", tc.bytes, true)
		if !hasEvidence(o, tc.format, "signature_match") {
			t.Errorf("missing %s: %+v", tc.format, o)
		}
	}
	if hasEvidence(inspect("bad", []byte("BZh0"), true), "bzip2", "signature_match") {
		t.Fatal("invalid bzip2 header")
	}
	if !hasEvidence(inspect("oci-layout", nil, true), "oci_layout_marker", "extension_hint") {
		t.Fatal("empty marker not detected")
	}
}
func TestExtendedContainers(t *testing.T) {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	f, _ := zw.Create("first")
	f.Write([]byte("contents"))
	f, _ = zw.Create("META-INF/MANIFEST.MF")
	f.Write([]byte("Manifest-Version: 1.0\n"))
	zw.Close()
	if !hasEvidence(inspect("x.jar", b.Bytes(), true), "jar", "parsed_prefix") {
		t.Fatal("jar not detected")
	}
	if hasEvidence(inspect("x.zip", b.Bytes(), true), "jar", "parsed_prefix") {
		t.Fatal("non-jar extension treated as jar")
	}
	b.Reset()
	tw := tar.NewWriter(&b)
	tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0600, Size: 2})
	tw.Write([]byte("[]"))
	tw.Close()
	if !hasEvidence(inspect("x.tar", b.Bytes(), true), "docker_save", "parsed_prefix") {
		t.Fatal("tar manifest not detected")
	}
}

func TestEnterpriseJavaLayoutEvidence(t *testing.T) {
	for _, tc := range []struct{ kind, marker string }{{"war", "WEB-INF/web.xml"}, {"ear", "META-INF/application.xml"}} {
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		if _, err := z.Create(tc.marker); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if !hasEvidence(inspect("a."+tc.kind, b.Bytes(), true), tc.kind, "parsed_prefix") || hasEvidence(inspect("a.jar", b.Bytes(), true), "jar", "parsed_prefix") {
			t.Fatal(tc)
		}
	}
}

func TestCompleteJarRequiresCentralDirectory(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	if _, err := z.Create("META-INF/MANIFEST.MF"); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	data := b.Bytes()
	end := bytes.Index(data, []byte{'P', 'K', 1, 2})
	if end < 0 {
		t.Fatal("missing central directory")
	}
	if hasEvidence(inspect("x.jar", data[:end], true), "jar", "parsed_prefix") {
		t.Fatal("complete malformed zip classified as jar")
	}
	if !hasEvidence(inspect("x.jar", data[:end], false), "jar", "parsed_prefix") {
		t.Fatal("prefix header evidence missing")
	}
}

func TestDockerManifestRootPath(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{{"./manifest.json", true}, {"nested/manifest.json", false}} {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		if err := tw.WriteHeader(&tar.Header{Name: tc.name, Mode: 0600, Size: 2}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("[]")); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if got := hasEvidence(inspect("x.tar", b.Bytes(), true), "docker_save", "parsed_prefix"); got != tc.want {
			t.Errorf("%s: got %v", tc.name, got)
		}
	}
}

func TestZIPDescriptorPrefix(t *testing.T) {
	for _, tc := range []struct{ kind, marker string }{{"jar", "META-INF/MANIFEST.MF"}, {"war", "WEB-INF/web.xml"}, {"ear", "META-INF/application.xml"}} {
		t.Run(tc.kind, func(t *testing.T) {
			var b bytes.Buffer
			z := zip.NewWriter(&b)
			f, err := z.Create("first")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.Write([]byte("payload")); err != nil {
				t.Fatal(err)
			}
			if _, err = z.Create(tc.marker); err != nil {
				t.Fatal(err)
			}
			if err = z.Close(); err != nil {
				t.Fatal(err)
			}
			data := b.Bytes()
			descriptor := bytes.Index(data, []byte{'P', 'K', 7, 8})
			if descriptor < 0 {
				t.Fatal("missing descriptor")
			}
			if !hasEvidence(inspect("x."+tc.kind, data, false), tc.kind, "parsed_prefix") {
				t.Fatal("missing descriptor prefix evidence")
			}
			for _, offset := range []int{8, 16} {
				broken := bytes.Clone(data)
				broken[descriptor+offset] ^= 1
				if hasEvidence(inspect("x."+tc.kind, broken, false), tc.kind, "parsed_prefix") {
					t.Fatalf("accepted malformed descriptor at %d", offset)
				}
			}
			if hasEvidence(inspect("x."+tc.kind, data[:descriptor+15], false), tc.kind, "parsed_prefix") {
				t.Fatal("accepted truncated descriptor")
			}
		})
	}
}

func TestPEMLeadingBOM(t *testing.T) {
	data := []byte("\xef\xbb\xbf-----BEGIN PRIVATE KEY-----\r\nsecret\r\n")
	if !hasEvidence(inspect("bom.pem", data, true), "pem_private_key", "signature_match") {
		t.Fatal("missing BOM-prefixed PEM")
	}
	if hasEvidence(inspect("bom.pem", append([]byte("x"), data...), true), "pem_private_key", "signature_match") {
		t.Fatal("accepted non-leading BOM")
	}
}
