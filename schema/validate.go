// Package schema validates reports against the versioned schemas shipped with
// dircue. Validation is initialized only when explicitly requested.
package schema

import (
	"bytes"
	_ "embed"
	"fmt"
	"io"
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

var compileProfile = sync.OnceValues(func() (*jsonschema.Schema, error) {
	compiler := jsonschema.NewCompiler()
	// All references must resolve to bundled resources. Report validation never
	// retrieves schemas from the network or the inspected directory.
	compiler.LoadURL = func(string) (io.ReadCloser, error) {
		return nil, fmt.Errorf("schema resource is not bundled")
	}
	for name, data := range map[string][]byte{
		"profile.schema.json":      profileJSON,
		"assessment.schema.json":   assessmentJSON,
		"lockfiles.schema.json":    lockfilesJSON,
		"environments.schema.json": environmentsJSON,
		"focus.schema.json":        focusJSON,
		"availability.schema.json": availabilityJSON,
		"explanation.schema.json":  explanationJSON,
		"declarations.schema.json": declarationsJSON,
		"formats.schema.json":      formatsJSON,
		"hotspots.schema.json":     hotspotsJSON,
	} {
		if err := compiler.AddResource("https://dircue.invalid/schema/"+name, bytes.NewReader(data)); err != nil {
			return nil, err
		}
	}
	return compiler.Compile("https://dircue.invalid/schema/profile.schema.json")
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
