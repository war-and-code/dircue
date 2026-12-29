// Package schema validates reports against the versioned schemas shipped with
// dircue. Validation is initialized only when explicitly requested.
package schema

import (
	"bytes"
	_ "embed"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/war-and-code/dircue/v2/internal/jsonschema"
)

//go:embed profile.schema.json
var profileJSON []byte

//go:embed assessment.schema.json
var assessmentJSON []byte

//go:embed lockfiles.schema.json
var lockfilesJSON []byte

//go:embed environments.schema.json
var environmentsJSON []byte

//go:embed declarations.schema.json
var declarationsJSON []byte

//go:embed formats.schema.json
var formatsJSON []byte

//go:embed hotspots.schema.json
var hotspotsJSON []byte

//go:embed focus.schema.json
var focusJSON []byte

//go:embed availability.schema.json
var availabilityJSON []byte

//go:embed explanation.schema.json
var explanationJSON []byte

// Only load referenced, bundled resources. Profile-only callers do not pay
// for parsing the snapshot, map or content schemas.
func compileBundled(name string) (*jsonschema.Schema, error) {
	compiler := jsonschema.NewCompiler()
	compiler.LoadURL = func(location string) (io.ReadCloser, error) {
		key := strings.TrimSuffix(strings.TrimPrefix(location, resourceBase), ".schema.json")
		raw, ok := exportResources[key]
		if !ok || location != resourceBase+key+".schema.json" {
			return nil, fmt.Errorf("schema resource is not bundled")
		}
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	return compiler.Compile(resourceBase + name + ".schema.json")
}

var compileProfile = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileBundled("profile")
})

var compileSnapshot = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileBundled("snapshot")
})

// ValidateProfile checks an already decoded JSON value. Callers handling
// untrusted bytes must bound and validate their JSON input before decoding,
// including numeric token lengths, exponents and representability.
func ValidateProfile(value any) error {
	compiled, err := compileProfile()
	if err != nil {
		return err
	}
	return compiled.Validate(value)
}

// ValidateSnapshot checks a decoded snapshot against its bundled schema and
// verifies that the sections name the same source. As with ValidateProfile,
// callers must bound and validate untrusted JSON before decoding. Matching
// identifiers cannot establish that a live directory was immutable.
func ValidateSnapshot(value any) error {
	compiled, err := compileSnapshot()
	if err != nil {
		return err
	}
	if err := compiled.Validate(value); err != nil {
		return err
	}

	// JSON Schema cannot compare two object IDs at different paths.
	envelope := value.(map[string]any)
	graph := envelope["map"].(map[string]any)["source"].(map[string]any)
	profile := envelope["profile"].(map[string]any)
	source := profile["discovery"].(map[string]any)["source"].(map[string]any)
	if graph["mode"] != source["mode"] || graph["tree"] != source["tree"] || graph["commit"] != source["commit"] {
		return fmt.Errorf("snapshot map and profile sources disagree")
	}
	for _, name := range []string{"formats", "availability", "registries", "assessment", "explanation"} {
		module, ok := profile[name].(map[string]any)
		if !ok {
			continue
		}
		src, ok := module["source"].(map[string]any)
		if !ok || src["mode"] != graph["mode"] || src["tree"] != graph["tree"] {
			return fmt.Errorf("snapshot %s source disagrees with map", name)
		}
	}
	for _, name := range []string{"declarations", "projects", "metrics", "lockfiles", "environments", "focus"} {
		module, ok := profile[name].(map[string]any)
		if ok && (module["source"] != graph["mode"] || module["tree"] != graph["tree"]) {
			return fmt.Errorf("snapshot %s source disagrees with map", name)
		}
	}
	if c, ok := envelope["content"].(map[string]any); ok && (c["source"] != graph["mode"] || c["tree"] != graph["tree"]) {
		return fmt.Errorf("snapshot content source disagrees with map")
	}
	return nil
}

var compileSnapshotComparison = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileBundled("snapshot-compare")
})

// ValidateSnapshotComparison checks a decoded comparison using only bundled schemas.
func ValidateSnapshotComparison(value any) error {
	compiled, err := compileSnapshotComparison()
	if err != nil {
		return err
	}
	return compiled.Validate(value)
}

// ValidateReportBindings checks a bounded, decoded array of caller assertions.
func ValidateReportBindings(value any) error {
	compiled, err := compileReportBindings()
	if err != nil {
		return err
	}
	return compiled.Validate(value)
}

// ValidateReconciliation checks a bounded, decoded reconciliation document.
func ValidateReconciliation(value any) error {
	compiled, err := compileReconciliation()
	if err != nil {
		return err
	}
	return compiled.Validate(value)
}

var compileReportBindings = sync.OnceValues(func() (*jsonschema.Schema, error) { return compileBundled("report-bindings") })
var compileReconciliation = sync.OnceValues(func() (*jsonschema.Schema, error) { return compileBundled("reconciliation") })
