package mapdoc

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/ecosystems"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
)

// ResolutionFingerprintRuleSet identifies the path and content hashing format used by ResolutionDigest.
const ResolutionFingerprintRuleSet = "path-content-sha256-v1"

// ResolutionInput describes an observed local input and its content digest when complete.
type ResolutionInput struct {
	Path   string   `json:"path"`
	Roles  []string `json:"roles"`
	SHA256 string   `json:"sha256,omitempty"`
	Status string   `json:"status"`
}

// ResolutionExternalReference describes a reference whose target is outside the observed local inputs.
type ResolutionExternalReference struct {
	From   string `json:"from"`
	Kind   string `json:"kind"`
	Value  string `json:"value"`
	Reason string `json:"reason"`
}

// ResolutionRelationship records a relationship between local inputs and its evidence path.
type ResolutionRelationship struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Kind     string `json:"kind"`
	Evidence string `json:"evidence"`
}

// ResolutionCoverage distinguishes known unit membership from local input
// coverage. The Maven adapter always reports unknown external inputs.
type ResolutionCoverage struct {
	LocalMembership string `json:"local_membership"`
	LocalInputs     string `json:"local_inputs"`
	ExternalInputs  string `json:"external_inputs"`
}

// ResolutionFingerprint identifies the hashing rule for a unit's local inputs.
// Status is "complete" with a digest or "partial" without one.
type ResolutionFingerprint struct {
	Algorithm string `json:"algorithm"`
	RuleSet   string `json:"rule_set"`
	Digest    string `json:"digest,omitempty"`
	Status    string `json:"status"`
}

// ResolutionUnit groups related local manifests, inputs, relationships, and their coverage.
type ResolutionUnit struct {
	MavenManagement    *MavenManagementObservation `json:"maven_management,omitempty"`
	NuGetLinks         *NuGetLinks                 `json:"nuget_links,omitempty"`
	Lockfile           *ResolutionLockfile         `json:"lockfile,omitempty"`
	AdapterVersion     string                      `json:"adapter_version,omitempty"`
	GradleDependencies []GradleDependency          `json:"gradle_dependencies,omitempty"`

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

// ResolutionLockfile states whether the package manager of a unit supports a
// lockfile and whether the selected source contains one. Manager can differ
// from the ecosystem: a python unit names uv, Poetry or another tool, and is
// "unknown" when the manifest does not identify one.
//
// State is "observed", "missing", "indeterminate" or "not_applicable". Only
// "missing" says that a lockfile could exist and does not. Reasons qualify the
// state and can grow in later releases.
type ResolutionLockfile struct {
	Manager string `json:"manager"`
	// Support is "default", "opt_in", "none" or "unknown".
	Support string `json:"support"`
	State   string `json:"state"`
	// ExpectedPaths lists where the manager would write an absent lockfile.
	ExpectedPaths []string `json:"expected_paths"`
	// Paths lists observed lockfiles. Each one is also an input of the unit.
	Paths   []string `json:"paths"`
	Reasons []string `json:"reasons"`
}

// ResolutionUnassigned records a manifest or lockfile outside a known unit.
// SHA256, when present, identifies the entire file.
type ResolutionUnassigned struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	SHA256 string `json:"sha256,omitempty"`
}

// ResolutionReport groups the observed manifests for one versioned rule set.
// InventoryComplete describes discovery. Individual units may still be partial.
// OmittedManifests counts known manifest paths that could not be retained. It
// excludes retained but unassigned paths and cannot count unseen subtrees.
type ResolutionReport struct {
	SolutionGroups    []SolutionGroup        `json:"solution_groups,omitempty"`
	OmittedManifests  int                    `json:"omitted_manifests,omitempty"`
	InventoryComplete bool                   `json:"inventory_complete"`
	Version           string                 `json:"version"`
	RuleSet           string                 `json:"rule_set"`
	Units             []ResolutionUnit       `json:"units"`
	Unassigned        []ResolutionUnassigned `json:"unassigned"`
}

