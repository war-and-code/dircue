package artifacts

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"slices"
	"strings"
)

const maxZipEntries = 4096
const maxZipIndex = 2 << 20
const maxMetadataEntries = 128
const maxMetadataBytes = 64 << 10
const maxExpandedBytes = 1 << 20

// zipIndexBounds validates every central entry before archive/zip allocates an
// index. ZIP64, spanning, prefixed and noncontiguous directories are withheld.
func zipIndexBounds(b []byte) (int, bool) {
	start := len(b) - 22
	if start < 0 {
		return 0, false
	}
	lo := max(0, len(b)-22-65535)
	e := -1
	for i := start; i >= lo; i-- {
		if bytes.Equal(b[i:i+4], []byte{'P', 'K', 5, 6}) && i+22+int(binary.LittleEndian.Uint16(b[i+20:i+22])) == len(b) {
			e = i
			break
		}
	}
	if e < 0 {
		return 0, false
	}
	h := b[e:]
	if binary.LittleEndian.Uint16(h[4:6]) != 0 || binary.LittleEndian.Uint16(h[6:8]) != 0 {
		return 0, false
	}
	count := int(binary.LittleEndian.Uint16(h[10:12]))
	if count != int(binary.LittleEndian.Uint16(h[8:10])) || count > maxZipEntries {
		return 0, false
	}
	size := uint64(binary.LittleEndian.Uint32(h[12:16]))
	off := uint64(binary.LittleEndian.Uint32(h[16:20]))
	if size > maxZipIndex || off+size != uint64(e) || off > uint64(len(b)) {
		return 0, false
	}
	p := int(off)
	for i := 0; i < count; i++ {
		if p+46 > e || !bytes.Equal(b[p:p+4], []byte{'P', 'K', 1, 2}) {
			return 0, false
		}
		n := int(binary.LittleEndian.Uint16(b[p+28 : p+30]))
		x := int(binary.LittleEndian.Uint16(b[p+30 : p+32]))
		c := int(binary.LittleEndian.Uint16(b[p+32 : p+34]))
		if binary.LittleEndian.Uint16(b[p+34:p+36]) != 0 || binary.LittleEndian.Uint32(b[p+20:p+24]) == 0xffffffff || binary.LittleEndian.Uint32(b[p+24:p+28]) == 0xffffffff || binary.LittleEndian.Uint32(b[p+42:p+46]) == 0xffffffff {
			return 0, false
		}
		p += 46 + n + x + c
		if p > e {
			return 0, false
		}
	}
	return count, p == e
}
func inspectJar(ctx context.Context, b []byte, o *Observation) {
	count, ok := zipIndexBounds(b)
	if !ok {
		o.Status = "uninspected"
		o.Diagnostics = append(o.Diagnostics, "unsupported_or_invalid_zip_index")
		return
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil || len(z.File) != count {
		o.Status = "uninspected"
		o.Diagnostics = append(o.Diagnostics, "invalid_zip")
		return
	}
	seen := map[string]bool{}
	selected := 0
	expanded := 0
	manifest := 0
	web, enterprise := false, false
	o.Status = "complete"
	// Classify the entire bounded index independently of metadata admission.
	for _, f := range z.File {
		web = web || strings.HasPrefix(f.Name, "WEB-INF/") && len(f.Name) > len("WEB-INF/")
		enterprise = enterprise || f.Name == "META-INF/application.xml"
		if f.Name == "META-INF/MANIFEST.MF" {
			manifest++
		}
	}
	if manifest == 0 {
		o.Status = "unsupported"
		o.Diagnostics = append(o.Diagnostics, "jar_manifest_absent")
		return
	}
	hasMavenMetadata := false
	for _, f := range z.File {
		if ctx.Err() != nil {
			o.Status = "partial"
			o.Diagnostics = append(o.Diagnostics, "cancelled")
			return
		}
		kind := ""
		if f.Name == "META-INF/MANIFEST.MF" {
			kind = "manifest"
		} else if strings.HasPrefix(f.Name, "META-INF/maven/") && strings.HasSuffix(f.Name, "/pom.properties") {
			hasMavenMetadata = true
			if !validMavenPath(f.Name) {
				o.Status = "partial"
				if !slices.Contains(o.Diagnostics, "unsupported_maven_metadata_path") {
					o.Diagnostics = append(o.Diagnostics, "unsupported_maven_metadata_path")
				}
				continue
			}
			kind = "maven"
		}
		if kind == "" {
			continue
		}
		if seen[f.Name] {
			o.Status = "partial"
			o.Diagnostics = append(o.Diagnostics, "duplicate_metadata_entry")
		}
		seen[f.Name] = true

		selected++
		if selected > maxMetadataEntries {
			o.Status = "partial"
			o.Diagnostics = append(o.Diagnostics, "metadata_entry_limit")
			break
		}
		if f.UncompressedSize64 > maxMetadataBytes || f.CompressedSize64 > maxMetadataBytes || expanded+int(f.UncompressedSize64) > maxExpandedBytes || (f.Method != zip.Store && f.Method != zip.Deflate) {
			o.Status = "partial"
			o.Diagnostics = append(o.Diagnostics, "metadata_size_or_method_limit")
			continue
		}
		r, err := f.Open()
		if err != nil {
			o.Status = "partial"
			o.Diagnostics = append(o.Diagnostics, "metadata_unreadable")
			continue
		}
		content, err := io.ReadAll(io.LimitReader(r, maxMetadataBytes+1))
		closeErr := r.Close()
		expanded += len(content)
		if err != nil || closeErr != nil || len(content) > maxMetadataBytes {
			o.Status = "partial"
			o.Diagnostics = append(o.Diagnostics, "metadata_invalid")
			continue
		}
		if kind == "manifest" {
			parseManifest(content, o)
		} else {
			parseProperties(content, f.Name, o)
		}
	}
	o.Format = "jar"
	if manifest > 1 {
		o.Status = "partial"
		o.Diagnostics = append(o.Diagnostics, "duplicate_manifest")
	}
	if web && enterprise {
		o.Status = "partial"
		o.Diagnostics = append(o.Diagnostics, "conflicting_archive_layouts")
	} else if web {
		o.Format = "war"
	} else if enterprise {
		o.Format = "ear"
	}
	if !hasMavenMetadata && selected <= maxMetadataEntries {
		o.Diagnostics = append(o.Diagnostics, "maven_metadata_absent")
	}
}
func validMavenPath(s string) bool {
	parts := strings.Split(s, "/")
	if len(parts) != 5 {
		return false
	}
	for _, p := range parts[2:4] {
		if p == "" || p == "." || p == ".." || !safeValue(p) {
			return false
		}
	}
	return true
}

func parseManifest(b []byte, o *Observation) {
	// Only the main section, with spec continuation lines, is inspected.
	lines := strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	var logical []string
	for _, line := range lines {
		if line == "" {
			break
		}
		if strings.HasPrefix(line, " ") && len(logical) > 0 {
			if logical[len(logical)-1] == "" || len(logical[len(logical)-1])+len(line) > maxValue {
				logical[len(logical)-1] = ""
				continue
			}
			logical[len(logical)-1] += line[1:]
		} else {
			logical = append(logical, line)
		}
		if len(logical) > 1024 {
			o.Status = "partial"
			o.Diagnostics = append(o.Diagnostics, "metadata_field_limit")
			break
		}
	}
	seenKeys := map[string]bool{}
	for _, line := range logical {
		k, v, ok := strings.Cut(line, ": ")
		if !ok {
			o.WithheldFields++
			continue
		}
		k = strings.ToLower(k)
		if seenKeys[k] {
			o.Status = "partial"
			if !slices.Contains(o.Diagnostics, "duplicate_metadata_key") {
				o.Diagnostics = append(o.Diagnostics, "duplicate_metadata_key")
			}
		}
		seenKeys[k] = true
		switch k {
		case "implementation-title", "implementation-version", "specification-title", "specification-version", "main-class", "automatic-module-name":
			o.add("jar_manifest", k, v, "META-INF/MANIFEST.MF")
		default:
			o.WithheldFields++
		}
	}
}
func parseProperties(b []byte, source string, o *Observation) {
	seenKeys := map[string]bool{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			o.WithheldFields++
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if seenKeys[k] {
			o.Status = "partial"
			if !slices.Contains(o.Diagnostics, "duplicate_metadata_key") {
				o.Diagnostics = append(o.Diagnostics, "duplicate_metadata_key")
			}
		}
		seenKeys[k] = true
		if (k == "groupId" || k == "artifactId" || k == "version") && safeValue(source) && v != "" {
			o.add("maven_property", k, v, source)
		} else {
			o.WithheldFields++
		}
	}
}
