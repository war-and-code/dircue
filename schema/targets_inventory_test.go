package schema_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/formats"
	"github.com/war-and-code/dircue/v2/internal/targets"
)

func TestTargetsStrictSchema(t *testing.T) {
	_, compiled := compileExportPair(t, "targets")
	r := targets.New(targets.Limits{})
	data := []byte("opaque jar")
	r.Observe(context.Background(), formats.Candidate{Path: "lib/fixture.jar", Size: int64(len(data)), Read: func(_ context.Context, n int64) ([]byte, int64, error) { return data[:n], int64(len(data)), nil }}, "archive")
	r.Finish()
	raw, _ := json.Marshal(r)
	var value map[string]any
	json.Unmarshal(raw, &value)
	if err := compiled.Validate(value); err != nil {
		t.Fatal(err)
	}
	entry := value["entries"].([]any)[0].(map[string]any)
	entry["unexpected_payload"] = "not permitted"
	if compiled.Validate(value) == nil {
		t.Fatal("unknown target field accepted")
	}
	delete(entry, "unexpected_payload")
	entry["identity"].(map[string]any)["sha256"] = "not-a-digest"
	if compiled.Validate(value) == nil {
		t.Fatal("malformed target digest accepted")
	}
}
