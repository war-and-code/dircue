package mapdoc

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/internal/resolutionrules"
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
	project := strings.TrimPrefix(u.ID, "nuget:")
	if !slices.Contains(u.Members, project) || !slices.Contains(roles[project], "manifest-or-import") {
		return fmt.Errorf("invalid NuGet link project")
	}
	complete := map[string]bool{}
	for _, in := range u.Inputs {
		complete[in.Path] = in.Status == "complete"
	}
	dir := path.Dir(project)
	central := ""
	for d := dir; ; d = path.Dir(d) {
		candidate := path.Join(d, "Directory.Packages.props")
		if slices.Contains(roles[candidate], "manifest-or-import") {
			central = candidate
			break
		}
		if d == "." {
			break
		}
	}
	specific := path.Join(dir, resolutionrules.NuGetProjectLockName(project))
	fallback := path.Join(dir, "packages.lock.json")
	type identity struct{ id, group string }
	seen := map[identity]string{}
	for _, x := range m.Links {
		if x.Project != project || x.ReferencePath != project || x.PackageID == "" || !slices.Contains([]string{"match", "different", "missing", "indeterminate"}, x.State) || (x.State == "indeterminate") != (x.Reason != "") {
			return fmt.Errorf("invalid NuGet link")
		}
		key := identity{strings.ToLower(x.PackageID), x.TargetGroup}
		if prior := seen[key]; prior != "" && (prior != "indeterminate" || x.State != "indeterminate") {
			return fmt.Errorf("conflicting NuGet observations")
		}
		seen[key] = x.State
		if x.CentralPath != central || x.CentralVersion != "" && central == "" ||
			x.LockPath != "" && (x.LockPath != specific && x.LockPath != fallback || !slices.Contains(roles[x.LockPath], "lockfile")) ||
			x.TargetGroup != "" && x.LockPath == "" || (x.Requested != "" || x.Resolved != "") && x.TargetGroup == "" {
			return fmt.Errorf("invalid NuGet link input")
		}
		for _, s := range []string{x.PackageID, x.ReferenceVersion, x.CentralVersion, x.TargetGroup, x.Requested, x.Resolved, x.Reason} {
			if len(s) > 4096 || strings.ContainsRune(s, 0) {
				return fmt.Errorf("invalid NuGet link value")
			}
		}
		if x.State == "indeterminate" {
			if m.Status == "complete" {
				return fmt.Errorf("invalid complete NuGet links")
			}
			continue
		}
		if !complete[project] || !complete[x.LockPath] || central != "" && !complete[central] || x.TargetGroup == "" ||
			!resolutionrules.LiteralNuGetID(x.PackageID) || (x.ReferenceVersion == "") == (x.CentralVersion == "") {
			return fmt.Errorf("incomplete NuGet link")
		}
		version := cmp.Or(x.ReferenceVersion, x.CentralVersion)
		if x.State == "missing" {
			if x.Requested != "" || x.Resolved != "" || !resolutionrules.PlainNuGetVersion(version) {
				return fmt.Errorf("invalid missing NuGet link")
			}
		} else if resolutionrules.NuGetRequestComparison(version, x.Requested) != x.State {
			return fmt.Errorf("inconsistent NuGet request comparison")
		}
	}
	return nil
}
