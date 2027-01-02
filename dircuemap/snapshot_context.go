package dircuemap

import (
	"cmp"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/reportdiff"
	"github.com/war-and-code/dircue/v2/internal/scanner"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// SnapshotSelection records the selected population and limits that affect
// local comparisons. Scheduling and cache settings do not define a population.
type SnapshotSelection struct {
	Version     string `json:"version"`
	ScopeSHA256 string `json:"scope_sha256,omitempty"`
	// AncestorInputsUninspected is set for a Git subtree and for every
	// directory scan. A file above the scan root could affect the result.
	AncestorInputsUninspected bool   `json:"ancestor_inputs_uninspected,omitempty"`
	TreeSize                  int    `json:"tree_size"`
	FileBytes                 int64  `json:"file_bytes"`
	SummarizeTrees            bool   `json:"summarize_trees"`
	ErrorPolicy               string `json:"error_policy"`
	ResolutionWork            int    `json:"resolution_work"`
	ResolutionFiles           int    `json:"resolution_files"`
	ResolutionBytes           int64  `json:"resolution_bytes"`
	ResolutionLockfileBytes   int64  `json:"resolution_lockfile_bytes"`
}

func selection(o *scanner.Options, scope string) *SnapshotSelection {
	return &SnapshotSelection{Version: "1", ScopeSHA256: scope, TreeSize: o.MaxTreeSize, FileBytes: o.MaxFileBytes,
		SummarizeTrees: o.SummarizeTrees, ErrorPolicy: string(o.ErrorPolicy), ResolutionWork: o.ResolutionWork,
		ResolutionFiles: o.ResolutionMaxFiles, ResolutionBytes: o.ResolutionMaxBytes, ResolutionLockfileBytes: o.ResolutionLockfileBytes}
}

// GenerationContext is an opaque caller assertion scoped to a unit ID,
// member manifest path or inventory target ID and a caller-defined scope.
type GenerationContext struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Scope  string `json:"scope"`
	SHA256 string `json:"sha256"`
}

const (
	MaxContextBytes = 1 << 20
	MaxContexts     = 4096
)

var (
	contextScope = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	hexDigest    = regexp.MustCompile(`^[a-f0-9]{64}$`)
	errContext   = errors.New("invalid snapshot context: use unique unit, member or target IDs with a short scope label and lowercase SHA-256")
)

// ParseGenerationContexts reads a bounded JSON array of caller assertions.
// Snapshot additionally checks the bound IDs against its observed inventory.
func ParseGenerationContexts(data []byte) ([]GenerationContext, error) {
	if len(data) > MaxContextBytes {
		return nil, errors.New("snapshot contexts exceed 1 MiB")
	}
	raw, err := reportdiff.DecodeJSON(data)
	if errors.Is(err, reportdiff.ErrLimit) {
		return nil, err
	}
	if err != nil {
		return nil, errors.New("invalid snapshot context JSON: check syntax, encoding and duplicate keys")
	}
	rows, ok := raw.([]any)
	if !ok || len(rows) > MaxContexts {
		return nil, errContext
	}
	for _, row := range rows {
		m, ok := row.(map[string]any)
		if !ok || len(m) != 4 || m["kind"] == nil || m["id"] == nil || m["scope"] == nil || m["sha256"] == nil {
			return nil, errContext
		}
	}
	var c []GenerationContext
	if json.Unmarshal(data, &c) != nil {
		return nil, errContext
	}
	return canonicalContexts(c)
}

func compareContext(a, b GenerationContext) int {
	return cmp.Or(strings.Compare(a.Kind, b.Kind), strings.Compare(a.ID, b.ID), strings.Compare(a.Scope, b.Scope))
}

func canonicalContexts(in []GenerationContext) ([]GenerationContext, error) {
	if len(in) > MaxContexts {
		return nil, errContext
	}
	if len(in) == 0 {
		return nil, nil
	}
	out := slices.Clone(in)
	for _, c := range out {
		if (c.Kind != "unit" && c.Kind != "member" && c.Kind != "target") || len(c.ID) == 0 || len(c.ID) > 2048 || !utf8.ValidString(c.ID) || strings.IndexFunc(c.ID, unicode.IsControl) >= 0 || !contextScope.MatchString(c.Scope) || !hexDigest.MatchString(c.SHA256) {
			return nil, errContext
		}
	}
	slices.SortFunc(out, compareContext)
	for i := 1; i < len(out); i++ {
		if compareContext(out[i-1], out[i]) == 0 {
			return nil, errContext
		}
	}
	if data, err := json.Marshal(out); err != nil || len(data) > MaxContextBytes {
		return nil, errContext
	}
	return out, nil
}

type contextSubject struct{ kind, id string }

// Resolve only the requested IDs. A target has its own identity, independent
// of the units with which it may be associated.
func (s *SnapshotReport) resolveContexts() (map[contextSubject]*mapdoc.ResolutionUnit, error) {
	if len(s.Contexts) == 0 {
		return nil, nil
	}
	missing := make(map[contextSubject]bool, len(s.Contexts))
	for _, c := range s.Contexts {
		missing[contextSubject{c.Kind, c.ID}] = true
	}
	owners := make(map[contextSubject]*mapdoc.ResolutionUnit, len(missing))
	resolve := func(k contextSubject, u *mapdoc.ResolutionUnit) {
		if missing[k] {
			owners[k] = u
			delete(missing, k)
		}
	}
	if r := s.Map.ResolutionUnits; r != nil {
		for i := range r.Units {
			u := &r.Units[i]
			resolve(contextSubject{"unit", u.ID}, u)
			for _, p := range u.Members {
				resolve(contextSubject{"member", p}, u)
			}
		}
	}
	if s.Targets != nil {
		for _, e := range s.Targets.Entries {
			resolve(contextSubject{"target", e.ID}, nil)
		}
	}
	if len(missing) > 0 {
		return nil, errors.New("snapshot context references an unobserved ID")
	}
	return owners, nil
}
