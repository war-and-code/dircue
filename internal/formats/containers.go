package formats

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"encoding/binary"
	"io"
	"path"
	"strings"
)

// Inspect only headers in the selected prefix; do not expand archive payloads.
func inspectContainers(name string, data []byte, complete bool) []Evidence {
	out := []Evidence{}
	kind := strings.TrimPrefix(strings.ToLower(path.Ext(name)), ".")
	if (kind == "jar" || kind == "war" || kind == "ear") && bytes.HasPrefix(data, []byte{'P', 'K', 3, 4}) {
		matches := func(member string) bool {
			switch kind {
			case "war":
				return strings.HasPrefix(member, "WEB-INF/") && len(member) > len("WEB-INF/")
			case "ear":
				return member == "META-INF/application.xml"
			default:
				return member == "META-INF/MANIFEST.MF"
			}
		}
		if complete {
			if zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data))); err == nil && len(zr.File) <= 1024 {
				for _, f := range zr.File {
					if matches(f.Name) {
						out = append(out, Evidence{kind, "parsed_prefix", "zip_member_index_only"})
						break
					}
				}
			}
			// A complete ZIP needs an index. Local headers alone can
			// also occur in truncated or fabricated files.
			return out
		}
		off := 0
		for n := 0; n < 1024 && off+30 <= len(data); n++ {
			h := data[off:]
			if !bytes.Equal(h[:4], []byte{'P', 'K', 3, 4}) {
				break
			}
			flags := binary.LittleEndian.Uint16(h[6:8])
			size := uint64(binary.LittleEndian.Uint32(h[18:22]))
			nl := int(binary.LittleEndian.Uint16(h[26:28]))
			xl := int(binary.LittleEndian.Uint16(h[28:30]))
			start := off + 30 + nl + xl
			if start > len(data) {
				break
			}
			if matches(string(h[30 : 30+nl])) {
				out = append(out, Evidence{kind, "parsed_prefix", "zip_local_member_header_only"})
				break
			}
			if flags&8 != 0 {
				next, ok := zipDescriptorEnd(data, start)
				if !ok {
					break
				}
				off = next
			} else if size <= uint64(len(data)-start) {
				off = start + int(size)
			} else {
				break
			}
		}
	}
	if len(data) >= 262 && bytes.Equal(data[257:262], []byte("ustar")) {
		tr := tar.NewReader(bytes.NewReader(data))
		for n := 0; n < 1024; n++ {
			h, err := tr.Next()
			if err != nil {
				break
			}
			if (h.Name == "manifest.json" || h.Name == "./manifest.json") && h.Typeflag == tar.TypeReg {
				out = append(out, Evidence{"docker_save", "parsed_prefix", "root_manifest_tar_header_only"})
				break
			}
			if h.Size < 0 || h.Size > int64(len(data)) {
				break
			}
			_, err = io.CopyN(io.Discard, tr, h.Size)
			if err != nil {
				break
			}
		}
	}
	return out
}

// zipDescriptorEnd locates a signed 32-bit descriptor without expanding
// the member. Require both the measured compressed size and a following
// ZIP header so a stray signature in the payload cannot advance the scan.
func zipDescriptorEnd(data []byte, start int) (int, bool) {
	const descriptorSize = 16
	for pos := start; pos+descriptorSize+4 <= len(data); pos++ {
		i := bytes.Index(data[pos:], []byte{'P', 'K', 7, 8})
		if i < 0 {
			break
		}
		pos += i
		end := pos + descriptorSize
		if end+4 > len(data) {
			break
		}
		if uint64(binary.LittleEndian.Uint32(data[pos+8:])) != uint64(pos-start) {
			continue
		}
		switch string(data[end : end+4]) {
		case "PK\x03\x04", "PK\x01\x02":
			return end, true
		}
	}
	return 0, false
}

func inspectPEM(data []byte) []Evidence {
	// Fixed labels only, never expose PEM bodies or arbitrary header text.
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	out := []Evidence{}
	seen := map[string]bool{}
	if !bytes.Contains(data, []byte("-----BEGIN ")) {
		return nil
	}
	for l := range bytes.SplitSeq(data, []byte{'\n'}) {
		line := strings.TrimSuffix(string(l), "\r")
		var kind string
		switch line {
		case "-----BEGIN CERTIFICATE-----", "-----BEGIN TRUSTED CERTIFICATE-----", "-----BEGIN X509 CERTIFICATE-----":
			kind = "pem_certificate"
		case "-----BEGIN PRIVATE KEY-----", "-----BEGIN DSA PRIVATE KEY-----", "-----BEGIN RSA PRIVATE KEY-----", "-----BEGIN EC PRIVATE KEY-----", "-----BEGIN OPENSSH PRIVATE KEY-----", "-----BEGIN ENCRYPTED PRIVATE KEY-----":
			kind = "pem_private_key"
		case "-----BEGIN PUBLIC KEY-----", "-----BEGIN EC PUBLIC KEY-----", "-----BEGIN RSA PUBLIC KEY-----":
			kind = "pem_public_key"
		}
		if kind != "" && !seen[kind] {
			seen[kind] = true
			out = append(out, Evidence{kind, "signature_match", "pem_header_only"})
		}
	}
	return out
}
