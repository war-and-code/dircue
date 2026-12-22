// Package mapdoc defines dircue's portable, deterministic map document.
package mapdoc

const SchemaVersion = "1.0.0"

const QuestionSourceBinding = "source_binding"

type NodeKind string

const (
	NodeContent    NodeKind = "content"
	NodeComponent  NodeKind = "component"
	NodeDeployable NodeKind = "deployable"
	NodeInterface  NodeKind = "interface"
	NodeCapability NodeKind = "capability"
	NodePackage    NodeKind = "package"
	NodeToolRun    NodeKind = "tool_run"
)

type EdgeType string

const (
	EdgeContains           EdgeType = "contains"
	EdgeMemberOf           EdgeType = "member_of"
	EdgeDependsOnLocal     EdgeType = "depends_on_local"
	EdgeDependsOn          EdgeType = "depends_on"
	EdgeBuilds             EdgeType = "builds"
	EdgeRuns               EdgeType = "runs"
	EdgeExposes            EdgeType = "exposes"
	EdgeDeclares           EdgeType = "declares"
	EdgeUsesCapability     EdgeType = "uses_capability"
	EdgePackagedIn         EdgeType = "packaged_in"
	EdgeAnalyzedBy         EdgeType = "analyzed_by"
	EdgeReferencesArtifact EdgeType = "references_artifact"
	// EdgeConflictsWith is reserved for a later schema that has an observer
	// capable of producing evidence-backed conflict relationships. Validation
	// intentionally rejects it in schema 1.0.0.
	EdgeConflictsWith EdgeType = "conflicts_with"
)

type CoverageStatus string

const (
	CoverageComplete CoverageStatus = "complete"
	CoveragePartial  CoverageStatus = "partial"
	CoverageUnknown  CoverageStatus = "unknown"
)

type EvidenceBasis string

const (
	BasisDeclaredConfig    EvidenceBasis = "declared_config"
	BasisCodeSyntax        EvidenceBasis = "code_syntax"
	BasisResolvedReference EvidenceBasis = "resolved_reference"
	BasisProviderReported  EvidenceBasis = "provider_reported"
	BasisRuleInferred      EvidenceBasis = "rule_inferred"
	BasisFilenameHint      EvidenceBasis = "filename_hint"
)

type EvidenceSource string

const (
	SourceFile          EvidenceSource = "file"
	SourceDirectory     EvidenceSource = "directory"
	SourceConfiguration EvidenceSource = "configuration"
	SourceCode          EvidenceSource = "code"
	SourceComment       EvidenceSource = "comment"
	SourceDocstring     EvidenceSource = "docstring"
	SourceDocumentation EvidenceSource = "documentation"
)

// ResourceEnforcement is an opt-in report of the active resource backend.
type ResourceEnforcement struct {
	Backend                string  `json:"enforcement_backend"`
	MemoryBytes            int64   `json:"memory_bytes,omitempty"`
	CPUs                   float64 `json:"cpus,omitempty"`
	MemoryPeakBytes        uint64  `json:"memory_peak_bytes,omitempty"`
	OOMEvents              uint64  `json:"oom_events,omitempty"`
	OOMKillEvents          uint64  `json:"oom_kill_events,omitempty"`
	MeasurementsIncomplete bool    `json:"measurements_incomplete,omitempty"`
}
type Document struct {
	EffectiveSettings        []EffectiveSetting        `json:"effective_settings,omitempty"`
	ResourceEnforcement      *ResourceEnforcement      `json:"resource_enforcement,omitempty"`
	DependencyReconciliation *DependencyReconciliation `json:"dependency_reconciliation,omitempty"`
	ResolutionUnits          *ResolutionReport         `json:"resolution_units,omitempty"`
	SchemaVersion            string                    `json:"schema_version"`
	Kind                     string                    `json:"kind"`
	Status                   CoverageStatus            `json:"status"`
	Source                   Source                    `json:"source"`
	Coverage                 []QuestionCoverage        `json:"coverage"`
	CoverageLedger           []CoverageLedgerEntry     `json:"coverage_ledger"`
	AnalyzerCoverage         []AnalyzerCoverageEntry   `json:"analyzer_coverage"`
	AnalyzerBlindSpots       []AnalyzerBlindSpot       `json:"analyzer_blind_spots"`
	Nodes                    []Node                    `json:"nodes"`
	Edges                    []Edge                    `json:"edges"`
}

