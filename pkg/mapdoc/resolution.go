package mapdoc

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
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
		if (in.Status != "" && in.Status != "complete") || len(in.SHA256) != 2*sha256.Size || !resolutionFilePath(in.Path) {
			return ""
		}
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
		if err != nil {
			return ""
		}
		binary.BigEndian.PutUint64(n[:], uint64(len(p)))
		h.Write(n[:])
		h.Write([]byte(p))
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// normalizeResolution treats unordered evidence collections as sets while
// leaving duplicate keyed records for validation to reject.
func normalizeResolution(r *ResolutionReport) {
	for i := range r.Units {
		u := &r.Units[i]
		slices.Sort(u.Members)
		u.Members = slices.Compact(u.Members)
		slices.Sort(u.ReasonCodes)
		u.ReasonCodes = slices.Compact(u.ReasonCodes)
		for j := range u.Inputs {
			slices.Sort(u.Inputs[j].Roles)
			u.Inputs[j].Roles = slices.Compact(u.Inputs[j].Roles)
		}
		slices.SortFunc(u.Inputs, func(a, b ResolutionInput) int { return strings.Compare(a.Path, b.Path) })
		slices.SortFunc(u.Relationships, func(a, b ResolutionRelationship) int {
			return cmp.Or(strings.Compare(a.From, b.From), strings.Compare(a.Kind, b.Kind), strings.Compare(a.To, b.To), strings.Compare(a.Evidence, b.Evidence))
		})
		u.Relationships = slices.Compact(u.Relationships)
		slices.SortFunc(u.ExternalReferences, func(a, b ResolutionExternalReference) int {
			return cmp.Or(strings.Compare(a.From, b.From), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Value, b.Value), strings.Compare(a.Reason, b.Reason))
		})
		u.ExternalReferences = slices.Compact(u.ExternalReferences)
	}
	slices.SortFunc(r.Units, func(a, b ResolutionUnit) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(r.Unassigned, func(a, b ResolutionUnassigned) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Reason, b.Reason)
	})
}

func resolutionFilePath(p string) bool {
	return p != "." && utf8.ValidString(p) && !strings.ContainsRune(p, 0) && validatePath(p) == nil
}
func resolutionHex(s string) bool {
	if len(s) != 2*sha256.Size {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil && s == strings.ToLower(s)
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
		if r.RuleSet == "maven-local-inputs-v1" && u.Ecosystem != "maven" {
			return fmt.Errorf("invalid ecosystem for Maven inventory")
		}
		if u.Ecosystem == "maven" {
			manifest := strings.TrimPrefix(u.ID, "maven:")
			if manifest == u.ID || !resolutionFilePath(manifest) || path.Base(manifest) != "pom.xml" || path.Dir(manifest) != u.Root {
				return fmt.Errorf("invalid maven unit identity")
			}
		}
		for _, reason := range u.ReasonCodes {
			if strings.TrimSpace(reason) == "" {
				return fmt.Errorf("empty reason code")
			}
		}
		for _, p := range u.Members {
			if owners[p] || !resolutionFilePath(p) {
				return fmt.Errorf("invalid or ambiguous member")
			}
			owners[p] = true
		}
		for _, v := range []string{u.Coverage.LocalMembership, u.Coverage.LocalInputs, u.Coverage.ExternalInputs} {
			if !validCoverage(CoverageStatus(v)) {
				return fmt.Errorf("invalid unit coverage")
			}
		}

		rolesByPath := map[string][]string{}
		for _, x := range u.Inputs {
			if rolesByPath[x.Path] != nil || !resolutionFilePath(x.Path) || strings.TrimSpace(x.Status) == "" || len(x.Roles) == 0 {
				return fmt.Errorf("invalid resolution input")
			}

			rolesByPath[x.Path] = x.Roles
			for _, role := range x.Roles {
				if strings.TrimSpace(role) == "" {
					return fmt.Errorf("empty input role")
				}
			}
			if x.Status == "complete" {
				if !resolutionHex(x.SHA256) {
					return fmt.Errorf("invalid content digest")
				}
			} else if x.SHA256 != "" || u.Fingerprint.Status == "complete" {
				return fmt.Errorf("incomplete input with digest")
			}
		}
		for _, edge := range u.Relationships {
			if !resolutionFilePath(edge.From) || !resolutionFilePath(edge.To) || !resolutionFilePath(edge.Evidence) || edge.Kind == "" {
				return fmt.Errorf("invalid input relationship")
			}
		}
		for _, ref := range u.ExternalReferences {
			if !resolutionFilePath(ref.From) || ref.Kind == "" || ref.Reason == "" {
				return fmt.Errorf("invalid external reference")
			}
		}
		fp := u.Fingerprint
		if fp.Algorithm != "sha256" || fp.RuleSet == "" {
			return fmt.Errorf("unsupported fingerprint")
		}
		switch fp.Status {
		case "complete":
			if !r.InventoryComplete || u.Coverage.LocalInputs != "complete" || u.Coverage.LocalMembership != "complete" || len(u.Members) == 0 || len(rolesByPath) == 0 || !resolutionHex(fp.Digest) {
				return fmt.Errorf("unqualified fingerprint")
			}
			for _, member := range u.Members {
				if rolesByPath[member] == nil {
					return fmt.Errorf("complete unit member missing input")
				}
				if u.Ecosystem == "maven" && !slices.Contains(rolesByPath[member], "manifest") {
					return fmt.Errorf("maven member missing manifest role")
				}
			}
			if u.Ecosystem == "maven" && !slices.Contains(u.Members, strings.TrimPrefix(u.ID, "maven:")) {
				return fmt.Errorf("maven unit missing root member")
			}
			if r.RuleSet == "maven-local-inputs-v1" {
				for _, edge := range u.Relationships {
					if edge.Evidence != edge.From || rolesByPath[edge.From] == nil || rolesByPath[edge.To] == nil {
						return fmt.Errorf("complete unit relationship missing input evidence")
					}
					role := edge.Kind
					if role == "module" {
						role = "manifest"
					} else if role != "parent" && role != "bom-import" {
						return fmt.Errorf("unknown Maven relationship")
					}
					if !slices.Contains(rolesByPath[edge.To], role) {
						return fmt.Errorf("Maven relationship missing target role")
					}
				}
				for _, ref := range u.ExternalReferences {
					if rolesByPath[ref.From] == nil {
						return fmt.Errorf("complete unit external reference missing input")
					}
				}
				if len(u.ReasonCodes) > 0 {
					return fmt.Errorf("complete unit has qualification reasons")
				}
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
		if !resolutionFilePath(x.Path) || owners[x.Path] || strings.TrimSpace(x.Reason) == "" {
			return fmt.Errorf("invalid unassigned manifest")
		}
		owners[x.Path] = true
	}
	return nil
}
