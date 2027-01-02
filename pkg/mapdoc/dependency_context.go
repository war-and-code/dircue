package mapdoc

import "net/url"

// ResolutionCondition names an observed construct. Presence alone does not
// establish which build path, profile, or command would run.
type ResolutionCondition struct {
	Path  string `json:"path"`
	Code  string `json:"code"`
	State string `json:"state"`
	// Package limits the condition to one declared package. An empty value
	// means that every declaration in the unit is affected.
	Package string `json:"package,omitempty"`
}

// NamespaceEvidence records matches within the declarations the adapter read.
type NamespaceEvidence struct {
	RulesSHA256 string           `json:"rules_sha256"`
	Status      string           `json:"status"`
	Matches     []NamespaceMatch `json:"matches"`
}
type NamespaceMatch struct {
	RuleID     string `json:"rule_id"`
	Manifest   string `json:"manifest"`
	Kind       string `json:"kind"`
	Coordinate string `json:"coordinate"`
}

// PackageSource reports only the sanitized origin of a declaration.
type PackageSource struct {
	Path    string `json:"path"`
	Section string `json:"section"`
	Origin  string `json:"origin,omitempty"`
	Status  string `json:"status"`
}

// A saved package source can contain an origin, never a URL with credentials,
// path, query or fragment. A qualified omission cannot claim an origin.
func validPackageSource(s PackageSource) bool {
	switch s.Status {
	case "origin":
		u, err := url.Parse(s.Origin)
		return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.Scheme+"://"+u.Host == s.Origin
	case "invalid", "local_path", "unresolved", "unsupported":
		return s.Origin == ""
	}
	return false
}
