package mapdoc

type ResolutionInput struct {
	Path   string   `json:"path"`
	Roles  []string `json:"roles"`
	SHA256 string   `json:"sha256,omitempty"`
	Status string   `json:"status"`
}
type ResolutionExternalReference struct {
	From   string `json:"from"`
	Kind   string `json:"kind"`
	Value  string `json:"value"`
	Reason string `json:"reason"`
}
type ResolutionRelationship struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Kind     string `json:"kind"`
	Evidence string `json:"evidence"`
}
type ResolutionCoverage struct {
	LocalMembership string `json:"local_membership"`
	LocalInputs     string `json:"local_inputs"`
	ExternalInputs  string `json:"external_inputs"`
}
type ResolutionFingerprint struct {
	Algorithm string `json:"algorithm"`
	RuleSet   string `json:"rule_set"`
	Digest    string `json:"digest,omitempty"`
	Status    string `json:"status"`
}
type ResolutionUnit struct {
	ID                 string                        `json:"id"`
	Ecosystem          string                        `json:"ecosystem"`
	Root               string                        `json:"root"`
	Members            []string                      `json:"members"`
	Inputs             []ResolutionInput             `json:"inputs"`
	ExternalReferences []ResolutionExternalReference `json:"external_references"`
	Relationships      []ResolutionRelationship      `json:"relationships"`
	Coverage           ResolutionCoverage            `json:"coverage"`
	ReasonCodes        []string                      `json:"reason_codes"`
	Fingerprint        ResolutionFingerprint         `json:"fingerprint"`
}
type ResolutionUnassigned struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}
type ResolutionReport struct {
	InventoryComplete bool                   `json:"inventory_complete"`
	Version           string                 `json:"version"`
	RuleSet           string                 `json:"rule_set"`
	Units             []ResolutionUnit       `json:"units"`
	Unassigned        []ResolutionUnassigned `json:"unassigned"`
}
