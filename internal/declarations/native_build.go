package declarations

import "github.com/war-and-code/dircue/v2/internal/buildsys"

// ParseNativeBuild keeps syntax-only facts separate from project identities.
func ParseNativeBuild(name string, content []byte) *Document {
	d := NewDocument(name, "native-build")
	addNativeBuildFacts(d, name, content)
	return d
}
func addNativeBuildFacts(d *Document, name string, content []byte) {
	if d == nil || !d.Parsed {
		return
	}
	r := buildsys.Parse(name, content)
	for _, f := range r.Facts {
		if !AddRequirement(d, Requirement{Kind: "buildsys-" + f.Kind, Value: f.Name, State: f.State, Evidence: name, Condition: f.Condition}) {
			break
		}
		if f.Target != "" {
			if !AddReference(d, Reference{Kind: "buildsys-" + f.Kind, Value: f.Name, Target: f.Target, State: f.State, Evidence: name, Condition: f.Condition}) {
				break
			}
		}
	}
	for _, reason := range r.Reasons {
		AddRequirement(d, Requirement{Kind: "buildsys-unresolved", Value: reason, State: "unresolved", Evidence: name})
		AddDiagnostic(d, "native-build-unresolved", "Some native build declarations could not be statically interpreted.")
	}
}
