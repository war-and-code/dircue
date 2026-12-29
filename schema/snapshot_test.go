package schema_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
	"github.com/war-and-code/dircue/v2/schema"
)

func TestSnapshotSourceContract(t *testing.T) {
	base, exported := compileExportPair(t, "snapshot")
	doc := exportCLIValue(t, "snapshot", "--content", "--source", "directory", t.TempDir()).(map[string]any)
	if err := schema.ValidateSnapshot(doc); err != nil {
		t.Fatal(err)
	}
	for _, check := range []func(any) error{base.Validate, exported.Validate, schema.ValidateSnapshot} {
		p := doc["profile"].(map[string]any)
		for _, key := range []string{"discovery", "declarations", "formats", "availability", "registries", "environments"} {
			saved := p[key]
			delete(p, key)
			if check(doc) == nil {
				t.Errorf("accepted profile missing %s", key)
			}
			p[key] = saved
		}
		p["root"] = "/tmp/host"
		if check(doc) == nil {
			t.Error("accepted nonportable root")
		}
		p["root"] = "."
	}
	source := doc["profile"].(map[string]any)["discovery"].(map[string]any)["source"].(map[string]any)
	source["mode"] = "git"
	if schema.ValidateSnapshot(doc) == nil {
		t.Error("accepted mismatched profile source")
	}
	source["mode"] = "directory"
	doc["content"].(map[string]any)["source"] = "git"
	if schema.ValidateSnapshot(doc) == nil {
		t.Error("accepted mismatched content source")
	}
}

func TestResourceEnforcementValidation(t *testing.T) {
	base, exported := compileExportPair(t, "map")
	d, err := dircuemap.Build(t.Context(), t.TempDir(), dircuemap.Options{Source: "directory", DigestScope: "off"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		b     mapdoc.ResourceEnforcement
		valid bool
	}{
		{mapdoc.ResourceEnforcement{Backend: "cgroup_v2", MemoryBytes: 512 << 20, CPUs: 0.5, MemoryPeakBytes: 1024}, true},
		{mapdoc.ResourceEnforcement{Backend: "cgroup_v2", MemoryBytes: 512 << 20, MeasurementsIncomplete: true}, true},
		{mapdoc.ResourceEnforcement{Backend: "gomaxprocs", CPUs: 0.5}, true},
		{mapdoc.ResourceEnforcement{Backend: "gomemlimit", CPUs: 0.5, MemoryBytes: 1 << 20}, true},
		{mapdoc.ResourceEnforcement{Backend: "cgroup_v2"}, false},
		{mapdoc.ResourceEnforcement{Backend: "cgroup_v2", CPUs: 1, OOMEvents: 1}, false},
		{mapdoc.ResourceEnforcement{Backend: "gomaxprocs", MemoryBytes: 1}, false},
		{mapdoc.ResourceEnforcement{Backend: "gomemlimit", CPUs: 1}, false},
		{mapdoc.ResourceEnforcement{Backend: "gomemlimit", MemoryBytes: 1, MeasurementsIncomplete: true}, false},
		{mapdoc.ResourceEnforcement{Backend: "other", CPUs: 1}, false},
		{mapdoc.ResourceEnforcement{Backend: "cgroup_v2", CPUs: -1}, false},
	} {
		d.ResourceEnforcement = &tc.b
		raw, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		err = mapdoc.Validate(d)
		if (err == nil) != tc.valid || err != nil && !errors.Is(err, mapdoc.ErrInvalid) || (base.Validate(v) == nil) != tc.valid || (exported.Validate(v) == nil) != tc.valid {
			t.Errorf("inconsistent budget %+v: Go %v, schema %v, exported %v", tc.b, err, base.Validate(v), exported.Validate(v))
		}
	}
}
