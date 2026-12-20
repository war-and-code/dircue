// Package customroute builds inert unit plans from caller-supplied descriptors.
package customroute

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"golang.org/x/mod/semver"

	"github.com/war-and-code/dircue/internal/resolutionrules"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

const (
	MaxBytes       = 1 << 20
	MaxProposals   = 4096
	MaxOutputBytes = 8 << 20
)

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

var placeholder = regexp.MustCompile(`\{[^{}]*\}`)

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
	if err := ValidateJSON(data); err != nil {
		return file, fmt.Errorf("invalid descriptor JSON: %w", err)
	}
	if err := exactFields(data); err != nil {
		return file, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&file); err != nil {
		return file, fmt.Errorf("invalid descriptor JSON")
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return file, fmt.Errorf("descriptor must contain one JSON value")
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
		if len(v.Ecosystems) == 0 || len(v.Ecosystems) > 32 || len(v.Prerequisites) > 16 || len(v.Argv) == 0 || len(v.Argv) > 32 || !identifier.MatchString(v.ExpectedCoverage) {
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
		for _, arg := range v.Argv {
			if arg == "" || len(arg) > 1024 || strings.ContainsAny(arg, "\x00\r\n") {
				return file, fmt.Errorf("invalid argument")
			}
			rem := placeholder.ReplaceAllStringFunc(arg, func(v string) string {
				if v == "{source}" || v == "{unit_root}" || v == "{report}" {
					return ""
				}
				return v
			})
			if strings.ContainsAny(rem, "{}") {
				return file, fmt.Errorf("unknown placeholder")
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

// ValidateJSON rejects duplicate object keys, invalid UTF-8, excess nesting and trailing values.
func ValidateJSON(data []byte) error {
	if !utf8.Valid(data) {
		return fmt.Errorf("invalid UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	var parse func(int) error
	parse = func(depth int) error {
		if depth > 32 {
			return fmt.Errorf("nesting limit")
		}
		t, err := d.Token()
		if err != nil {
			return fmt.Errorf("malformed JSON")
		}
		delim, ok := t.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				tok, err := d.Token()
				if err != nil {
					return fmt.Errorf("malformed object")
				}
				key, ok := tok.(string)
				if !ok || seen[key] {
					return fmt.Errorf("duplicate or invalid key")
				}
				seen[key] = true
				if err := parse(depth + 1); err != nil {
					return err
				}
			}
			_, err = d.Token()
			return err
		case '[':
			for d.More() {
				if err := parse(depth + 1); err != nil {
					return err
				}
			}
			_, err = d.Token()
			return err
		default:
			return fmt.Errorf("unexpected delimiter")
		}
	}
	if err := parse(0); err != nil {
		return err
	}
	_, err := d.Token()
	if err != io.EOF {
		return fmt.Errorf("extra JSON value")
	}
	return nil
}
func exactFields(data []byte) error {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(data, &root); err != nil || root == nil {
		return fmt.Errorf("descriptor must be an object")
	}
	if err := checkFields(root, []string{"version", "descriptors"}); err != nil {
		return err
	}
	var descriptors []map[string]json.RawMessage
	if err := json.Unmarshal(root["descriptors"], &descriptors); err != nil {
		return fmt.Errorf("descriptors must be an array")
	}
	for _, item := range descriptors {
		if item == nil {
			return fmt.Errorf("descriptor must be an object")
		}
		if err := checkFields(item, []string{"id", "version", "tool", "tool_version", "ecosystems", "prerequisites", "expected_coverage", "output_kind", "argv"}); err != nil {
			return err
		}
	}
	return nil
}
func checkFields(object map[string]json.RawMessage, allowed []string) error {
	if len(object) != len(allowed) {
		return fmt.Errorf("descriptor has missing or unknown fields")
	}
	for _, key := range allowed {
		value, ok := object[key]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fmt.Errorf("descriptor has missing or null fields")
		}
	}
	return nil
}

func Build(doc mapdoc.Document, reportBytes, descriptorBytes []byte, file File, expected map[string]string) (Result, error) {
	result := Result{Version: "1.0.0", Kind: "unit_routes", ReportSHA256: digest(reportBytes), DescriptorSHA256: digest(descriptorBytes), Proposals: []Proposal{}, Reasons: []string{"source_freshness_not_checked"}}
	if doc.ResolutionUnits == nil {
		result.Reasons = append(result.Reasons, "resolution_units_not_recorded")
		return result, nil
	}
	if len(file.Descriptors) == 0 || len(doc.ResolutionUnits.Units) > MaxProposals/len(file.Descriptors) {
		return Result{}, fmt.Errorf("unit routing proposals exceed %d limit", MaxProposals)
	}
	outputBytes := 1024
	sourceBound := false
	for _, coverage := range doc.Coverage {
		if coverage.Question == mapdoc.QuestionSourceBinding && coverage.Scope == "." && coverage.Status == mapdoc.CoverageComplete {
			sourceBound = true
		}
	}
	sourceBound = sourceBound && ((doc.Source.Mode == "git" && doc.Source.Tree != "") || (doc.Source.Mode == "directory" && doc.Source.Digest != nil && doc.Source.Digest.Value != ""))
	for _, unit := range doc.ResolutionUnits.Units {
		if len(unit.ID)+len(unit.Root) > MaxOutputBytes-outputBytes {
			return Result{}, fmt.Errorf("unit routing output exceeds %d-byte limit", MaxOutputBytes)
		}
		for _, d := range file.Descriptors {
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
			if !resolutionrules.Supported(doc.ResolutionUnits.Version, doc.ResolutionUnits.RuleSet, unit.Ecosystem, unit.AdapterVersion) {
				p.State = "unknown"
				p.Reasons = append(p.Reasons, "unsupported_resolution_version")
			}
			match := false
			for _, eco := range d.Ecosystems {
				if eco == unit.Ecosystem {
					match = true
				}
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
				v := Prerequisite{Name: name, Status: "unknown", Reason: "not_observed"}
				switch name {
				case "local_membership":
					v.Status = unit.Coverage.LocalMembership
				case "local_inputs":
					v.Status = unit.Coverage.LocalInputs
				case "external_inputs":
					v.Status = unit.Coverage.ExternalInputs
				case "source_binding":
					for _, c := range doc.Coverage {
						if c.Question == mapdoc.QuestionSourceBinding && c.Scope == "." {
							v.Status = string(c.Status)
							break
						}
					}
				}
				if v.Status != "complete" && v.Status != "partial" {
					v.Status = "unknown"
				}
				if name == "source_binding" && v.Status == "complete" && !sourceBound {
					v.Status = "unknown"
				}
				if v.Status == "complete" {
					v.Reason = ""
				} else if v.Status == "partial" {
					v.Reason = "evidence_incomplete"
					prerequisitePartial = true
				} else {
					v.Reason = "not_established"
					prerequisiteUnknown = true
				}
				p.Prerequisites = append(p.Prerequisites, v)
			}
			if p.State == "proposed" {
				if prerequisiteUnknown {
					p.State = "unknown"
				} else if prerequisitePartial {
					p.State = "blocked"
				}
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
	sort.Slice(result.Proposals, func(i, j int) bool {
		a, b := result.Proposals[i], result.Proposals[j]
		if a.UnitID != b.UnitID {
			return a.UnitID < b.UnitID
		}
		return a.DescriptorID < b.DescriptorID
	})
	return result, nil
}