// ResolutionDigest hashes the ASCII domain followed by sorted unique UTF-8 paths, each
// framed with its unsigned big-endian uint64 byte length, followed by the raw
// 32-byte SHA-256 content digest. Roles do not alter the digest. It returns an
// empty string for invalid paths, non-lowercase digests, incomplete inputs, or
// conflicting digests for the same path.
func ResolutionDigest(inputs []ResolutionInput) string {
	if !slices.IsSortedFunc(inputs, compareInputPath) {
		inputs = slices.Clone(inputs)
		slices.SortFunc(inputs, compareInputPath)
	}
	h := sha256.New()
	h.Write([]byte("dircue-resolution-inputs\x00" + ResolutionFingerprintRuleSet + "\x00"))
	var n [8]byte
	var digest [sha256.Size]byte
	for i, in := range inputs {
		if (in.Status != "" && in.Status != "complete") || !resolutionFilePath(in.Path) || !decodeResolutionHex(in.SHA256, &digest) {
			return ""
		}
		if i > 0 && in.Path == inputs[i-1].Path {
			if in.SHA256 != inputs[i-1].SHA256 {
				return ""
			}
			continue
		}
		binary.BigEndian.PutUint64(n[:], uint64(len(in.Path)))
		h.Write(n[:])
		h.Write([]byte(in.Path))
		h.Write(digest[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func compareInputPath(a, b ResolutionInput) int { return strings.Compare(a.Path, b.Path) }

// normalizeResolution treats unordered evidence collections as sets while
// leaving duplicate keyed records for validation to reject.
func normalizeResolution(r *ResolutionReport) {
	normalizeSolutionGroups(r.SolutionGroups)
	for i := range r.Units {
		u := &r.Units[i]
		normalizeMavenManagement(u.MavenManagement)
		normalizeNuGetLinks(u.NuGetLinks)
		slices.Sort(u.Members)
		u.Members = slices.Compact(u.Members)
		slices.Sort(u.ReasonCodes)
		u.ReasonCodes = slices.Compact(u.ReasonCodes)
		slices.SortFunc(u.GradleDependencies, func(a, b GradleDependency) int {
			return cmp.Or(strings.Compare(a.Evidence, b.Evidence), strings.Compare(a.Configuration, b.Configuration), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Value, b.Value), strings.Compare(a.State, b.State))
		})
		u.GradleDependencies = slices.Compact(u.GradleDependencies)
		slices.SortFunc(u.Conditions, func(a, b ResolutionCondition) int {
			return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Code, b.Code), strings.Compare(a.State, b.State), strings.Compare(a.Package, b.Package))
		})
		u.Conditions = slices.Compact(u.Conditions)
		slices.SortFunc(u.PackageSources, func(a, b PackageSource) int {
			return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Section, b.Section), strings.Compare(a.Status, b.Status), strings.Compare(a.Origin, b.Origin))
		})
		u.PackageSources = slices.Compact(u.PackageSources)
		if ns := u.NamespaceEvidence; ns != nil {
			slices.SortFunc(ns.Matches, func(a, b NamespaceMatch) int {
				return cmp.Or(strings.Compare(a.Manifest, b.Manifest), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Coordinate, b.Coordinate), strings.Compare(a.RuleID, b.RuleID))
			})
			ns.Matches = slices.Compact(ns.Matches)
		}
		for j := range u.Inputs {
			slices.Sort(u.Inputs[j].Roles)
			u.Inputs[j].Roles = slices.Compact(u.Inputs[j].Roles)
		}
		slices.SortFunc(u.Inputs, compareInputPath)
		slices.SortFunc(u.Relationships, func(a, b ResolutionRelationship) int {
			return cmp.Or(strings.Compare(a.From, b.From), strings.Compare(a.Kind, b.Kind), strings.Compare(a.To, b.To), strings.Compare(a.Evidence, b.Evidence))
		})
		u.Relationships = slices.Compact(u.Relationships)
		slices.SortFunc(u.ExternalReferences, func(a, b ResolutionExternalReference) int {
			return cmp.Or(strings.Compare(a.From, b.From), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Value, b.Value), strings.Compare(a.Reason, b.Reason))
		})
		u.ExternalReferences = slices.Compact(u.ExternalReferences)
		if l := u.Lockfile; l != nil {
			slices.Sort(l.ExpectedPaths)
			slices.Sort(l.Paths)
			slices.Sort(l.Reasons)
		}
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
func decodeResolutionHex(s string, dst *[sha256.Size]byte) bool {
	if len(s) != 2*sha256.Size || strings.ContainsAny(s, "ABCDEF") {
		return false
	}
	_, err := hex.Decode(dst[:], []byte(s))
	return err == nil
}

