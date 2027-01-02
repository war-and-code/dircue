// Package projects observes project declarations without evaluating build code.
package projects

// Requirement preserves a declared value and the condition attached to it.
// State is declared, conditional, or unresolved; it never asserts tool availability.
type Requirement struct {
	Kind                  string                     `json:"kind"`
	Value                 string                     `json:"value"`
	State                 string                     `json:"state"`
	Evidence              string                     `json:"evidence"`
	Condition             string                     `json:"condition,omitempty"`
	Maven                 *MavenDependencyQualifiers `json:"maven,omitempty"`
	MavenVersionPresent   bool                       `json:"-"` // Distinguishes an empty element from an absent version.
	MavenLiteralVersion   string                     `json:"-"` // Bounded literal version for local evidence.
	MavenGroupUncertain   bool                       `json:"-"` // Interpolation cannot establish a single group ID.
	MavenIdentityProperty bool                       `json:"-"` // The group or artifact ID is written with a property.
	PotentialBOM          bool                       `json:"-"` // Managed dependency may be an import after interpolation.
	ScopeUncertain        bool                       `json:"-"` // Maven scope may resolve to test.
	TestOnly              bool                       `json:"-"` // Maven test scope, including locally interpolated properties.
	SystemScope           bool                       `json:"-"` // The declared scope resolves to system.
	PotentialSystem       bool                       `json:"-"` // A dependency may use a local system artifact.
	unresolvedProperty    bool
}

// TextFields lists every retained requirement string for parser and report limits.
func (r Requirement) TextFields() []string {
	fields := []string{r.Kind, r.Value, r.State, r.Evidence, r.Condition, r.MavenLiteralVersion}
	if q := r.Maven; q != nil {
		for _, v := range []*string{q.Scope, q.Optional, q.Type, q.Classifier} {
			if v != nil {
				fields = append(fields, *v)
			}
		}
	}
	return fields
}

// MavenDependencyQualifiers preserves the literal source text of dependency
// qualifiers. Nil means omitted; an empty string means explicitly empty.
type MavenDependencyQualifiers struct {
	Scope      *string `json:"scope,omitempty"`
	Optional   *string `json:"optional,omitempty"`
	Type       *string `json:"type,omitempty"`
	Classifier *string `json:"classifier,omitempty"`
}

// Reference is an edge declared by a manifest. Target is root-relative when
// statically resolvable; unresolved references retain their original Value.
type Reference struct {
	TargetStatus     string `json:"target_status,omitempty"`
	Kind             string `json:"kind"`
	Value            string `json:"value"`
	Target           string `json:"target,omitempty"`
	State            string `json:"state"`
	Evidence         string `json:"evidence"`
	Condition        string `json:"condition,omitempty"`
	TargetBytes      int64  `json:"-"` // Selected-source size used by map assembly; never serialized.
	NPMAlias         bool   `json:"-"` // The dependency key names an alias, not the source package.
	ImplicitParent   bool   `json:"-"` // Maven parent relativePath was omitted.
	AspireResource   string `json:"-"` // default, true, false, or unresolved.
	AspireCustomName bool   `json:"-"` // A custom name can change generated Projects identifiers.
}

// Interface is a bounded, source-declared launch or service interface. It is
// populated only for project forms whose declaration has a stable meaning.
type Interface struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Target    string `json:"target,omitempty"`
	State     string `json:"state"`
	Evidence  string `json:"evidence"`
	Condition string `json:"condition,omitempty"`
	Line      int    `json:"line,omitempty"`
}

type Project struct {
	ConfigurationCandidates []string      `json:"configuration_candidates"`
	ID                      string        `json:"id"`
	Root                    string        `json:"root"`
	Kind                    string        `json:"kind"`
	Evidence                []string      `json:"evidence"`
	Requirements            []Requirement `json:"requirements"`
	References              []Reference   `json:"references"`
	Interfaces              []Interface   `json:"-"`
	MavenConditions         []string      `json:"-"` // Fixed codes from the already parsed POM.
	MavenExtensions         bool          `json:"-"` // Maven build extensions are declared.
	Files                   int64         `json:"files"`
	Bytes                   int64         `json:"bytes"`
}

type Diagnostic struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Document holds observations extracted from one complete manifest.
type Document struct {
	Projects     []Project
	Requirements []Requirement
	References   []Reference
	Diagnostics  []Diagnostic
	// WorkspaceDeclared preserves explicit empty Maven aggregators for the
	// structural assessment adapter. It is parser metadata, not a declaration.
	WorkspaceDeclared bool `json:"-"`
}

type Counts struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}

type Role struct {
	Name  string `json:"name"`
	Basis string `json:"basis"`
	Counts
}

type Configuration struct {
	Path         string        `json:"path"`
	Requirements []Requirement `json:"requirements"`
	References   []Reference   `json:"references"`
}

type Report struct {
	Status           string          `json:"status"`
	Source           string          `json:"source"`
	Tree             string          `json:"tree,omitempty"`
	Attribution      string          `json:"attribution"`
	MaxManifestBytes int64           `json:"max_manifest_bytes"`
	Projects         []Project       `json:"projects"`
	Configurations   []Configuration `json:"configurations"`
	Composition      []Role          `json:"composition"`
	Unassigned       Counts          `json:"unassigned"`
	Ambiguous        Counts          `json:"ambiguous"`
	OmittedFiles     int64           `json:"omitted_files"`
	Diagnostics      []Diagnostic    `json:"diagnostics"`
}

func withheldVersionDiagnostic(name string) Diagnostic {
	return Diagnostic{Path: name, Code: "version-withheld", Message: "A version contains an assignment, expression tail or credential-like text and was withheld."}
}

func withheldValueDiagnostic(name string) Diagnostic {
	return Diagnostic{Path: name, Code: "value-withheld", Message: "A value contains URL credentials, a query or credential-like text and was withheld."}
}
