package providerjoin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// FuzzPackageAttachmentBounds supplements the general provider ingress fuzzer
// with CycloneDX nesting, both package formats, and small record budgets.
func FuzzPackageAttachmentBounds(f *testing.F) {
	f.Add(byte(0), uint8(2), `service/pom.xml`)
	f.Add(byte(1), uint8(1), `../private`)
	f.Add(byte(2), uint8(4), `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[`)
	f.Add(byte(3), uint8(3), `{"artifacts":[`)
	f.Fuzz(func(t *testing.T, mode byte, budget uint8, value string) {
		if len(value) > 8192 {
			return
		}
		const canary = "syntheticCredentialSentinel987654"
		var data []byte
		if mode%4 < 2 {
			quoted, _ := json.Marshal(value)
			if mode%4 == 0 {
				data = []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6","properties":[{"value":"` + canary + `"}],"components":[{"name":"parent","evidence":{"occurrences":[{"location":` + string(quoted) + `}]},"components":[{"name":"child"}]}]}`)
			} else {
				data = []byte(`{"metadata":{"value":"` + canary + `"},"artifacts":[{"id":"a","name":"parent","locations":[{"path":` + string(quoted) + `}]}]}`)
			}
		} else {
			data = []byte(value)
		}
		limit := int(budget%16) + 1
		in := fuzzProviderInput()
		run := func() (Result, error) {
			if mode%2 == 0 {
				return ingestCycloneDX(data, in, limit, "fuzz")
			}
			return ingestSyft(data, in, limit, "fuzz")
		}
		a, errA := run()
		b, errB := run()
		if (errA == nil) != (errB == nil) || errA == nil && !reflect.DeepEqual(a, b) {
			t.Fatal("non-deterministic ingestion")
		}
		if errA != nil {
			return
		}
		if len(a.Nodes) > limit+1 {
			t.Fatalf("record limit %d produced %d nodes", limit, len(a.Nodes))
		}
		if mode%4 < 2 && !strings.Contains(value, canary) {
			encoded, err := json.Marshal(a)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(encoded), canary) {
				t.Fatal("ignored metadata leaked")
			}
		}
		if a.Ledger[0].Reason == "attachment_record_limit_reached" {
			for _, e := range a.Edges {
				if e.Discriminator == "provider_location" || strings.HasPrefix(e.Discriminator, "declared_requirement:") {
					t.Fatal("truncated inventory attributed a package")
				}
			}
		}
	})
}

func TestPackageAttachmentByteBoundary(t *testing.T) {
	for _, tc := range []struct{ kind, body string }{
		{"cyclonedx-json", `{"bomFormat":"CycloneDX","specVersion":"1.5","components":[]}`},
		{"syft-json", `{"artifacts":[]}`},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "report.json")
			if err := os.WriteFile(p, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			a := []Attachment{{Kind: tc.kind, Path: p}}
			if _, err := Join(context.Background(), Input{}, a, Options{MaxReportBytes: int64(len(tc.body))}); err != nil {
				t.Fatalf("exact boundary: %v", err)
			}
			if _, err := Join(context.Background(), Input{}, a, Options{MaxReportBytes: int64(len(tc.body) - 1)}); err == nil {
				t.Fatal("accepted oversized attachment")
			}
		})
	}
}
