package dircuemap

// ReconciliationSchemaVersion identifies the JSON contract emitted by Reconcile.
const ReconciliationSchemaVersion = "1.0.0"

const (
	MaxReportAttachments = 32
	MaxAttachmentBytes   = 16 << 20
	MaxAttachmentsBytes  = 64 << 20
	MaxBindingsBytes     = 1 << 20
	MaxReportBindings    = 1024
)

// ReportAttachment supplies exact report bytes. The API never opens paths.
type ReportAttachment struct {
	Kind string
	Data []byte
}

// ReportBinding is a caller assertion, never authentication. A report may
// have multiple distinct subjects. RootRefSHA256 hashes a report-local ref.
type ReportBinding struct {
	ReportSHA256   string `json:"report_sha256"`
	SnapshotSHA256 string `json:"snapshot_sha256,omitempty"`
	SourceTree     string `json:"source_tree,omitempty"`
	UnitID         string `json:"unit_id,omitempty"`
	MemberID       string `json:"member_id,omitempty"`
	TargetID       string `json:"target_id,omitempty"`
	Scope          string `json:"scope,omitempty"`
	Framework      string `json:"framework,omitempty"`
	Runtime        string `json:"runtime,omitempty"`
	ContextSHA256  string `json:"context_sha256,omitempty"`
	RootRefSHA256  string `json:"root_ref_sha256,omitempty"`
	Coverage       string `json:"coverage,omitempty"`
}

// ReconcileLimits are shared across the set. Zero selects the default.
type ReconcileLimits struct {
	Components  int `json:"components"`
	Edges       int `json:"edges"`
	Visits      int `json:"visits"`
	Rows        int `json:"rows"`
	OutputBytes int `json:"output_bytes"`
}

// ReconcileOptions scopes the supplied reports and bounds their joint evaluation.
type ReconcileOptions struct {
	Bindings []ReportBinding
	Limits   ReconcileLimits
}

// Reconciliation records separate observations for each distinct report.
// Summary counts cannot substitute for report- and scope-specific evidence.
type Reconciliation struct {
	SchemaVersion string                `json:"schema_version"`
	Kind          string                `json:"kind"`
	Snapshot      SnapshotIdentity      `json:"snapshot"`
	Limits        ReconcileLimits       `json:"limits"`
	Coverage      string                `json:"coverage"`
	Reasons       []string              `json:"reasons"`
	OmittedRows   int                   `json:"omitted_rows"`
	Reports       []ReconciledReport    `json:"reports"`
	Summary       ReconciliationSummary `json:"summary"`
}

// ReconciliationSummary combines attribution counts and comparison outcomes across distinct reports.
type ReconciliationSummary struct {
	AttributionFacts
	UniqueMatches int `json:"unique_matches"`
	Disagreements int `json:"disagreements"`
	Missing       int `json:"missing"`
	Indeterminate int `json:"indeterminate"`
	Conflicts     int `json:"conflicts"`
}

// AttributionFacts separates inventory, relationships and attribution coverage.
type AttributionFacts struct {
	Shape                 string            `json:"shape"`
	InventoryCoverage     string            `json:"inventory_coverage"`
	GraphCoverage         string            `json:"graph_coverage"`
	AttributionCoverage   string            `json:"attribution_coverage"`
	HasDependenciesGraph  bool              `json:"has_dependencies_graph"`
	HasOccurrences        bool              `json:"has_occurrences"`
	ComponentCount        int               `json:"component_count"`
	ComponentsMissingPURL int               `json:"components_missing_purl"`
	DuplicatePURLCount    int               `json:"duplicate_purl_count"`
	ConflictingIdentities int               `json:"conflicting_identities"`
	Unattributed          int               `json:"unattributed"`
	UnattributedSample    []string          `json:"unattributed_sample"`
	Ambiguous             int               `json:"ambiguous"`
	OpaqueNodes           int               `json:"opaque_nodes"`
	Edges                 int               `json:"edges"`
	UnresolvedRefs        int               `json:"unresolved_refs"`
	DuplicateRefs         int               `json:"duplicate_refs"`
	Unreachable           int               `json:"unreachable"`
	Shared                int               `json:"shared"`
	OmittedComponents     int               `json:"omitted_components"`
	OmittedEdges          int               `json:"omitted_edges"`
	OmittedTraversals     int               `json:"omitted_traversals"`
	Units                 []UnitAttribution `json:"units"`
	RootedUnits           []RootEvidence    `json:"rooted_units"`
}

