package targets

import (
	"bytes"
	"encoding/binary"
)

// SignatureBytes covers the furthest supported magic, the TAR marker.
const SignatureBytes = 257 + len("ustar")

// Signature reuses the scanner's already observed prefix; it does not read or
// validate payloads. An empty result makes no claim about arbitrary binary data.
func Signature(b []byte) string {
	if bytes.HasPrefix(b, []byte("\x7fELF")) || bytes.HasPrefix(b, []byte("MZ")) || bytes.HasPrefix(b, []byte("!<arch>\n")) {
		return "compiled_artifact"
	}
	if len(b) >= 4 {
		for _, magic := range []uint32{0xfeedface, 0xfeedfacf, 0xcefaedfe, 0xcffaedfe, 0xcafebabe, 0xbebafeca, 0xcafebabf, 0xbfbafeca} {
			if binary.BigEndian.Uint32(b[:4]) == magic {
				return "compiled_artifact"
			}
		}
	}
	if bytes.HasPrefix(b, []byte("PK\x03\x04")) || bytes.HasPrefix(b, []byte("PK\x05\x06")) || bytes.HasPrefix(b, []byte("7z\xbc\xaf\x27\x1c")) || bytes.HasPrefix(b, []byte("\x1f\x8b")) || bytes.HasPrefix(b, []byte("BZh")) || bytes.HasPrefix(b, []byte("\xfd7zXZ\x00")) || len(b) >= SignatureBytes && string(b[257:SignatureBytes]) == "ustar" {
		return "archive"
	}
	return ""
}
