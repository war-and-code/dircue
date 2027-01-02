package dircuemap

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/manifestfacts"
	"github.com/war-and-code/dircue/v2/internal/reportdiff"
	"github.com/war-and-code/dircue/v2/internal/targets"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
	"github.com/war-and-code/dircue/v2/schema"
)

// ErrInvalidReportBinding identifies malformed or conflicting assertions and unknown subjects.
var ErrInvalidReportBinding = errors.New("invalid, conflicting or unobserved report binding")

var errBindingLimit = errors.Join(ErrInvalidReportBinding, ErrReportTooLarge)

func evidenceDigest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// ParseReportBindings rejects duplicate keys, unrecognized fields and invalid
// assertions. Reconcile also checks the supplied report and subject identities.
func ParseReportBindings(data []byte) ([]ReportBinding, error) {
	if len(data) > MaxBindingsBytes {
		return nil, errBindingLimit
	}
	raw, err := reportdiff.DecodeJSON(data)
	if rows, ok := raw.([]any); errors.Is(err, reportdiff.ErrLimit) || ok && len(rows) > MaxReportBindings {
		return nil, errBindingLimit
	}
	if err != nil || schema.ValidateReportBindings(raw) != nil {
		return nil, ErrInvalidReportBinding
	}
	var bindings []ReportBinding
	if json.Unmarshal(data, &bindings) != nil {
		return nil, ErrInvalidReportBinding
	}
	return canonicalBindings(bindings)
}

func canonicalBindings(rows []ReportBinding) ([]ReportBinding, error) {
	if len(rows) > MaxReportBindings {
		return nil, errBindingLimit
	}
	out := slices.Clone(rows)
	seen := map[ReportBinding]bool{}
	for _, b := range out {
		if len(b.UnitID) > 4096 || len(b.MemberID) > 4096 || len(b.TargetID) > 2048 {
			return nil, ErrInvalidReportBinding
		}
		for _, s := range []string{b.UnitID, b.MemberID, b.TargetID} {
			if !utf8.ValidString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0 {
				return nil, ErrInvalidReportBinding
			}
		}
		if len(b.ReportSHA256) != 64 || !hexDigest.MatchString(b.ReportSHA256) || b.SourceTree != "" && !gitTreeID(b.SourceTree) {
			return nil, ErrInvalidReportBinding
		}
		for _, d := range []string{b.SnapshotSHA256, b.ContextSHA256, b.RootRefSHA256} {
			if d != "" && (len(d) != 64 || !hexDigest.MatchString(d)) {
				return nil, ErrInvalidReportBinding
			}
		}
		for _, v := range []string{b.Scope, b.Framework, b.Runtime} {
			if v != "" && (!contextScope.MatchString(v) || manifestfacts.WithholdVersion(v)) {
				return nil, ErrInvalidReportBinding
			}
		}
		if b.Coverage != "" && b.Coverage != "complete" && b.Coverage != "partial" && b.Coverage != "unknown" {
			return nil, ErrInvalidReportBinding
		}
		if b.Scope == "" && (b.ContextSHA256 != "" || b.Coverage == "complete") {
			return nil, ErrInvalidReportBinding
		}
		if b.UnitID == "" && b.MemberID == "" && b.TargetID == "" && (b.RootRefSHA256 != "" || b.ContextSHA256 != "" || b.Framework != "" || b.Runtime != "") {
			return nil, ErrInvalidReportBinding
		}
		k := bindingKey(b)
		if seen[k] {
			return nil, ErrInvalidReportBinding
		}
		seen[k] = true
	}
	if v, _ := json.Marshal(out); len(v) > MaxBindingsBytes {
		return nil, errBindingLimit
	}
	slices.SortFunc(out, func(a, b ReportBinding) int {
		for _, p := range [][2]string{{a.ReportSHA256, b.ReportSHA256}, {a.UnitID, b.UnitID}, {a.MemberID, b.MemberID}, {a.TargetID, b.TargetID}, {a.Scope, b.Scope}, {a.Framework, b.Framework}, {a.Runtime, b.Runtime}} {
			if n := strings.Compare(p[0], p[1]); n != 0 {
				return n
			}
		}
		return 0
	})
	return out, nil
}
func bindingKey(b ReportBinding) ReportBinding {
	b.ContextSHA256, b.RootRefSHA256, b.SnapshotSHA256, b.SourceTree, b.Coverage = "", "", "", "", ""
	return b
}
func gitTreeID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil && strings.ToLower(s) == s
}

type subject struct{ unit, member, target string }

func (s subject) empty() bool { return s == (subject{}) }

type subjectIndex struct {
	units    map[string]*mapdoc.ResolutionUnit
	members  map[string]string
	paths    map[string][]subject
	targets  map[string]*Target
	derived  map[string][]TargetAssociation
	contexts map[contextSubject]map[string]string
}

