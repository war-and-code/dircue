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