func validateResolution(r *ResolutionReport) error {
	if err := validateSolutionGroups(r.SolutionGroups, r.Units); err != nil {
		return err
	}
	if r.OmittedManifests < 0 || r.OmittedManifests > 0 && r.InventoryComplete {
		return fmt.Errorf("inconsistent omitted manifest count")
	}
	if r.Version == "" || r.RuleSet == "" || r.Units == nil || r.Unassigned == nil {
		return fmt.Errorf("missing inventory metadata")
	}
	var digest [sha256.Size]byte
	ids := map[string]bool{}
	owners := map[string]bool{}
	digests := map[string]string{}
	var namespaceDigest string
	legacy := r.Version == resolutionrules.Version && r.RuleSet == resolutionrules.Legacy
	unassignedPaths := make(map[string]bool, len(r.Unassigned))
	for _, x := range r.Unassigned {
		unassignedPaths[x.Path] = true
	}
	for _, u := range r.Units {
		if u.ID == "" || ids[u.ID] || u.Ecosystem == "" || validatePath(u.Root) != nil || u.Members == nil || u.Inputs == nil || u.ReasonCodes == nil || u.Relationships == nil || u.ExternalReferences == nil {
			return fmt.Errorf("invalid or duplicate unit")
		}
		ids[u.ID] = true
		known := resolutionrules.Supported(r.Version, r.RuleSet, u.Ecosystem, u.AdapterVersion)
		if legacy && !known {
			return fmt.Errorf("invalid Maven inventory adapter")
		}
		manifest, hasPrefix := strings.CutPrefix(u.ID, u.Ecosystem+":")
		if known && (!hasPrefix || !resolutionFilePath(manifest) || path.Dir(manifest) != u.Root || resolutionrules.MemberRole(u.Ecosystem, manifest) == "" || u.Coverage.ExternalInputs != "unknown") {
			return fmt.Errorf("invalid unit identity or external coverage")
		}
		if !known && u.Ecosystem == "maven" && (!hasPrefix || !resolutionFilePath(manifest) || path.Base(manifest) != "pom.xml" || path.Dir(manifest) != u.Root) {
			return fmt.Errorf("invalid maven unit identity")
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
				if prior, ok := digests[x.Path]; ok && prior != x.SHA256 {
					return fmt.Errorf("conflicting content digests for %q", x.Path)
				}
				digests[x.Path] = x.SHA256
				if !decodeResolutionHex(x.SHA256, &digest) {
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
		for _, d := range u.GradleDependencies {
			if u.Ecosystem != "gradle" || rolesByPath[d.Evidence] == nil || d.Configuration == "" || d.Value == "" || !slices.Contains([]string{"dependency", "platform", "constraint", "constraint_platform"}, d.Kind) || !slices.Contains([]string{"declared", "unresolved"}, d.State) {
				return fmt.Errorf("invalid Gradle dependency")
			}
		}
		var settings map[string]bool
		for _, c := range u.Conditions {
			if c.Code == "" || !resolutionFilePath(c.Path) || !slices.Contains([]string{"observed", "unevaluated", "unresolved"}, c.State) || len(c.Package) > 214 {
				return fmt.Errorf("invalid resolution condition")
			}
			if u.Ecosystem == "maven" && c.Code == "maven_settings" && c.State == "observed" && path.Base(c.Path) == "settings.xml" {
				if settings == nil {
					settings = make(map[string]bool)
				}
				settings[c.Path] = true
			}
		}
		if len(settings) > 0 && len(u.PackageSources) > 0 {
			filterSettingsScopes(settings, u.Inputs)
		}
		for _, s := range u.PackageSources {
			if rolesByPath[s.Path] == nil && (!settings[s.Path] || !slices.Contains([]string{"mirrors", "repositories", "pluginRepositories"}, s.Section)) {
				return fmt.Errorf("invalid settings source evidence")
			}
			if s.Section == "" || !validPackageSource(s) {
				return fmt.Errorf("invalid package source evidence")
			}
		}
		if err := validateMavenManagement(u, rolesByPath); err != nil {
			return err
		}
		if err := validateNuGetLinks(u, rolesByPath); err != nil {
			return err
		}
		if err := validateLockfile(u, rolesByPath, unassignedPaths); err != nil {
			return err
		}
		localComplete := (r.InventoryComplete || known && !legacy) && u.Coverage.LocalInputs == "complete" && u.Coverage.LocalMembership == "complete"
		if ns := u.NamespaceEvidence; ns != nil {
			if namespaceDigest != "" && namespaceDigest != ns.RulesSHA256 {
				return fmt.Errorf("inconsistent namespace rule sets")
			}
			namespaceDigest = ns.RulesSHA256
			if !decodeResolutionHex(ns.RulesSHA256, &digest) || ns.Matches == nil || len(ns.Matches) > 1024 || !slices.Contains([]string{"complete", "partial", "unsupported"}, ns.Status) {
				return fmt.Errorf("invalid namespace evidence")
			}
			if ns.Status != "unsupported" && !slices.Contains([]string{"maven", "nuget", "gradle", "npm", "pnpm", "yarn", "bun", "python", "go", "cargo"}, u.Ecosystem) || ns.Status == "unsupported" && len(ns.Matches) != 0 || ns.Status == "complete" && !localComplete {
				return fmt.Errorf("inconsistent namespace coverage")
			}
			for _, m := range ns.Matches {
				if rolesByPath[m.Manifest] == nil || m.Kind == "" || known && !namespaceKind(u.Ecosystem, m.Kind) || m.Coordinate == "" || len(m.RuleID) != 32 || strings.Trim(m.RuleID, "0123456789abcdef") != "" {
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
			if u.Ecosystem == "cargo" && u.AdapterVersion == "cargo-local-inputs-v1" {
				return fmt.Errorf("legacy Cargo observations cannot establish a complete fingerprint")
			}
			if !localComplete || len(u.Members) == 0 || len(rolesByPath) == 0 || !decodeResolutionHex(fp.Digest, &digest) {
				return fmt.Errorf("unqualified fingerprint")
			}
			for _, member := range u.Members {
				if rolesByPath[member] == nil {
					return fmt.Errorf("complete unit member missing input")
				}
				if known && !slices.Contains(rolesByPath[member], resolutionrules.MemberRole(u.Ecosystem, member)) {
					return fmt.Errorf("unit member missing its manifest role")
				}
			}
			if known {
				if !slices.Contains(u.Members, manifest) || len(u.ReasonCodes) > 0 {
					return fmt.Errorf("complete unit has no root member or has qualification reasons")
				}
				for _, ref := range u.ExternalReferences {
					if rolesByPath[ref.From] == nil {
						return fmt.Errorf("complete unit external reference missing input")
					}
				}
				for _, edge := range u.Relationships {
					if edge.Evidence != edge.From || rolesByPath[edge.From] == nil || edge.Kind != "workspace-excluded" && rolesByPath[edge.To] == nil {
						return fmt.Errorf("complete unit relationship missing input evidence")
					}
				}
			}
			if known && u.Ecosystem == "maven" {
				if err := validateMavenEvidence(u, rolesByPath); err != nil {
					return err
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
		if x.SHA256 != "" && (!decodeResolutionHex(x.SHA256, &digest) || digests[x.Path] != "" && digests[x.Path] != x.SHA256) {
			return fmt.Errorf("invalid or conflicting unassigned digest")
		}
		owners[x.Path] = true
	}
	return nil
}

// Module aggregation and input consumption are separate graphs. A child can
// inherit from its aggregator without creating a cycle in either graph.
func validateMavenEvidence(u ResolutionUnit, roles map[string][]string) error {
	root := strings.TrimPrefix(u.ID, "maven:")
	members := make(map[string]bool, len(u.Members))
	for _, p := range u.Members {
		members[p] = true
	}
	modules, consumed := make(map[string][]string), make(map[string][]string)
	type targetRole struct{ path, role string }
	supported := map[targetRole]bool{}
	for _, edge := range u.Relationships {
		switch edge.Kind {
		case "module":
			if !members[edge.From] || !members[edge.To] || edge.To == root {
				return fmt.Errorf("invalid module membership")
			}
			modules[edge.To] = append(modules[edge.To], edge.From)
		case "parent", "bom-import":
			if !slices.Contains(roles[edge.To], edge.Kind) {
				return fmt.Errorf("Maven relationship missing target role")
			}
			supported[targetRole{edge.To, edge.Kind}] = true
			consumed[edge.To] = append(consumed[edge.To], edge.From)
		default:
			return fmt.Errorf("unknown Maven relationship")
		}
	}
	for p, rs := range roles {
		if path.Base(p) != "pom.xml" || members[p] != slices.Contains(rs, "manifest") || members[p] && p != root && len(modules[p]) == 0 {
			return fmt.Errorf("unsupported Maven membership")
		}
		for _, role := range rs {
			if role != "manifest" && !supported[targetRole{p, role}] {
				return fmt.Errorf("unsupported Maven input role")
			}
		}
	}
	if cyclic(modules) || cyclic(consumed) {
		return fmt.Errorf("cyclic Maven evidence")
	}
	return nil
}

func cyclic(graph map[string][]string) bool {
	state := map[string]uint8{}
	var visit func(string) bool
	visit = func(p string) bool {
		if state[p] != 0 {
			return state[p] == 1
		}
		state[p] = 1
		for _, next := range graph[p] {
			if visit(next) {
				return true
			}
		}
		state[p] = 2
		return false
	}
	for p := range graph {
		if visit(p) {
			return true
		}
	}
	return false
}

// Settings are observed markers, outside the fingerprint input set. A marker
// must apply to at least one POM in this unit, including shared parents or BOMs.
func filterSettingsScopes(settings map[string]bool, inputs []ResolutionInput) {
	var manifests []string
	for _, input := range inputs {
		if path.Base(input.Path) == "pom.xml" {
			manifests = append(manifests, input.Path)
		}
	}
	slices.Sort(manifests)
	for name := range settings {
		dir := path.Dir(name)
		if path.Base(dir) == ".mvn" {
			dir = path.Dir(dir)
		}
		prefix := ""
		if dir != "." {
			prefix = dir + "/"
		}
		i, _ := slices.BinarySearch(manifests, prefix)
		if i == len(manifests) || !strings.HasPrefix(manifests[i], prefix) {
			delete(settings, name)
		}
	}
}

// namespaceKind ties each known adapter to the declaration kinds it can emit.
func namespaceKind(ecosystem, kind string) bool {
	switch ecosystem {
	case "maven":
		return kind == "maven-parent" || kind == "maven-dependency" || kind == "maven-managed-dependency" || kind == "maven-bom-import"
	case "gradle":
		return kind == "gradle-catalog-library" || kind == "gradle-dependency" || kind == "gradle-platform" || kind == "gradle-constraint" || kind == "gradle-constraint_platform"
	case "nuget":
		return kind == "package-reference" || kind == "package-version" || kind == "global-package-reference" || kind == "package-download"
	case "npm", "pnpm", "yarn", "bun":
		return kind == "npm-dependency" || kind == "npm-local-dependency" || kind == "npm-workspace-dependency"
	case "python":
		return kind == "python-dependency" || kind == "python-build-requirement"
	case "go":
		return kind == "go-require" || kind == "go-remote-replacement" || kind == "tool"
	case "cargo":
		return kind == "cargo-dependency" || kind == "cargo-workspace-dependency"
	}
	return false
}

var resolutionCode = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,127}$`)

// ownLock reports whether an input can be the lockfile of a unit. A role can
// cover more than that: Gradle also locks its plugins, and an environment input
// of a Python unit can be a settings file.
func ownLock(p string, roles []string) bool {
	return slices.ContainsFunc(roles, func(role string) bool {
		switch role {
		case "lockfile", "nested-lock":
			return true
		case "dependency-lock":
			base := path.Base(p)
			return base != "buildscript-gradle.lockfile" && base != "settings-gradle.lockfile"
		case "environment-input":
			return resolutionrules.Pylock(path.Base(p)) || ecosystems.NamesLock("python", p) || ecosystems.NamesLock("pixi", p)
		}
		return false
	})
}

var nodeManagers = []string{"npm", "yarn", "pnpm", "bun", "rush"}

// managesOther reports whether a known manager belongs to another known
// ecosystem. Node managers share manifests, and Pixi also reads pyproject.toml.
// A manager or ecosystem of a later release is not known here.
func managesOther(manager, ecosystem string) bool {
	m := ecosystems.ByID(manager)
	switch {
	case m == nil || m.Ecosystem == ecosystem || !ecosystems.Known(ecosystem):
		return false
	case slices.Contains(nodeManagers, manager):
		return !slices.Contains(nodeManagers, ecosystem)
	}
	return manager != "pixi" || ecosystem != "python"
}

// hasLock reports whether a unit has a lockfile of its own beside one of its
// members. Such a unit has something to lock, and the file is not missing. NuGet
// units also list the lockfiles of the projects that they reference.
func hasLock(u ResolutionUnit) bool {
	if m := ecosystems.ByID(u.Lockfile.Manager); m == nil || u.Lockfile.Manager == "rush" || u.Ecosystem == "nuget" {
		return false
	}
	dirs := map[string]bool{}
	for _, m := range u.Members {
		dirs[path.Dir(m)] = true
	}
	return slices.ContainsFunc(u.Inputs, func(in ResolutionInput) bool {
		return in.Status != "nonregular" && slices.Contains(in.Roles, "lockfile") && dirs[path.Dir(in.Path)]
	})
}

// lockDoubts are the reasons that contradict a missing lockfile. A reason from a
// later release is not among them and stays valid.
var lockDoubts = []string{
	"adapter_limit", "ancestor_project", "ancestor_workspace_uninspected", "build_logic_uninspected", "competing_roots", "context_limit",
	"dependencies_unknown", "expected_path_unknown", "git_subtree_ancestor_inputs_uninspected", "inventory_incomplete", "lockfile_association_unresolved",
	"lockfile_location_configured", "lockfile_not_supported", "lockfile_settings_uninspected", "lockfile_settings_unresolved", "lockfile_uninspected",
	"members_without_lockfile", "monorepo_tool_unevaluated", "nested_lockfiles", "no_declared_dependencies", "other_manager_lockfile",
	"other_manager_project", "package_manager_unknown", "packages_config_lists_versions", "possible_owner_elsewhere", "root_module_unconfirmed",
	"rush_configuration_unresolved", "several_package_managers", "unrecognized_lockfile_name", "vendored_source", "workspace_root_unobserved",
}

func hasDuplicate(values []string) bool {
	seen := make(map[string]bool, len(values))
	for _, v := range values {
		if seen[v] {
			return true
		}
		seen[v] = true
	}
	return false
}

// validateLockfile rejects observations that contradict themselves or the
// inventory that they describe.
func validateLockfile(u ResolutionUnit, inputs map[string][]string, unassigned map[string]bool) error {
	l := u.Lockfile
	if l == nil {
		return nil
	}
	if !resolutionCode.MatchString(l.Manager) || l.ExpectedPaths == nil || l.Paths == nil || l.Reasons == nil || len(l.ExpectedPaths) > 4096 || len(l.Paths) > 4096 || len(l.Reasons) > 64 {
		return fmt.Errorf("invalid lockfile observation")
	}
	// Every path appears once, either as expected or as observed.
	if hasDuplicate(slices.Concat(l.ExpectedPaths, l.Paths)) || hasDuplicate(l.Reasons) {
		return fmt.Errorf("duplicate lockfile observation")
	}
	for _, reason := range l.Reasons {
		if !resolutionCode.MatchString(reason) {
			return fmt.Errorf("invalid lockfile reason")
		}
	}
	linked := map[string]bool{}
	for _, in := range u.Inputs {
		linked[in.Path] = in.Status == "nonregular"
	}
	for _, p := range l.Paths {
		if !ownLock(p, inputs[p]) {
			return fmt.Errorf("observed lockfile is not a lockfile input of the unit")
		}
		if linked[p] {
			return fmt.Errorf("observed lockfile is not a regular file")
		}
	}
	for _, p := range l.ExpectedPaths {
		if !resolutionFilePath(p) || inputs[p] != nil && !ownLock(p, inputs[p]) {
			return fmt.Errorf("invalid expected lockfile path")
		}
	}
	if managesOther(l.Manager, u.Ecosystem) {
		return fmt.Errorf("lockfile manager belongs to another ecosystem")
	}
	supported := l.Support == "default" || l.Support == "opt_in"
	// An absent file is neither an input nor left over.
	absent := len(l.ExpectedPaths) > 0 && !slices.ContainsFunc(l.ExpectedPaths, func(p string) bool { return inputs[p] != nil || unassigned[p] })
	valid := false
	switch l.State {
	case "observed":
		// The expected paths of an observed unit are confirmed gaps.
		gaps := len(l.ExpectedPaths) > 0
		valid = len(l.Paths) > 0 && l.Support != "none" && (gaps && absent && len(l.Reasons) > 0 || !gaps && !slices.Contains(l.Reasons, "members_without_lockfile"))
	case "missing":
		// The file is only missing when the whole inventory was read, nothing in
		// it is the expected file and no reason leaves the answer open.
		valid = supported && len(l.Paths) == 0 && absent && !hasLock(u) && !slices.Contains(u.ReasonCodes, "inventory_incomplete") &&
			!slices.ContainsFunc(l.Reasons, func(reason string) bool { return slices.Contains(lockDoubts, reason) })
	case "indeterminate":
		valid = l.Support != "none" && len(l.Paths) == 0 && len(l.Reasons) > 0
	case "not_applicable":
		valid = len(l.Paths) == 0 && len(l.ExpectedPaths) == 0 && len(l.Reasons) > 0 && !hasLock(u)
	}
	if !valid || !supported && l.Support != "none" && l.Support != "unknown" {
		return fmt.Errorf("inconsistent lockfile state")
	}
	return nil
}