// AnalyzerCoverageEntry accounts for one component, language, and analyzer.
// CoveredFiles is provider-reported evidence, never proof of exhaustive coverage.
type AnalyzerCoverageEntry struct {
	ComponentID        string   `json:"component_id"`
	Language           string   `json:"language"`
	LanguageBasis      string   `json:"language_basis"`
	Tool               string   `json:"tool"`
	DescriptorVersion  string   `json:"descriptor_version"`
	DescriptorSource   string   `json:"descriptor_source"`
	ExpectedApplicable bool     `json:"expected_applicable"`
	Ran                bool     `json:"ran"`
	CoveredFiles       []string `json:"covered_files"`
	NotCovered         string   `json:"not_covered"`
	Reason             string   `json:"reason"`
}

type AnalyzerBlindSpot struct {
	Reason  string `json:"reason"`
	Entries int    `json:"entries"`
}

// CoverageLedgerEntry records only coverage a supplied provider report actually
// disclosed. An empty CoveredFiles list is unknown coverage, not a clean run.
type CoverageLedgerEntry struct {
	Tool         string   `json:"tool"`
	ReportKind   string   `json:"report_kind"`
	Scope        string   `json:"scope"`
	Binding      string   `json:"binding"`
	Ran          bool     `json:"ran"`
	CoveredFiles []string `json:"covered_files"`
	State        string   `json:"state"`
	Reason       string   `json:"reason"`
}

type Source struct {
	Mode     string  `json:"mode"`
	Revision string  `json:"revision,omitempty"`
	Commit   string  `json:"commit,omitempty"`
	Tree     string  `json:"tree,omitempty"`
	Digest   *Digest `json:"digest,omitempty"`
}

// Digest binds a directory snapshot only when the producer actually read the
// declared scope. A cheap metadata-only map should leave Digest nil and report
// source_binding as unknown or partial in question coverage.
//
// Normalization names the clean-direction transformation applied to file
// content before hashing: "git_normalized" applies .gitattributes text/eol
// CRLF→LF conversion; "raw" hashes every byte as-is. The field is optional for
// backward compatibility and is always set when the algorithm is "git-sha1" or
// "git-sha256".
type Digest struct {
	Algorithm     string `json:"algorithm"`
	Scope         string `json:"scope"`
	Normalization string `json:"normalization,omitempty"`
	Value         string `json:"value"`
}

type Coverage struct {
	Status  CoverageStatus `json:"status"`
	Reasons []string       `json:"reasons"`
}

type QuestionCoverage struct {
	Question string `json:"question"`
	Scope    string `json:"scope"`
	Coverage
}

type Node struct {
	ID            string            `json:"id"`
	Kind          NodeKind          `json:"kind"`
	Name          string            `json:"name,omitempty"`
	Paths         []string          `json:"paths"`
	Discriminator string            `json:"discriminator,omitempty"`
	Coverage      Coverage          `json:"coverage"`
	Evidence      []Evidence        `json:"evidence"`
	Properties    map[string]string `json:"properties,omitempty"`
	Facts         []Fact            `json:"facts,omitempty"`
}

// Fact retains an attributable observation about a node when it is not itself
// a node or relationship. It can represent manifest requirements, unresolved
// references, declared interfaces, metrics, and provider annotations.
type Fact struct {
	Kind       string            `json:"kind"`
	Name       string            `json:"name,omitempty"`
	Value      string            `json:"value,omitempty"`
	State      string            `json:"state,omitempty"`
	Condition  string            `json:"condition,omitempty"`
	Properties map[string]string `json:"properties,omitempty"`
	Coverage   Coverage          `json:"coverage"`
	Evidence   []Evidence        `json:"evidence"`
}

type Edge struct {
	ID            string            `json:"id"`
	Type          EdgeType          `json:"type"`
	From          string            `json:"from"`
	To            string            `json:"to"`
	Discriminator string            `json:"discriminator,omitempty"`
	Coverage      Coverage          `json:"coverage"`
	Evidence      []Evidence        `json:"evidence"`
	Properties    map[string]string `json:"properties,omitempty"`
}

type Evidence struct {
	Basis      EvidenceBasis  `json:"basis"`
	Path       string         `json:"path"`
	Span       *Span          `json:"span,omitempty"`
	SourceKind EvidenceSource `json:"source_kind"`
	Rule       *Producer      `json:"rule,omitempty"`
	Provider   *Producer      `json:"provider,omitempty"`
}

type Span struct {
	StartLine   int `json:"start_line"`
	StartColumn int `json:"start_column,omitempty"`
	EndLine     int `json:"end_line"`
	EndColumn   int `json:"end_column,omitempty"`
}

type Producer struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

// EffectiveSetting records the resolved invocation policy separately from observations.
// Library producers can omit the list when no CLI policy was applied.
type EffectiveSetting struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Unit     string `json:"unit"`
	Category string `json:"category"`
	Origin   string `json:"origin"`
}
