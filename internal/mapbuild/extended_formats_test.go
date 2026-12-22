package mapbuild

import (
	"github.com/war-and-code/dircue/v2/internal/formats"
	"testing"
)

func TestExtendedFormatRolesPreferSpecificContainer(t *testing.T) {
	for _, tc := range []struct {
		wantRole, wantFormat, basis string
		e                           []formats.Evidence
	}{{"archive", "jar", "parsed_prefix", []formats.Evidence{{Format: "zip", Basis: "signature_match"}, {Format: "jar", Basis: "parsed_prefix"}}}, {"archive", "docker_save", "parsed_prefix", []formats.Evidence{{Format: "tar", Basis: "signature_match"}, {Format: "docker_save", Basis: "parsed_prefix"}}}, {"key_material", "pem_private_key", "signature_match", []formats.Evidence{{Format: "pem_private_key", Basis: "signature_match"}}}, {"archive", "zstd", "signature_match", []formats.Evidence{{Format: "zstd", Basis: "signature_match"}}}} {
		role, format, basis := formatRole(formats.Observation{Path: "file", Evidence: tc.e})
		if role != tc.wantRole || format != tc.wantFormat || basis != tc.basis {
			t.Fatalf("got %s %s %s", role, format, basis)
		}
	}
}
