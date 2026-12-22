// Package customroute builds inert unit plans from caller-supplied descriptors.
package customroute

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/war-and-code/dircue/v2/internal/jsontext"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

const (
	MaxBytes       = 1 << 20
	MaxProposals   = 4096
	MaxOutputBytes = 8 << 20
)

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

var argument = regexp.MustCompile(`^([^{}\x00\r\n]|\{(source|unit_root|report)\})+$`)

type File struct {
	Version     string       `json:"version"`
	Descriptors []Descriptor `json:"descriptors"`
}
type Descriptor struct {
	ID               string   `json:"id"`
	Version          string   `json:"version"`
	Tool             string   `json:"tool"`
	ToolVersion      string   `json:"tool_version"`
	Ecosystems       []string `json:"ecosystems"`
	Prerequisites    []string `json:"prerequisites"`
	ExpectedCoverage string   `json:"expected_coverage"`
	OutputKind       string   `json:"output_kind"`
	Argv             []string `json:"argv"`
}
type Prerequisite struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}
type Proposal struct {
	DescriptorID      string         `json:"descriptor_id"`
	DescriptorVersion string         `json:"descriptor_version"`
	DescriptorSHA256  string         `json:"descriptor_sha256"`
	ReportSHA256      string         `json:"report_sha256"`
	UnitID            string         `json:"unit_id"`
	UnitRoot          string         `json:"unit_root"`
	InputDigest       string         `json:"input_digest,omitempty"`
	Tool              string         `json:"tool"`
	ToolVersion       string         `json:"tool_version"`
	State             string         `json:"state"`
	Reasons           []string       `json:"reasons"`
	Prerequisites     []Prerequisite `json:"prerequisites"`
	ExpectedCoverage  string         `json:"expected_coverage"`
	ObservedCoverage  string         `json:"observed_coverage"`
	OutputKind        string         `json:"output_kind"`
	Argv              []string       `json:"argv"`
	Executable        bool           `json:"executable"`
}
type Result struct {
	Version          string     `json:"version"`
	Kind             string     `json:"kind"`
	ReportSHA256     string     `json:"report_sha256"`
	DescriptorSHA256 string     `json:"descriptor_sha256"`
	Proposals        []Proposal `json:"proposals"`
	Reasons          []string   `json:"reasons"`
}

func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// Parse rejects unknown fields, duplicate object keys, and unbounded descriptors.
func Parse(data []byte) (File, error) {
	var file File
	if len(data) > MaxBytes {
		return file, fmt.Errorf("descriptor exceeds byte limit")
	}
	if err := jsontext.DecodeRecord(data, &file); err != nil {
		return File{}, fmt.Errorf("invalid descriptor JSON")
	}
	if file.Version != "1.0.0" || len(file.Descriptors) == 0 || len(file.Descriptors) > 64 {
		return file, fmt.Errorf("unsupported descriptor version or count")
	}
	seen := map[string]bool{}
	for _, v := range file.Descriptors {
		if !identifier.MatchString(v.ID) || seen[v.ID] {
			return file, fmt.Errorf("invalid or duplicate descriptor ID")
		}
		seen[v.ID] = true
		if !validVersion(v.Version) || !validVersion(v.ToolVersion) || !identifier.MatchString(v.Tool) || !identifier.MatchString(v.OutputKind) {
			return file, fmt.Errorf("invalid descriptor identity or version")
		}
		if len(v.Ecosystems) == 0 || len(v.Ecosystems) > 32 || v.Prerequisites == nil || len(v.Prerequisites) > 16 || len(v.Argv) == 0 || len(v.Argv) > 32 || !identifier.MatchString(v.ExpectedCoverage) {
			return file, fmt.Errorf("invalid descriptor bounds")
		}
		ecosystems := map[string]bool{}
		for _, e := range v.Ecosystems {
			if !identifier.MatchString(e) || ecosystems[e] {
				return file, fmt.Errorf("invalid or duplicate ecosystem")
			}
			ecosystems[e] = true
		}
		prereqs := map[string]bool{}
		for _, p := range v.Prerequisites {
			switch p {
			case "local_membership", "local_inputs", "external_inputs", "source_binding", "tool_available":
			default:
				return file, fmt.Errorf("unknown prerequisite")
			}
			if prereqs[p] {
				return file, fmt.Errorf("duplicate prerequisite")
			}
			prereqs[p] = true
		}
		for i, arg := range v.Argv {
			if len(arg) > 1024 || !argument.MatchString(arg) {
				return File{}, fmt.Errorf("invalid argument or placeholder")
			}
			if i == 0 && (strings.TrimSpace(arg) == "" || strings.Contains(arg, "{")) {
				return File{}, fmt.Errorf("command name must be literal")
			}
			flag, _, _ := strings.Cut(arg, "=")
			if strings.HasPrefix(flag, "-") && strings.Contains(flag, "{") {
				return File{}, fmt.Errorf("option names must be literal")
			}
		}
	}
	return file, nil
}

