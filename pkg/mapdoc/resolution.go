package mapdoc

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"
)

const ResolutionFingerprintRuleSet = "path-content-sha256-v1"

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
	AdapterVersion     string             `json:"adapter_version,omitempty"`
	GradleDependencies []GradleDependency `json:"gradle_dependencies,omitempty"`

	Conditions         []ResolutionCondition         `json:"conditions,omitempty"`
	NamespaceEvidence  *NamespaceEvidence            `json:"namespace_evidence,omitempty"`
	PackageSources     []PackageSource               `json:"package_sources,omitempty"`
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

// ResolutionDigest hashes the ASCII domain followed by sorted unique UTF-8 paths, each
// framed with its unsigned big-endian uint64 byte length, followed by the raw
// 32-byte SHA-256 content digest. Roles do not alter the digest.
func ResolutionDigest(inputs []ResolutionInput) string {
	pairs := map[string]string{}
	for _, in := range inputs {
		if prior, ok := pairs[in.Path]; ok && prior != in.SHA256 {
			return ""
		}
		pairs[in.Path] = in.SHA256
	}
	paths := []string{}
	for p := range pairs {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	h := sha256.New()
	h.Write([]byte("dircue-resolution-inputs\x00" + ResolutionFingerprintRuleSet + "\x00"))
	var n [8]byte
	for _, p := range paths {
		b, err := hex.DecodeString(pairs[p])
		if validatePath(p) != nil || p == "." || err != nil || len(b) != 32 {
			return ""
		}
		binary.BigEndian.PutUint64(n[:], uint64(len([]byte(p))))
		h.Write(n[:])
		h.Write([]byte(p))
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func validateResolution(r *ResolutionReport) error {
	if r.Version == "" || r.RuleSet == "" || r.Units == nil || r.Unassigned == nil {
		return fmt.Errorf("missing inventory metadata")
	}
	ids := map[string]bool{}
	owners := map[string]bool{}
	for _, u := range r.Units {
		if u.ID == "" || ids[u.ID] || u.Ecosystem == "" || validatePath(u.Root) != nil || u.Members == nil || u.Inputs == nil || u.ReasonCodes == nil || u.Relationships == nil || u.ExternalReferences == nil {
			return fmt.Errorf("invalid or duplicate unit")
		}
		ids[u.ID] = true
		for _, p := range u.Members {
			if owners[p] || validatePath(p) != nil {
				return fmt.Errorf("invalid or ambiguous member")
			}
			owners[p] = true
		}
		for _, v := range []string{u.Coverage.LocalMembership, u.Coverage.LocalInputs, u.Coverage.ExternalInputs} {
			if !validCoverage(CoverageStatus(v)) {
				return fmt.Errorf("invalid unit coverage")
			}
		}
		paths := map[string]bool{}
		for _, x := range u.Inputs {
			if paths[x.Path] || validatePath(x.Path) != nil || x.Status == "" || len(x.Roles) == 0 {
				return fmt.Errorf("invalid resolution input")
			}
			paths[x.Path] = true
			if x.Status == "complete" {
				if _, err := hex.DecodeString(x.SHA256); err != nil || len(x.SHA256) != 64 || x.SHA256 != strings.ToLower(x.SHA256) {
					return fmt.Errorf("invalid content digest")
				}
			} else if x.SHA256 != "" || u.Fingerprint.Status == "complete" {
				return fmt.Errorf("incomplete input with digest")
			}
		}
		for _, edge := range u.Relationships {
			if validatePath(edge.From) != nil || validatePath(edge.To) != nil || validatePath(edge.Evidence) != nil || edge.Kind == "" {
				return fmt.Errorf("invalid input relationship")
			}
		}
		for _, ref := range u.ExternalReferences {
			if validatePath(ref.From) != nil || ref.Kind == "" || ref.Reason == "" {
				return fmt.Errorf("invalid external reference")
			}
		}
		for _, d := range u.GradleDependencies {
			if u.Ecosystem != "gradle" || !paths[d.Evidence] || d.Configuration == "" || d.Value == "" || !slices.Contains([]string{"dependency", "platform", "constraint", "constraint_platform"}, d.Kind) || !slices.Contains([]string{"declared", "unresolved"}, d.State) {
				return fmt.Errorf("invalid Gradle dependency")
			}
		}
		for _, c := range u.Conditions {
			if c.Code == "" || validatePath(c.Path) != nil {
				return fmt.Errorf("invalid resolution condition")
			}
		}
		for _, s := range u.PackageSources {
			if !paths[s.Path] || s.Status == "" || s.Section == "" {
				return fmt.Errorf("invalid package source evidence")
			}
		}
		if ns := u.NamespaceEvidence; ns != nil {
			if len(ns.RulesSHA256) != 64 || !fullObjectID.MatchString(ns.RulesSHA256) || ns.Matches == nil || len(ns.Matches) > 1024 || !slices.Contains([]string{"complete", "partial", "unsupported"}, ns.Status) {
				return fmt.Errorf("invalid namespace evidence")
			}
			for _, m := range ns.Matches {
				if !paths[m.Manifest] || m.Kind == "" || m.Coordinate == "" || len(m.RuleID) != 32 {
					return fmt.Errorf("invalid namespace match")
				}
			}
		}
		fp := u.Fingerprint
		if fp.Algorithm != "sha256" || fp.RuleSet == "" {
			return fmt.Errorf("unsupported fingerprint")
		}
		switch fp.Status {
		case "complete":
			if !r.InventoryComplete || u.Coverage.LocalInputs != "complete" || u.Coverage.LocalMembership != "complete" || len(u.Members) == 0 || len(paths) == 0 || len(fp.Digest) != 64 {
				return fmt.Errorf("unqualified fingerprint")
			}
			if fp.RuleSet == ResolutionFingerprintRuleSet && fp.Digest != ResolutionDigest(u.Inputs) {
				return fmt.Errorf("fingerprint mismatch")
			}
		case "partial":
			if fp.Digest != "" {
				return fmt.Errorf("partial fingerprint with digest")
			}
		default:
			return fmt.Errorf("invalid fingerprint status")
		}
	}
	for _, x := range r.Unassigned {
		if validatePath(x.Path) != nil || owners[x.Path] || x.Reason == "" {
			return fmt.Errorf("invalid unassigned manifest")
		}
		owners[x.Path] = true
	}
	return nil
}
