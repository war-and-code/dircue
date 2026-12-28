// Package artifacts inspects selected bytes without executing artifacts.
package artifacts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"runtime/debug"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxInputBytes = 16 << 20
const maxFacts = 1024
const maxValue = 1024

// Observation is a claim extracted from an exact selected-source byte extent.
// SHA256 is the digest of that extent, not necessarily the full file.
type Observation struct {
	Path           string   `json:"path"`
	Size           int64    `json:"size"`
	BytesRead      int64    `json:"bytes_read"`
	ReadScope      string   `json:"read_scope"`
	SHA256         string   `json:"sha256,omitempty"`
	Status         string   `json:"status"`
	Format         string   `json:"format,omitempty"`
	Facts          []Fact   `json:"facts"`
	WithheldFields int      `json:"withheld_fields"`
	Diagnostics    []string `json:"diagnostics"`
}
type Fact struct {
	Kind    string `json:"kind"`
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
	Source  string `json:"source,omitempty"`
}

func Inspect(ctx context.Context, path string, size int64, data []byte) Observation {
	o := Observation{Path: path, Size: size, BytesRead: int64(len(data)), ReadScope: "prefix", Status: "unsupported", Facts: []Fact{}, Diagnostics: []string{}}
	if ctx.Err() != nil {
		o.Status = "uninspected"
		o.Diagnostics = append(o.Diagnostics, "cancelled")
		return o
	}
	if size < 0 || len(data) > MaxInputBytes || int64(len(data)) > size {
		o.Status = "uninspected"
		o.Diagnostics = append(o.Diagnostics, "invalid_input_extent")
		return o
	}
	sum := sha256.Sum256(data)
	o.SHA256 = hex.EncodeToString(sum[:])
	if int64(len(data)) == size {
		o.ReadScope = "complete"
	}
	if len(data) >= 4 && bytes.Equal(data[:4], []byte{'P', 'K', 3, 4}) {
		o.Format = "zip"
		if o.ReadScope != "complete" {
			o.Status = "uninspected"
			o.Diagnostics = append(o.Diagnostics, "complete_container_required")
		} else {
			inspectJar(ctx, data, &o)
		}
	} else if format := executableFormat(data); format != "" {
		o.Format = format
		addArchitecture(data, &o)
		if o.Format != "elf" || (len(data) >= 5 && data[4] == 1) {
			o.Status = "uninspected"
			o.Diagnostics = append(o.Diagnostics, "unsupported_executable_format")
		} else if ranges, ok := elfLoadRanges(data, size); ok {
			inspectGo(ctx, data, ranges, &o)
		} else {
			o.Status = "uninspected"
			o.Diagnostics = append(o.Diagnostics, "invalid_elf_headers")
		}
	}
	if o.WithheldFields > 0 && o.Status == "complete" {
		o.Status = "partial"
		o.Diagnostics = append(o.Diagnostics, "fields_withheld")
	}
	sort.Slice(o.Facts, func(i, j int) bool {
		a, b := o.Facts[i], o.Facts[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Version != b.Version {
			return a.Version < b.Version
		}
		return a.Source < b.Source
	})
	return o
}

func executableFormat(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x7fELF")):
		return "elf"
	case bytes.HasPrefix(b, []byte("MZ")):
		return "pe"
	case len(b) >= 4 && (binary.BigEndian.Uint32(b[:4]) == 0xfeedface || binary.BigEndian.Uint32(b[:4]) == 0xfeedfacf || binary.LittleEndian.Uint32(b[:4]) == 0xfeedface || binary.LittleEndian.Uint32(b[:4]) == 0xfeedfacf):
		return "mach_o"
	}
	return ""
}

func safeValue(v string) bool {
	return !strings.Contains(v, " ") && safeDisplayValue(v)
}

