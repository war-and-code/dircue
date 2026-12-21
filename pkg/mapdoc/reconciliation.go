package mapdoc

// DependencyReconciliation compares retained declarations with one explicitly
// attached report at a time. Its observations are neither build nor SBOM verdicts.
type DependencyReconciliation struct {
	Version     string                 `json:"version"`
	RuleSet     string                 `json:"rule_set"`
	Coverage    Coverage               `json:"coverage"`
	Truncated   bool                   `json:"truncated"`
	Comparisons []DependencyComparison `json:"comparisons"`
}
type DependencyIdentity struct {
	Ecosystem  string `json:"ecosystem"`
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	Version    string `json:"version"`
	Type       string `json:"type"`
	Scope      string `json:"scope"`
	Optional   string `json:"optional"`
	Classifier string `json:"classifier,omitempty"`
}
type DependencyDeclaration struct {
	Kind      string     `json:"kind"`
	Value     string     `json:"value"`
	State     string     `json:"state"`
	Condition string     `json:"condition,omitempty"`
	Evidence  []Evidence `json:"evidence"`
}
type DependencyComparison struct {
	UnitID         string                `json:"unit_id"`
	Member         string                `json:"member"`
	ComponentID    string                `json:"component_id"`
	ReportID       string                `json:"report_id"`
	ReportKind     string                `json:"report_kind"`
	SourceBinding  string                `json:"source_binding"`
	ReportScope    string                `json:"report_scope"`
	ReportCoverage string                `json:"report_coverage"`
	Declaration    DependencyDeclaration `json:"declaration"`
	Identity       DependencyIdentity    `json:"identity"`
	State          string                `json:"state"`
	ReasonCodes    []string              `json:"reason_codes"`
	PackageIDs     []string              `json:"package_ids"`
}