func validVersion(v string) bool {
	core, _, _ := strings.Cut(v, "-")
	core, _, _ = strings.Cut(core, "+")
	return len(v) <= 128 && semver.IsValid("v"+v) && strings.Count(core, ".") == 2
}

// Older maps allow opaque source identifiers. A route requires a complete
// tree identity in one of the formats the current map producer emits.
func supportedSource(s mapdoc.Source) bool {
	value := s.Tree
	switch s.Mode {
	case "git":
		if len(value) != 40 && len(value) != 64 {
			return false
		}
	case "directory":
		d := s.Digest
		if d == nil || !(d.Scope == "gitignore_filtered" && d.Normalization == "git_normalized" || d.Scope == "all_entries" && d.Normalization == "raw") {
			return false
		}
		value = d.Value
		if !(d.Algorithm == "git-sha1" && len(value) == 40 || d.Algorithm == "git-sha256" && len(value) == 64) {
			return false
		}
	default:
		return false
	}
	return strings.Trim(value, "0123456789abcdefABCDEF") == ""
}

func Build(doc mapdoc.Document, reportBytes, descriptorBytes []byte, file File, expected map[string]string) (Result, error) {
	result := Result{Version: "1.0.0", Kind: "unit_routes", ReportSHA256: digest(reportBytes), DescriptorSHA256: digest(descriptorBytes), Proposals: []Proposal{}, Reasons: []string{"source_freshness_not_checked"}}
	if doc.ResolutionUnits == nil {
		result.Reasons = append(result.Reasons, "resolution_units_not_recorded")
		return result, nil
	}
	if len(file.Descriptors) == 0 {
		return Result{}, fmt.Errorf("at least one routing descriptor is required")
	}
	filterNonmatching := len(doc.ResolutionUnits.Units) > MaxProposals/len(file.Descriptors)
	omittedNonmatching := false
	outputBytes := 1024
	sourceStatus := "unknown"
	for _, coverage := range doc.Coverage {
		if coverage.Question == mapdoc.QuestionSourceBinding && coverage.Scope == "." {
			sourceStatus = string(coverage.Status)
			break
		}
	}
	sourceBound := sourceStatus == "complete" && supportedSource(doc.Source)
	for _, unit := range doc.ResolutionUnits.Units {
		supported := resolutionrules.Supported(doc.ResolutionUnits.Version, doc.ResolutionUnits.RuleSet, unit.Ecosystem, unit.AdapterVersion)
		for _, d := range file.Descriptors {
			match := false
			for _, eco := range d.Ecosystems {
				if eco == unit.Ecosystem {
					match = true
					break
				}
			}
			if filterNonmatching && !match {
				omittedNonmatching = true
				continue
			}
			if len(result.Proposals) >= MaxProposals {
				return Result{}, fmt.Errorf("unit routing proposals exceed %d limit", MaxProposals)
			}
			p := Proposal{DescriptorID: d.ID, DescriptorVersion: d.Version, DescriptorSHA256: result.DescriptorSHA256, ReportSHA256: result.ReportSHA256, UnitID: unit.ID, UnitRoot: unit.Root, Tool: d.Tool, ToolVersion: d.ToolVersion, State: "proposed", Reasons: []string{"source_freshness_not_checked"}, Prerequisites: []Prerequisite{}, ExpectedCoverage: d.ExpectedCoverage, ObservedCoverage: "unknown", OutputKind: d.OutputKind, Argv: append([]string{}, d.Argv...)}
			if unit.Fingerprint.Status == "complete" && unit.Fingerprint.RuleSet == mapdoc.ResolutionFingerprintRuleSet {
				p.InputDigest = unit.Fingerprint.Digest
			} else {
				p.State = "unknown"
				p.Reasons = append(p.Reasons, "input_fingerprint_incomplete_or_unsupported")
			}
			if !sourceBound {
				p.State = "unknown"
				p.Reasons = append(p.Reasons, "source_binding_not_established")
			}
			if !supported {
				p.State = "unknown"
				p.Reasons = append(p.Reasons, "unsupported_resolution_version")
			}
			if !match {
				p.State = "not_applicable"
				p.Reasons = append(p.Reasons, "ecosystem_not_supported")
			}
			if want, ok := expected[unit.ID]; ok {
				if p.InputDigest == "" {
					if p.State != "not_applicable" {
						p.State = "unknown"
					}
					p.Reasons = append(p.Reasons, "expected_input_digest_unavailable")
				} else if want != p.InputDigest {
					if p.State != "not_applicable" {
						p.State = "blocked"
					}
					p.Reasons = append(p.Reasons, "expected_input_digest_mismatch")
				}
			}
			prerequisiteUnknown, prerequisitePartial := false, false
			for _, name := range d.Prerequisites {
				v := Prerequisite{Name: name, Status: "unknown"}
				switch name {
				case "local_membership":
					v.Status = unit.Coverage.LocalMembership
				case "local_inputs":
					v.Status = unit.Coverage.LocalInputs
				case "external_inputs":
					v.Status = unit.Coverage.ExternalInputs
				case "source_binding":
					v.Status = sourceStatus
				}
				if v.Status != "complete" && v.Status != "partial" {
					v.Status = "unknown"
				}
				if name == "source_binding" && v.Status == "complete" && !sourceBound {
					v.Status = "unknown"
				}
				if v.Status == "partial" {
					v.Reason = "evidence_incomplete"
					prerequisitePartial = true
				} else if v.Status == "unknown" {
					v.Reason = "not_established"
					prerequisiteUnknown = true
				}
				p.Prerequisites = append(p.Prerequisites, v)
			}
			if prerequisitePartial {
				p.Reasons = append(p.Reasons, "prerequisite_unmet")
			}
			if prerequisiteUnknown {
				p.Reasons = append(p.Reasons, "prerequisite_not_established")
			}
			if p.State == "proposed" && prerequisiteUnknown {
				p.State = "unknown"
			} else if p.State != "not_applicable" && p.State != "blocked" && prerequisitePartial && !prerequisiteUnknown && sourceBound && supported {
				p.State = "blocked"
			}
			encoded, err := json.MarshalIndent(p, "    ", "  ")
			if err != nil {
				return Result{}, err
			}
			outputBytes += len(encoded) + 8
			if outputBytes > MaxOutputBytes {
				return Result{}, fmt.Errorf("unit routing output exceeds %d-byte limit", MaxOutputBytes)
			}
			result.Proposals = append(result.Proposals, p)
		}
	}
	if omittedNonmatching {
		result.Reasons = append(result.Reasons, "non_applicable_pairs_omitted")
	}
	sort.Slice(result.Proposals, func(i, j int) bool {
		a, b := result.Proposals[i], result.Proposals[j]
		if a.UnitID != b.UnitID {
			return a.UnitID < b.UnitID
		}
		return a.DescriptorID < b.DescriptorID
	})
	return result, nil
}