func safeDisplayValue(v string) bool {
	if len(v) == 0 || len(v) > maxValue || !utf8.ValidString(v) || v[0] == ' ' || v[len(v)-1] == ' ' {
		return false
	}
	if strings.ContainsAny(v, "?@#&=") || strings.Contains(v, "://") || strings.Contains(v, "..") {
		return false
	}
	for _, r := range v {
		if r == '\\' || unicode.IsControl(r) || r != ' ' && unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func (o *Observation) add(kind, name, version, source string) {
	if (name != "" && !safeValue(name)) || (version != "" && !safeValue(version)) {
		o.WithheldFields++
		return
	}
	o.retain(Fact{kind, name, version, source})
}

func (o *Observation) retain(f Fact) {
	if len(o.Facts) >= maxFacts {
		o.WithheldFields++
		return
	}
	o.Facts = append(o.Facts, f)
}

// Modern inline build-info records can be decoded directly within bounded bytes.
// We deliberately do not call debug/buildinfo on attacker-controlled executable
// headers: its format readers follow offsets and declared sizes before a caller
// can impose a unified allocation budget. Older pointer-form records remain unsupported.
func inspectGo(ctx context.Context, b []byte, ranges [][2]int, o *Observation) {
	magic := []byte("\xff Go buildinf:")
	start := 0
	found := 0
	decodedBytes := 0
	for start < len(b) {
		if ctx.Err() != nil {
			o.Status = "partial"
			o.Diagnostics = append(o.Diagnostics, "cancelled")
			return
		}
		i := bytes.Index(b[start:], magic)
		if i < 0 {
			break
		}
		i += start
		start = i + len(magic)
		found++
		if found > 1024 {
			o.Status = "partial"
			o.Diagnostics = append(o.Diagnostics, "marker_limit")
			return
		}
		contained := false
		rangeEnd := 0
		for _, r := range ranges {
			if i >= r[0] && i+32 <= r[1] {
				contained = true
				rangeEnd = r[1]
				break
			}
		}
		if !contained || i+32 > len(b) || b[i+15]&2 == 0 {
			continue
		}
		at := i + 32
		version, next, ok := decodeInline(b[:rangeEnd], at, maxValue)
		if !ok {
			continue
		}
		mod, end, ok := decodeInline(b[:rangeEnd], next, min(1<<20, (2<<20)-decodedBytes))
		if !ok || end > rangeEnd || !safeValue(version) {
			continue
		}
		decodedBytes += len(version) + len(mod)
		if len(mod) < 33 || mod[len(mod)-17] != '\n' || !bytes.Equal([]byte(mod[:16]), []byte{0x30, 0x77, 0xaf, 0x0c, 0x92, 0x74, 0x08, 0x02, 0x41, 0xe1, 0xc1, 0x07, 0xe6, 0xd6, 0x18, 0xe6}) || !bytes.Equal([]byte(mod[len(mod)-16:]), []byte{0xf9, 0x32, 0x43, 0x31, 0x86, 0x18, 0x20, 0x72, 0x00, 0x82, 0x42, 0x10, 0x41, 0x16, 0xd8, 0xf2}) {
			continue
		}

		if decodedBytes > 2<<20 {
			o.Status = "partial"
			o.Diagnostics = append(o.Diagnostics, "buildinfo_byte_limit")
			return
		}
		info, err := debug.ParseBuildInfo(mod[16 : len(mod)-16])
		if err != nil {
			continue
		}
		o.Status = "complete"
		o.Format = "go_buildinfo"
		o.add("go_toolchain", "", version, "buildinfo")
		if info.Path != "" {
			o.add("go_main_package", info.Path, "", "buildinfo")
		}
		if info.Main.Path != "" {
			o.add("go_main_module", info.Main.Path, info.Main.Version, "buildinfo")
		}
		for _, d := range info.Deps {
			if d == nil {
				continue
			}
			o.add("go_dependency", d.Path, d.Version, "buildinfo")
			if d.Replace != nil {
				o.add("go_replacement", d.Replace.Path, d.Replace.Version, "buildinfo")
			}
		}
		o.WithheldFields += len(info.Settings)
	}
	if o.Status == "unsupported" {
		o.Status = "uninspected"
		if o.ReadScope == "prefix" {
			o.Diagnostics = append(o.Diagnostics, "buildinfo_may_be_outside_prefix")
		} else {
			o.Diagnostics = append(o.Diagnostics, "buildinfo_absent_or_unsupported")
		}
	}
	if o.ReadScope == "prefix" && o.Status == "complete" {
		o.Status = "partial"
		o.Diagnostics = append(o.Diagnostics, "prefix_only")
	}
	if found > 1 {
		o.Status = "partial"
		o.Diagnostics = append(o.Diagnostics, "multiple_buildinfo_markers")
	}
}
func decodeInline(b []byte, at, limit int) (string, int, bool) {
	if at < 0 || at >= len(b) {
		return "", 0, false
	}
	n, k := binary.Uvarint(b[at:])
	if k <= 0 || limit < 0 || n > uint64(limit) || n > uint64(len(b)-at-k) {
		return "", 0, false
	}
	at += k
	return string(b[at : at+int(n)]), at + int(n), true
}

func addArchitecture(b []byte, o *Observation) {
	var machine uint32
	var kind string
	switch o.Format {
	case "elf":
		if len(b) < 20 || (b[5] != 1 && b[5] != 2) {
			return
		}
		if b[5] == 1 {
			machine = uint32(binary.LittleEndian.Uint16(b[18:20]))
		} else {
			machine = uint32(binary.BigEndian.Uint16(b[18:20]))
		}
		kind = "elf"
	case "pe":
		if len(b) < 64 {
			return
		}
		off := uint64(binary.LittleEndian.Uint32(b[60:64]))
		if off+6 > uint64(len(b)) || !bytes.Equal(b[off:off+4], []byte{'P', 'E', 0, 0}) {
			return
		}
		machine = uint32(binary.LittleEndian.Uint16(b[off+4 : off+6]))
		kind = "pe"
	case "mach_o":
		if len(b) < 8 {
			return
		}
		if binary.BigEndian.Uint32(b[:4]) == 0xfeedface || binary.BigEndian.Uint32(b[:4]) == 0xfeedfacf {
			machine = binary.BigEndian.Uint32(b[4:8])
		} else {
			machine = binary.LittleEndian.Uint32(b[4:8])
		}
		kind = "mach_o"
	}
	arch := ""
	switch kind {
	case "elf":
		switch machine {
		case 3:
			arch = "x86"
		case 62:
			arch = "x86_64"
		case 40:
			arch = "arm"
		case 183:
			arch = "arm64"
		case 243:
			arch = "riscv"
		}
	case "pe":
		switch machine {
		case 0x14c:
			arch = "x86"
		case 0x8664:
			arch = "x86_64"
		case 0x1c4:
			arch = "arm"
		case 0xaa64:
			arch = "arm64"
		}
	case "mach_o":
		switch machine {
		case 7:
			arch = "x86"
		case 0x1000007:
			arch = "x86_64"
		case 12:
			arch = "arm"
		case 0x100000c:
			arch = "arm64"
		}
	}
	if arch != "" {
		o.add("architecture", arch, "", "header")
	}
}

// elfLoadRanges admits bounded, structurally valid ELF64 load segments. The
// marker must lie inside a file-backed PT_LOAD; other formats are withheld.
func elfLoadRanges(b []byte, fileSize int64) ([][2]int, bool) {
	if fileSize < 0 || int64(len(b)) > fileSize {
		return nil, false
	}
	if len(b) < 64 || !bytes.Equal(b[:4], []byte("\x7fELF")) || b[4] != 2 || (b[5] != 1 && b[5] != 2) || b[6] != 1 {
		return nil, false
	}
	var order binary.ByteOrder = binary.LittleEndian
	if b[5] == 2 {
		order = binary.BigEndian
	}
	typ := order.Uint16(b[16:18])
	if typ != 2 && typ != 3 {
		return nil, false
	}
	if order.Uint16(b[52:54]) < 64 {
		return nil, false
	}
	off := order.Uint64(b[32:40])
	size := uint64(order.Uint16(b[54:56]))
	count := uint64(order.Uint16(b[56:58]))
	if count == 0 || count > 128 || size < 56 || off > uint64(len(b)) || count*size > uint64(len(b))-off {
		return nil, false
	}
	var out [][2]int
	hasLoad := false
	for i := uint64(0); i < count; i++ {
		p := b[off+i*size:]
		if order.Uint32(p[:4]) != 1 {
			continue
		}
		hasLoad = true
		start := order.Uint64(p[8:16])
		n := order.Uint64(p[32:40])
		if start > uint64(fileSize) || n > uint64(fileSize)-start {
			return nil, false
		}
		if n > 0 && start < uint64(len(b)) {
			out = append(out, [2]int{int(start), int(min(start+n, uint64(len(b))))})
		}
	}
	return out, hasLoad
}
