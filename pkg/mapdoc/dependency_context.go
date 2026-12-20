package mapdoc

// ResolutionCondition names an observed construct. Presence alone does not
// establish which build path, profile, or command would run.
type ResolutionCondition struct {
	Path string `json:"path"`
	Code string `json:"code"`
}

// NamespaceEvidence records matches within the declarations the adapter read.
type NamespaceEvidence struct {
	RulesSHA256 string           `json:"rules_sha256"`
	Status      string           `json:"status"`
	Matches     []NamespaceMatch `json:"matches"`
}
type NamespaceMatch struct {
	RuleID     string `json:"rule_id"`
	Manifest   string `json:"manifest"`
	Kind       string `json:"kind"`
	Coordinate string `json:"coordinate"`
}

// PackageSource reports only the sanitized origin of a declaration.
type PackageSource struct {
	Path    string `json:"path"`
	Section string `json:"section"`
	Origin  string `json:"origin,omitempty"`
	Status  string `json:"status"`
}
