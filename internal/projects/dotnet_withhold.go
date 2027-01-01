package projects

import (
	"slices"
	"strings"

	"github.com/war-and-code/dircue/internal/versiontext"
)

const withheldText = "[value-withheld]"

// dotnetVersion returns the version in a requirement of this kind.
func dotnetVersion(kind, value string) string {
	switch kind {
	case "package-reference":
		_, version, _ := strings.Cut(value, "@")
		return version
	case "dotnet-sdk":
		_, version, _ := strings.Cut(value, "/")
		return version
	case "target-framework-version", "language-version", "dotnet-sdk-version":
		return value
	}
	return ""
}

// withholdDotnet removes text that can hold a credential from everything that
// one .NET manifest declares. A withheld reference stays as unresolved, so the
// report does not look complete without it.
func withholdDotnet(doc *Document, name string) {
	values, versions := false, false
	condition := func(s *string) {
		if versiontext.Sensitive(*s) || versiontext.Credential(*s) {
			*s, values = withheldText, true
		}
	}
	requirements := func(all []Requirement) []Requirement {
		return slices.DeleteFunc(all, func(r Requirement) bool {
			switch {
			case versiontext.Sensitive(r.Value):
				values = true
			case versiontext.Withhold(dotnetVersion(r.Kind, r.Value)):
				versions = true
			default:
				return false
			}
			return true
		})
	}
	references := func(all []Reference) {
		for i := range all {
			r := &all[i]
			if versiontext.Sensitive(r.Value) {
				r.Value, r.Target, r.State, values = withheldText, "", "unresolved", true
			}
			condition(&r.Condition)
		}
	}
	doc.Requirements = requirements(doc.Requirements)
	for i := range doc.Requirements {
		condition(&doc.Requirements[i].Condition)
	}
	references(doc.References)
	for i := range doc.Projects {
		p := &doc.Projects[i]
		p.Requirements = requirements(p.Requirements)
		for j := range p.Requirements {
			condition(&p.Requirements[j].Condition)
		}
		references(p.References)
		p.Interfaces = slices.DeleteFunc(p.Interfaces, func(v Interface) bool {
			if !versiontext.Sensitive(v.Target) {
				return false
			}
			values = true
			return true
		})
		for j := range p.Interfaces {
			condition(&p.Interfaces[j].Condition)
		}
	}
	if versions {
		doc.Diagnostics = append(doc.Diagnostics, withheldVersionDiagnostic(name))
	}
	if values {
		doc.Diagnostics = append(doc.Diagnostics, withheldValueDiagnostic(name))
	}
}
