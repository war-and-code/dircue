// Package lockfiles compares a deliberately narrow subset of package
// declarations with checked-in lockfile records. It never resolves packages,
// performs a restore, or contacts a registry.
package lockfiles

import (
	"context"

	"github.com/war-and-code/dircue/v2/internal/declarations"
)

const (
	Provider                       = "dircue"
	ProviderVersion                = "1.1.0"
	LegacyProviderVersion          = "1.0.0"
	DefaultMaxInventoryPaths       = 200000
	DefaultMaxLockfiles            = 256
	MaxLockfiles                   = 4096
	MaxFileBytes             int64 = 32 << 20
	MaxInputBytes            int64 = 128 << 20
	DefaultMaxFileBytes      int64 = 1 << 20
	DefaultMaxInputBytes     int64 = 16 << 20
	DefaultMaxPackageNames         = 65536
	DefaultMaxContexts             = 4096
	DefaultMaxOutputBytes          = 16 << 20
)

type File struct {
	Path       string `json:"path"`
	Size       int64  `json:"bytes"`
	NonRegular bool   `json:"non_regular,omitempty"`
}

// ReadSelected reads bytes from the source snapshot already selected by the
// caller (a Git tree or confined directory). The module never opens paths.
type ReadSelected func(context.Context, string, int64) ([]byte, int64, error)

type Input struct {
	Source    string
	Tree      string
	Inventory []File
	// SelectedFiles is a bounded set of additional selected regular files that
	// may be read only through ReadSelected. It supports statically resolved
	// NuGet imports and custom lock paths without opening host paths.
	SelectedFiles         []File
	SelectedFilesComplete bool
	InventoryComplete     bool
	OmittedFiles          int64
	Declarations          declarations.Report
	ProjectRecords        []declarations.ProjectRecord
	// DeclarationOmissions lists omitted selected manifests and
	// DeclarationOmittedTrees lists selected directories that could not be
	// read. When DeclarationOmissionsAttributed is true every other
	// declaration omission is a file that is not a manifest, so ownership
	// checks can ignore omissions in unrelated paths; otherwise any
	// declaration omission blocks the checks it could affect.
	DeclarationOmissions           []string
	DeclarationOmittedTrees        []string
	DeclarationOmissionsAttributed bool
	ReadSelected                   ReadSelected
	// WorkspaceLocks enables the opt-in npm workspace association check. When
	// false, ancestor lockfiles retain the historical indeterminate behavior.
	WorkspaceLocks bool
	// ErrorPolicy "continue" retains later observations after a selected read
	// error; the default returns a wrapped error.
	ErrorPolicy string
}

type Limits struct {
	EcosystemPools bool  `json:"ecosystem_pools,omitempty"`
	InventoryPaths int   `json:"inventory_paths"`
	Lockfiles      int   `json:"lockfiles"`
	FileBytes      int64 `json:"file_bytes"`
	InputBytes     int64 `json:"input_bytes"`
	PackageNames   int   `json:"package_names"`
	Contexts       int   `json:"contexts"`
	OutputBytes    int   `json:"output_bytes"`
}

type Coverage struct {
	InventoryPaths  int   `json:"inventory_paths"`
	ProjectRecords  int   `json:"project_records"`
	LockCandidates  int   `json:"lock_candidates"`
	LockfilesRead   int   `json:"lockfiles_read"`
	InputBytes      int64 `json:"input_bytes"`
	PackageNames    int   `json:"package_names"`
	OmittedFiles    int64 `json:"omitted_files"`
	OmittedContexts int   `json:"omitted_contexts"`
}

// Context describes one statically associated project/lockfile pair. The
// association status is separate from the scoped comparison results.
// Context records an npm or NuGet project and its nearest supported lockfile
// association. AssociationState is observed, missing, unsupported,
// indeterminate, or not_applicable.
type Context struct {
	ProjectID        string         `json:"project_id"`
	Ecosystem        string         `json:"ecosystem"`
	ManifestPath     string         `json:"manifest_path"`
	LockfilePath     string         `json:"lockfile_path,omitempty"`
	AssociationState string         `json:"association_state"`
	LockfileVersion  string         `json:"lockfile_version,omitempty"`
	Checks           []Check        `json:"checks"`
	Boundaries       []Boundary     `json:"boundaries"`
	NuGetEvidence    *NuGetEvidence `json:"nuget_evidence,omitempty"`
}

// NuGetEvidence keeps three separate questions apart: whether a lockfile
// exists at a path the project could use (presence), whether that file is
// statically attributable to this project (ownership), and whether the named
// direct-package-presence check could be completed (check). Candidate paths
// and causes are bounded samples; their counts stay exact.
type NuGetEvidence struct {
	PresenceState         string       `json:"presence_state"`
	CandidateCount        int          `json:"candidate_count"`
	CandidatePaths        []string     `json:"candidate_paths"`
	OmittedCandidatePaths int          `json:"omitted_candidate_paths,omitempty"`
	OwnershipState        string       `json:"ownership_state"`
	PresenceReasons       []string     `json:"presence_reasons"`
	OwnershipReasons      []string     `json:"ownership_reasons"`
	LockPathBasis         string       `json:"lock_path_basis"`
	CheckState            string       `json:"check_state"`
	CheckReasons          []string     `json:"check_reasons"`
	Causes                []NuGetCause `json:"causes"`
	OmittedCauses         int          `json:"omitted_causes,omitempty"`
}

// NuGetCause names the selected file, and the SDK, import, or assignment in
// it, behind an uncertain presence, ownership, or check result. Reason uses
// the boundary reason vocabulary.
type NuGetCause struct {
	Reason string `json:"reason"`
	Path   string `json:"path"`
	Detail string `json:"detail,omitempty"`
}

// Check statuses describe only the named syntactic check. "match" never
// means that a package manager would produce the same resolved graph.
// Check reports one explicitly named comparison. Status is match, different,
// indeterminate, or not_applicable.
type Check struct {
	Name        string   `json:"name"`
	Status      string   `json:"status"`
	Compared    int      `json:"compared"`
	Missing     []string `json:"missing,omitempty"`
	Mismatched  []string `json:"mismatched,omitempty"`
	Unexpected  []string `json:"unexpected,omitempty"`
	Explanation string   `json:"explanation"`
}

// OutcomeReason returns the boundary reason that explains the context's
// association state, or "" when no boundary explains it (for example an npm
// project without direct dependencies). The npm v11 shrinkwrap selection note
// annotates the selected file and never explains an outcome.
func (c Context) OutcomeReason() string {
	for _, b := range c.Boundaries {
		if b.Reason != "npm-v11-shrinkwrap-selection" {
			return b.Reason
		}
	}
	return ""
}

type Boundary struct {
	Path   string `json:"path,omitempty"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

type Diagnostic struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Report summarizes bounded inspection of the selected inventory. Status is
// complete, partial, or skipped and describes coverage, not dependency health.
type Report struct {
	BudgetOmissions map[string]map[string]int64 `json:"budget_omissions,omitempty"`
	Provider        string                      `json:"provider"`
	ProviderVersion string                      `json:"provider_version"`
	Status          string                      `json:"status"`
	Source          string                      `json:"source"`
	Tree            string                      `json:"tree,omitempty"`
	Semantics       []string                    `json:"semantics"`
	Limits          Limits                      `json:"limits"`
	Coverage        Coverage                    `json:"coverage"`
	Contexts        []Context                   `json:"contexts"`
	Diagnostics     []Diagnostic                `json:"diagnostics"`
}
