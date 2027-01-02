package dircuemap

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/war-and-code/dircue/v2/internal/lockfiles"
	"github.com/war-and-code/dircue/v2/internal/manifestfacts"
	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/internal/resolution"
	"github.com/war-and-code/dircue/v2/internal/scanner"
	"github.com/war-and-code/dircue/v2/internal/structure"
	"github.com/war-and-code/dircue/v2/internal/targets"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// SnapshotSchemaVersion identifies the envelope independently of section versions.
const SnapshotSchemaVersion = "2.0.0"

// SnapshotOptions composes one selected inventory. Source and resolution
// options live in Map. A zero digest scope skips the optional directory walk.
type SnapshotOptions struct {
	// Targets enables independent file identity and inspection budgets and implies resolution units.
	Targets *TargetLimits
	// ScopeSHA256 optionally identifies the caller's root selection, independently of source revision.
	ScopeSHA256                               string
	Contexts                                  []GenerationContext
	MetricsScope                              string
	MetricsMaxFileBytes                       int64
	IncludeFiles, NPMWorkspaceLocks           bool
	LockfilesPerEcosystem                     int
	LockfileBytes, LockfileInputBytes         int64
	Map                                       Options
	Projects, Metrics, Lockfiles, Assessment  bool
	Content, Shapes, Artifacts, SuppressNames bool
	Structure                                 *StructuralOptions
}

// StructuralOptions requires a separately selected, trusted local worker.
type StructuralOptions struct {
	Worker              string
	Functions, Hotspots bool
	MaxFileBytes        int64
	Timeout             time.Duration
}

type TargetLimits = targets.Limits

// TargetInventory is the saved inventory, without the scanner's collector methods.
type TargetInventory targets.Report

type Target = targets.Entry
type TargetAssociation = targets.Association
type TargetIdentity = targets.Identity
type TargetInspection = targets.Inspection
type TargetCoverage = targets.Coverage
type ManifestFact = manifestfacts.File
type CatalogEntry = manifestfacts.CatalogEntry
type ManifestFacts = manifestfacts.Report
type Profile = profile.Report
type ContentReport = scanner.ContentReport

// SnapshotReport carries compatible profile and graph sections produced by
// the same scan. Each section retains its own coverage and omission evidence.
type SnapshotReport struct {
	Selection     *SnapshotSelection  `json:"selection,omitempty"`
	Contexts      []GenerationContext `json:"contexts,omitempty"`
	Targets       *TargetInventory    `json:"targets,omitempty"`
	ManifestFacts *ManifestFacts      `json:"manifest_facts,omitempty"`
	SchemaVersion string              `json:"schema_version"`
	Kind          string              `json:"kind"`
	Map           mapdoc.Document     `json:"map"`
	Profile       *Profile            `json:"profile"`
	Content       *ContentReport      `json:"content,omitempty"`
}

type snapshotRequest struct {
	options SnapshotOptions
	report  SnapshotReport
	content *scanner.SnapshotContent
	targets *scanner.SnapshotTargets
	facts   *manifestfacts.Collector
}

func (r *snapshotRequest) configure(o *scanner.Options) error {
	q := r.options
	if q.ScopeSHA256 != "" && !hexDigest.MatchString(q.ScopeSHA256) {
		return errors.New("selection digest must be lowercase SHA-256")
	}
	contexts, err := canonicalContexts(q.Contexts)
	if err != nil {
		return err
	}
	r.report.Contexts = contexts
	r.report.Selection = selection(o, q.ScopeSHA256)
	if q.Targets != nil {
		limits, err := targets.NormalizeLimits(*q.Targets)
		if err != nil {
			return err
		}
		r.targets = &scanner.SnapshotTargets{Limits: limits}
		o.Targets = r.targets
	}
	if o.ResolutionUnits {
		r.facts = manifestfacts.New()
		o.ManifestFacts = r.facts
	}
	o.SharedReads = true
	o.Projects = q.Projects
	o.Lockfiles = q.Lockfiles
	o.NPMWorkspaceLocks = q.NPMWorkspaceLocks
	if q.LockfilesPerEcosystem != 0 || q.LockfileBytes != 0 || q.LockfileInputBytes != 0 {
		if !q.Lockfiles && !q.NPMWorkspaceLocks && !q.Assessment {
			return errors.New("lockfile limits require lockfile inspection")
		}
		if q.LockfilesPerEcosystem < 0 || q.LockfilesPerEcosystem > lockfiles.MaxLockfiles || q.LockfileBytes < 0 || q.LockfileBytes > lockfiles.MaxFileBytes || q.LockfileInputBytes < 0 || q.LockfileInputBytes > lockfiles.MaxInputBytes {
			return errors.New("invalid snapshot lockfile limits")
		}
		o.LockfileLimits = lockfiles.Limits{EcosystemPools: true, Lockfiles: q.LockfilesPerEcosystem, FileBytes: q.LockfileBytes, InputBytes: q.LockfileInputBytes}
	}
	if q.IncludeFiles && !q.Metrics && q.Structure == nil {
		return errors.New("per-file observations require metrics or structure")
	}
	if !q.Metrics && (q.MetricsScope != "" || q.MetricsMaxFileBytes != 0) {
		return errors.New("metrics controls require metrics")
	}
	if q.SuppressNames && !q.Shapes {
		return errors.New("suppressing field names requires shapes")
	}
	o.Assessment = q.Assessment
	if q.Metrics {
		o.Metrics = &scanner.MetricsOptions{Scope: q.MetricsScope, MaxFileBytes: q.MetricsMaxFileBytes, IncludeFiles: q.IncludeFiles}
		if err := o.Metrics.Validate(); err != nil {
			return err
		}
	}
	if q.Structure != nil {
		worker, err := structure.New(structure.Options(*q.Structure))
		if err != nil {
			return err
		}
		o.Structure = worker
		o.StructureFiles = q.IncludeFiles
	}
	if q.Content || q.Shapes || q.Artifacts {
		r.content = &scanner.SnapshotContent{Shapes: q.Shapes, Artifacts: q.Artifacts, SuppressNames: q.SuppressNames}
		o.Content = r.content
	}
	return nil
}