// ReconciledReport preserves one report’s inventory, caller assertions and comparison evidence.
type ReconciledReport struct {
	AttributionFacts
	SHA256                string              `json:"sha256"`
	Kind                  string              `json:"kind"`
	SourceStatus          string              `json:"source_status"`
	Copies                int                 `json:"copies"`
	CompositionAggregates []string            `json:"composition_aggregates,omitempty"`
	SpecVersion           string              `json:"spec_version,omitempty"`
	Generator             string              `json:"generator,omitempty"`
	GeneratorVersion      string              `json:"generator_version,omitempty"`
	Coverage              string              `json:"coverage"`
	Reasons               []string            `json:"reasons"`
	OmittedRows           int                 `json:"omitted_rows"`
	Bindings              []BindingEvidence   `json:"bindings"`
	Components            []ComponentEvidence `json:"components"`
	Attributions          []Attribution       `json:"attributions"`
	Comparisons           []PackageComparison `json:"comparisons"`
}

// BindingEvidence records how a caller assertion aligns with saved source, context and root evidence.
type BindingEvidence struct {
	Assertion          ReportBinding `json:"assertion"`
	ID                 string        `json:"id"`
	SourceStatus       string        `json:"source_status"`
	ContextStatus      string        `json:"context_status"`
	SavedContextSHA256 string        `json:"saved_context_sha256,omitempty"`
	RootStatus         string        `json:"root_status"`
}

// UnitAttribution counts components and reports linked to one resolution unit.
type UnitAttribution struct {
	UnitID     string `json:"unit_id"`
	Components int    `json:"components"`
	Reports    int    `json:"reports"`
}

// RootEvidence describes a candidate dependency root and the completeness of its traversal.
type RootEvidence struct {
	ReportSHA256 string `json:"report_sha256"`
	UnitID       string `json:"unit_id,omitempty"`
	MemberID     string `json:"member_id,omitempty"`
	TargetID     string `json:"target_id,omitempty"`
	BindingID    string `json:"binding_id,omitempty"`
	Component    int    `json:"component"`
	Basis        string `json:"basis"`
	Adjacency    string `json:"adjacency"`
	Complete     bool   `json:"complete"`
}

// ComponentEvidence describes one report-local component, indexed in inventory order from zero.
type ComponentEvidence struct {
	Scope        string `json:"scope,omitempty"`
	HashConflict bool   `json:"hash_conflict"`
	Index        int    `json:"index"`
	RefSHA256    string `json:"ref_sha256,omitempty"`
	PURL         string `json:"purl,omitempty"`
	Version      string `json:"version,omitempty"`
	Conflict     bool   `json:"conflict"`
	Adjacency    string `json:"adjacency"`
	Reachability string `json:"reachability"`
	Attribution  string `json:"attribution"`
}

// Attribution links a component to a subject through an occurrence, caller assertion or graph path.
type Attribution struct {
	Component int    `json:"component"`
	UnitID    string `json:"unit_id,omitempty"`
	MemberID  string `json:"member_id,omitempty"`
	TargetID  string `json:"target_id,omitempty"`
	BindingID string `json:"binding_id,omitempty"`
	Basis     string `json:"basis"`
	Root      *int   `json:"root,omitempty"`
	Depth     int    `json:"depth,omitempty"`
}

// PackageComparison separates package presence, attribution and directness for a saved declaration.
type PackageComparison struct {
	UnitID             string   `json:"unit_id"`
	MemberID           string   `json:"member_id"`
	TargetID           string   `json:"target_id,omitempty"`
	BindingID          string   `json:"binding_id,omitempty"`
	Scope              string   `json:"scope,omitempty"`
	Framework          string   `json:"framework,omitempty"`
	Runtime            string   `json:"runtime,omitempty"`
	RuleSet            string   `json:"rule_set"`
	Coordinate         string   `json:"coordinate,omitempty"`
	Key                string   `json:"key,omitempty"`
	ObservedVersion    string   `json:"observed_version,omitempty"`
	DeclaredVersion    string   `json:"declared_version,omitempty"`
	VersionSource      string   `json:"version_source,omitempty"`
	DeclaredScope      string   `json:"declared_scope,omitempty"`
	ObservedFrameworks []string `json:"observed_frameworks,omitempty"`
	ObservedRuntimes   []string `json:"observed_runtimes,omitempty"`
	Presence           string   `json:"presence"`
	Attribution        string   `json:"attribution"`
	DirectEdge         string   `json:"direct_edge"`
	Status             string   `json:"status"`
	Reason             string   `json:"reason,omitempty"`
	Components         []int    `json:"components"`
}