func indexSubjects(s *savedSnapshot) *subjectIndex {
	x := &subjectIndex{
		units: map[string]*mapdoc.ResolutionUnit{}, members: map[string]string{},
		paths: map[string][]subject{}, targets: map[string]*Target{},
		contexts: map[contextSubject]map[string]string{},
	}
	if r := s.Map.ResolutionUnits; r != nil {
		for i := range r.Units {
			u := &r.Units[i]
			if len(u.ID) > 4096 {
				return nil
			}
			x.units[u.ID] = u
			for _, m := range u.Members {
				if len(m) > 4096 {
					return nil
				}
				x.members[m] = u.ID
			}
			for _, in := range u.Inputs {
				x.paths[in.Path] = append(x.paths[in.Path], subject{unit: u.ID})
			}
		}
	}
	// A member path names that member even if it also supplies inherited inputs.
	for p, owner := range x.members {
		x.paths[p] = []subject{{unit: owner, member: p}}
	}
	if s.Targets != nil {
		for i := range s.Targets.Entries {
			t := &s.Targets.Entries[i]
			x.targets[t.ID] = t
			if t.ParentArchive == "" && len(x.paths[t.Path]) == 0 {
				x.paths[t.Path] = []subject{{target: t.ID}}
			}
		}
	}
	for _, c := range s.Contexts {
		k := contextSubject{c.Kind, c.ID}
		if x.contexts[k] == nil {
			x.contexts[k] = map[string]string{}
		}
		x.contexts[k][c.Scope] = c.SHA256
	}
	return x
}

// Rebuild the bounded association index only for combined target/unit
// assertions. Existing IDs alone cannot prove that they belong together.
func (x *subjectIndex) associated(s *savedSnapshot, t *Target, c subject) bool {
	if x.derived == nil {
		inventory := targets.Report(*s.Targets)
		inventory.Omissions = maps.Clone(inventory.Omissions)
		inventory.Entries = slices.Clone(inventory.Entries)
		for i := range inventory.Entries {
			e := &inventory.Entries[i]
			e.Roles = slices.Clone(e.Roles)
		}
		inventory.Associate(&s.Map)
		x.derived = make(map[string][]TargetAssociation, len(inventory.Entries))
		for _, e := range inventory.Entries {
			x.derived[e.ID] = e.Associations
		}
	}
	return slices.ContainsFunc(t.Associations, func(a TargetAssociation) bool {
		return a.UnitID == c.unit && a.Relation != "scope_hint" && (c.member == "" || c.member == a.MemberID) &&
			slices.Contains(x.derived[t.ID], a)
	})
}

type claim struct {
	BindingEvidence
	subject
	manifestTarget bool
}

// A declared artifact can belong to a member without being the manifest
// named by an occurrence. Only the manifest itself is interchangeable.
func (c claim) acceptsOccurrence(o Attribution) bool {
	return compatible(o, c.subject) && (c.target == "" || c.manifestTarget || c.target == o.TargetID)
}

func (x *subjectIndex) resolve(s *savedSnapshot, b ReportBinding) (claim, error) {
	c := claim{
		subject: subject{b.UnitID, b.MemberID, b.TargetID}, BindingEvidence: BindingEvidence{Assertion: b,
			SourceStatus: "unverified", ContextStatus: "absent", RootStatus: "unspecified"},
	}
	if b.UnitID != "" && x.units[b.UnitID] == nil {
		return claim{}, ErrInvalidReportBinding
	}
	if b.MemberID != "" {
		// mapdoc.Validate guarantees unique manifest ownership.
		owner := x.members[b.MemberID]
		if owner == "" || c.unit != "" && c.unit != owner {
			return claim{}, ErrInvalidReportBinding
		}
		c.unit = owner
	}
	if b.TargetID != "" {
		t := x.targets[b.TargetID]
		if t == nil {
			return claim{}, ErrInvalidReportBinding
		}
		if c.unit != "" && !x.associated(s, t, c.subject) {
			return claim{}, ErrInvalidReportBinding
		}
		c.manifestTarget = t.ParentArchive == "" && t.Path == c.member
	}
	if b.SourceTree != "" || b.SnapshotSHA256 != "" {
		c.SourceStatus = "matched_assertion"
		if b.SnapshotSHA256 != "" && b.SnapshotSHA256 != s.identity.SHA256 || b.SourceTree != "" && b.SourceTree != s.identity.Tree {
			c.SourceStatus = "mismatch"
		}
	}
	if b.ContextSHA256 != "" {
		c.ContextStatus = "unverified"
	}
	for _, k := range []contextSubject{{"target", c.target}, {"member", c.member}, {"unit", c.unit}} {
		if scopes := x.contexts[k]; len(scopes) > 0 {
			c.SavedContextSHA256 = scopes[b.Scope]
			switch {
			case c.SavedContextSHA256 == "":
				c.ContextStatus = "scope_mismatch"
			case b.ContextSHA256 == "":
				c.ContextStatus = "unverified"
			case c.SavedContextSHA256 != b.ContextSHA256:
				c.ContextStatus = "mismatch"
			default:
				c.ContextStatus = "matched_assertion"
			}
			break
		}
	}
	body, _ := json.Marshal(b)
	c.ID = evidenceDigest(body)
	return c, nil
}