// Snapshot produces one envelope without rerunning source selection between
// sections. No structural worker is invoked unless explicitly selected.
func Snapshot(ctx context.Context, root string, opts SnapshotOptions) (SnapshotReport, error) {
	if opts.Targets != nil {
		opts.Map.ResolutionUnits = true
	}
	if opts.Map.DigestScope == "" {
		opts.Map.DigestScope = "off"
	}
	r := snapshotRequest{options: opts}
	d, err := build(ctx, root, opts.Map, nil, &r)
	if err != nil {
		return SnapshotReport{}, err
	}
	r.report.SchemaVersion = SnapshotSchemaVersion
	r.report.Kind = "snapshot"
	r.report.Map = d
	r.report.Profile.Root = "."
	r.report.qualifyAncestorInputs()
	if r.content != nil {
		r.report.Content = r.content.Report
	}
	if r.targets != nil {
		r.targets.Report.Associate(&d)
		r.report.Targets = (*TargetInventory)(r.targets.Report)
	}
	r.report.ManifestFacts = r.facts.Result()
	if _, err := r.report.resolveContexts(); err != nil {
		return SnapshotReport{}, err
	}
	return r.report, nil
}

// Use the scanner's selected tree, including explicit subtree replay. Never
// infer an ancestor from a directory name or inspect above the selected root.
func (s *SnapshotReport) gitSubtree() bool {
	if s.Map.Source.Mode == "git" {
		for _, warning := range s.Profile.Warnings {
			if warning.Code == "git_subtree_ancestor_attributes_uninspected" {
				return true
			}
		}
	}
	return false
}

const (
	uninspectedAncestors     = "git_subtree_ancestor_inputs_uninspected"
	outsideParent            = "parent_outside_inventory"
	missingCentralInput      = "missing_central_package_input"
	msbuildVersionExpression = "msbuild_version_expression_unevaluated"
)

// Both a Git subtree and a directory scan disclose that ancestors were not
// inspected. Only the subtree is known to have a repository above it, so a
// directory scan needs evidence in the selected inputs before this qualifies
// an otherwise complete local unit.
func (s *SnapshotReport) qualifyAncestorInputs() {
	subtree := s.gitSubtree()
	if s.Selection != nil {
		directory := s.Map.Source.Mode == "directory"
		subtree = subtree || s.Selection.AncestorInputsUninspected && !directory
		s.Selection.AncestorInputsUninspected = subtree || directory
	}
	if r := s.Map.ResolutionUnits; r != nil {
		for i := range r.Units {
			u := &r.Units[i]
			if subtree {
				resolution.QualifyInputs(u, uninspectedAncestors)
			} else if reason := inheritedInputGap(u); reason != "" {
				resolution.QualifyInputs(u, reason)
			}
		}
	}
}

func inheritedInputGap(u *mapdoc.ResolutionUnit) string {
	switch u.Ecosystem {
	case "maven":
		for _, ref := range u.ExternalReferences {
			if ref.Kind == "parent" && ref.Reason == outsideParent {
				return outsideParent
			}
		}
	case "nuget":
		links := u.NuGetLinks
		if links == nil {
			return ""
		}
		for _, link := range links.Links {
			if strings.TrimSpace(link.ReferenceVersion) == "" && strings.TrimSpace(link.CentralVersion) == "" {
				return missingCentralInput
			}
			if strings.Contains(link.ReferenceVersion, "$(") || strings.Contains(link.CentralVersion, "$(") {
				return msbuildVersionExpression
			}
		}
	}
	return ""
}
