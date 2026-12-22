package mapdoc

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

const NuGetLinksRuleSet = "nuget-direct-links-v1"

type NuGetLinks struct {
	RuleSet string      `json:"rule_set"`
	Status  string      `json:"status"`
	Links   []NuGetLink `json:"links"`
}
type NuGetLink struct {
	Project          string `json:"project"`
	ReferencePath    string `json:"reference_path"`
	PackageID        string `json:"package_id"`
	ReferenceVersion string `json:"reference_version,omitempty"`
	CentralPath      string `json:"central_path,omitempty"`
	CentralVersion   string `json:"central_version,omitempty"`
	LockPath         string `json:"lock_path,omitempty"`
	TargetGroup      string `json:"target_group,omitempty"`
	Requested        string `json:"requested,omitempty"`
	Resolved         string `json:"resolved,omitempty"`
	State            string `json:"state"`
	Reason           string `json:"reason,omitempty"`
}

func normalizeNuGetLinks(m *NuGetLinks) {
	if m == nil {
		return
	}
	slices.SortFunc(m.Links, func(a, b NuGetLink) int {
		return cmp.Or(strings.Compare(a.Project, b.Project), strings.Compare(strings.ToLower(a.PackageID), strings.ToLower(b.PackageID)), strings.Compare(a.PackageID, b.PackageID), strings.Compare(a.TargetGroup, b.TargetGroup), strings.Compare(a.ReferencePath, b.ReferencePath), strings.Compare(a.CentralPath, b.CentralPath), strings.Compare(a.LockPath, b.LockPath), strings.Compare(a.ReferenceVersion, b.ReferenceVersion), strings.Compare(a.CentralVersion, b.CentralVersion), strings.Compare(a.Requested, b.Requested), strings.Compare(a.Resolved, b.Resolved), strings.Compare(a.State, b.State), strings.Compare(a.Reason, b.Reason))
	})
	m.Links = slices.Compact(m.Links)
}
func validateNuGetLinks(u ResolutionUnit, roles map[string][]string) error {
	m := u.NuGetLinks
	if m == nil {
		return nil
	}
	if u.Ecosystem != "nuget" || m.RuleSet != NuGetLinksRuleSet || !slices.Contains([]string{"complete", "partial"}, m.Status) || m.Links == nil || len(m.Links) > 4096 {
		return fmt.Errorf("invalid NuGet links")
	}
	seen := map[NuGetLink]bool{}
	for _, x := range m.Links {
		if seen[x] {
			return fmt.Errorf("duplicate NuGet link")
		}
		seen[x] = true
		if !slices.Contains(u.Members, x.Project) || x.ReferencePath != x.Project || !slices.Contains(roles[x.ReferencePath], "manifest-or-import") || x.PackageID == "" || !slices.Contains([]string{"match", "different", "missing", "indeterminate"}, x.State) || (x.State == "indeterminate") != (x.Reason != "") {
			return fmt.Errorf("invalid NuGet link")
		}
		if x.CentralPath != "" && !slices.Contains(roles[x.CentralPath], "manifest-or-import") || x.LockPath != "" && !slices.Contains(roles[x.LockPath], "lockfile") {
			return fmt.Errorf("invalid NuGet link input")
		}
		if x.State != "indeterminate" && (x.LockPath == "" || x.TargetGroup == "") {
			return fmt.Errorf("incomplete NuGet link")
		}
		if (x.State == "match" || x.State == "different") && (x.Requested == "" || (x.ReferenceVersion == "" && x.CentralVersion == "")) {
			return fmt.Errorf("incomplete NuGet comparison")
		}
		if x.State == "missing" && (x.Requested != "" || x.Resolved != "") {
			return fmt.Errorf("invalid missing NuGet link")
		}
		if m.Status == "complete" && x.State == "indeterminate" {
			return fmt.Errorf("invalid complete NuGet links")
		}
		for _, s := range []string{x.PackageID, x.ReferenceVersion, x.CentralVersion, x.TargetGroup, x.Requested, x.Resolved, x.Reason} {
			if len(s) > 4096 || strings.ContainsRune(s, 0) {
				return fmt.Errorf("invalid NuGet link value")
			}
		}
	}
	return nil
}
