package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/maphooks"
	"github.com/war-and-code/dircue/v2/internal/osbudget"
	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/internal/scanner"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func newMapCommand(opts *options) *cobra.Command {
	var summary bool
	var budgetFiles int
	var attachments []string
	var attachIdentities []string
	var attachCoverage []string
	var attachBinding string
	var forestMode bool
	var forestDetails bool
	var cacheDir string
	var resolutionUnits bool
	var namespaces []string
	var settingsFlags mapSettingsFlags
	var statsJSONPath string
	var cpuProfilePath string
	var memProfilePath string
	var blockProfilePath, mutexProfilePath, tracePath, progressFormat string
	var statsText bool
	cmd := &cobra.Command{
		Use:     "map [path]",
		Short:   "Map directory content and evidence-backed relationships in one pass",
		Long:    "Produce a portable, deterministic map from the selected Git tree or directory. Cheap native observers run together. JSON is the default when stdout is redirected; a terminal gets a compact summary. Use --json to force the map document or --summary to force the summary. Use --forest to discover nested Git roots and produce a forest document. Use --resolution-units to inspect local dependency inputs and fingerprints for Maven, Gradle, npm, pnpm, Yarn, Bun, NuGet, Go, Python, Ruby, Pub, Cargo, Composer, Swift, Mix, sbt, Terraform/OpenTofu, Helm, dbt, Flyway and Liquibase. This option is incompatible with --forest. Supported declarations include literal Gradle workspace includes, root Procfile processes and direct Aspire project calls backed by AppHost SDK and project references. Launch relationships remain partial; commands and arguments are withheld. Use map settings --json for observer limits. Unknown questions and limits remain visible as coverage. Inspected content is never executed.",
		Example: "  " + opts.displayName + " map --json /checkout\n  " + opts.displayName + " map --summary --source directory /content\n  " + opts.displayName + " map --forest /disk\n  " + opts.displayName + " map --resolution-units --json /checkout\n  " + opts.displayName + " map --budget-files 50000 --json /checkout",
		Args:    pathArgs,
		RunE: func(cmd *cobra.Command, args []string) (runErr error) {
			for _, name := range []string{"breakdown", "strategies"} {
				if cmd.Flags().Changed(name) {
					return fmt.Errorf("--%s applies to language output, not map", name)
				}
			}
			if slices.Contains(namespaces, "") {
				return fmt.Errorf("--namespace requires a nonempty pattern")
			}
			if opts.json && summary {
				return fmt.Errorf("--json and --summary select different map output formats")
			}
			if budgetFiles < 1 {
				return fmt.Errorf("--budget-files must be positive")
			}
			if cmd.Flags().Changed("budget-files") && cmd.Flags().Changed("tree-size") {
				return fmt.Errorf("--budget-files and --tree-size set the same inventory limit; choose one")
			}
			if opts.maxFileBytes < 0 || opts.workers < 0 {
				return fmt.Errorf("--max-file-bytes and --workers must be nonnegative")
			}
			if !slices.Contains([]string{"auto", "git", "directory"}, opts.source) {
				return enumValueError("--source", "auto, git, or directory", opts.source, []string{"auto", "git", "directory"})
			}
			if !slices.Contains([]string{"fail", "continue"}, opts.onError) {
				return enumValueError("--on-error", "fail or continue", opts.onError, []string{"fail", "continue"})
			}
			if opts.source == "directory" && (cmd.Flags().Changed("rev") || cmd.Flags().Changed("tree")) {
				return fmt.Errorf("--rev and --tree require a Git source")
			}
			if opts.source == "auto" && (cmd.Flags().Changed("rev") || cmd.Flags().Changed("tree")) {
				opts.source = "git"
			}
			if cmd.Flags().Changed("rev") && opts.revision == "" {
				return fmt.Errorf("--rev requires a Git revision")
			}
			if cmd.Flags().Changed("tree") && opts.tree == "" {
				return fmt.Errorf("--tree requires a full Git tree object ID")
			}
			settings, err := resolveMapSettings(cmd, opts, budgetFiles, settingsFlags)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("attach-binding") && attachBinding != "caller-asserted" {
				return fmt.Errorf("--attach-binding supports only caller-asserted")
			}
			if len(attachments) == 0 && (len(attachIdentities) > 0 || len(attachCoverage) > 0 || cmd.Flags().Changed("attach-binding")) {
				return fmt.Errorf("attachment assertions require --attach")
			}
			parsedAttachments, err := parseAttachments(attachments)
			if err != nil {
				return err
			}
			assertions, err := parseAttachmentAssertions(attachIdentities, attachCoverage)
			if err != nil {
				return err
			}
			if len(assertions) > 0 {
				reports := 0
				for _, attachment := range parsedAttachments {
					switch strings.ToLower(attachment.Kind) {
					case "syft", "syft-json", "cyclonedx", "cyclonedx-json":
						reports++
					}
				}
				if len(assertions) > reports {
					return fmt.Errorf("--attach-identity requires a separate Syft or CycloneDX attachment for each assertion")
				}
			}
			root := "."
			if len(args) == 1 {
				root = args[0]
			}
			// Forest mode: discover nested roots and produce a forest document.
			if forestDetails && !forestMode {
				return fmt.Errorf("--forest-details requires --forest")
			}
			if !forestMode && !cmd.Flags().Changed("cache") {
				cacheDir = os.Getenv("DIRCUE_CACHE_DIR")
			}
			if forestMode && cacheDir != "" {
				return fmt.Errorf("--cache is not supported with --forest")
			}
			if forestMode {
				if len(attachments) > 0 || len(attachIdentities) > 0 || len(attachCoverage) > 0 || attachBinding != "" {
					return fmt.Errorf("attachments and assertions require a single map")
				}
				if resolutionUnits || len(namespaces) > 0 {
					return fmt.Errorf("--resolution-units cannot be used with --forest")
				}
				if opts.source != "auto" && opts.source != "directory" {
					return fmt.Errorf("--forest requires --source auto or --source directory")
				}
			}
			if settingsFlags.StrictLimits {
				settingsFlags.EnforceLimits = true
			}
			if settingsFlags.CgroupParent != "" && !settingsFlags.EnforceLimits {
				return fmt.Errorf("--cgroup-parent requires --enforce-limits")
			}
			if cmd.Flags().Changed("progress") && progressFormat != "text" && progressFormat != "json" {
				return fmt.Errorf("--progress supports text or json")
			}
			if forestMode && (progressFormat != "" || statsText) {
				return errors.New("scan statistics and runtime diagnostics require a single map")
			}
			if err := validateDiagnosticFiles(cmd, parsedAttachments, forestMode); err != nil {
				return err
			}
			if forestMode && settingsFlags.EnforceLimits {
				return fmt.Errorf("OS enforcement is not supported for --forest")
			}
			var budgetSession osbudget.Session
			budgetBackend := ""
			if settingsFlags.EnforceLimits {
				if settings.MemoryLimit == 0 && settings.CPUQuota == 0 {
					return fmt.Errorf("--enforce-limits requires a nonzero CPU or memory limit")
				}
				var e error
				budgetSession, e = osbudget.Setup(osbudget.Limits{Parent: settingsFlags.CgroupParent, MemoryBytes: settings.MemoryLimit, CPUs: settings.CPUQuota})
				if e != nil {
					if !errors.Is(e, osbudget.ErrUnavailable) {
						return e
					}
					if settingsFlags.StrictLimits {
						return fmt.Errorf("strict resource limits: %w", e)
					}
					if _, werr := fmt.Fprintf(cmd.ErrOrStderr(), "warning: OS resource enforcement unavailable; using cooperative runtime limits: %v\n", e); werr != nil {
						return werr
					}
					if settings.MemoryLimit > 0 {
						budgetBackend = "gomemlimit"
					} else {
						budgetBackend = "gomaxprocs"
					}
				} else {
					budgetBackend = budgetSession.Backend()
				}
			}
			defer func() {
				if budgetSession != nil {
					_, cleanupErr := budgetSession.Close()
					runErr = errors.Join(runErr, cleanupErr)
				}
			}()
			stopTrace, e := startTrace(tracePath)
			if e != nil {
				return e
			}
			stopContention := startContentionProfiles(blockProfilePath, mutexProfilePath)
			stopProfiles := func() error { return errors.Join(stopTrace(), stopContention()) }
			defer func() {
				if stopProfiles != nil {
					runErr = errors.Join(runErr, stopProfiles())
				}
			}()
			// Start CPU profiling before the scan, if requested. The stop
			// function is always safe to defer; it is a no-op when disabled.
			stopCPU, err := startCPUProfile(cpuProfilePath)
			if err != nil {
				return err
			}
			defer stopCPU()
			// Stats recording and run counters are only allocated when needed.
			var rec *statsRecorder
			var counters *scanner.RunCounters
			if statsJSONPath != "" || statsText || progressFormat != "" {
				counters = &scanner.RunCounters{}
			}
			if statsJSONPath != "" || statsText {
				rec = newStatsRecorder()
			}
			var gitMetrics *scanner.GitReadMetrics
			if statsJSONPath != "" {
				gitMetrics = &scanner.GitReadMetrics{}
			}
			stopProgress := startProgress(cmd.ErrOrStderr(), progressFormat, counters)
			defer func() {
				if stopProgress != nil {
					runErr = errors.Join(runErr, stopProgress("failed"))
				}
			}()
			defer settings.runtimeLimits.apply()()

			if forestMode {
				return runForest(cmd.Context(), cmd, root, summary, opts, settings, forestDetails)
			}
			revision := ""
			if cmd.Flags().Changed("rev") {
				revision = opts.revision
			}
			var report *profile.Report
			buildCtx := maphooks.With(cmd.Context(), &maphooks.Hooks{Counters: counters, GitMetrics: gitMetrics, AfterScan: func(scanned *profile.Report) error {
				progressErr := stopProgress("complete")
				stopProgress = nil
				if progressErr != nil {
					return progressErr
				}
				if rec != nil {
					rec.endScan()
				}
				report = scanned
				for _, w := range scanned.Warnings {
					if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s: %s (%s)\n", terminalValue(w.Path), terminalValue(w.Message), w.Code); err != nil {
						return err
					}
				}
				return nil
			}})
			buildOpts := settings.buildOptions(opts, revision)
			buildOpts.CacheDir = cacheDir
			buildOpts.ResolutionUnits = resolutionUnits
			buildOpts.NamespacePatterns = namespaces
			doc, err := dircuemap.Build(buildCtx, root, buildOpts)
			if err != nil {
				return missingPathCommandHint(cmd, args, err)
			}
			doc, err = joinMapAttachments(cmd, doc, parsedAttachments, assertions, attachBinding == "caller-asserted", settings)
			if err != nil {
				return err
			}
			if budgetBackend != "" {
				r := &mapdoc.ResourceEnforcement{Backend: budgetBackend, MemoryBytes: settings.MemoryLimit, CPUs: settings.CPUQuota}
				if budgetSession != nil {
					m, e := budgetSession.Close()
					budgetSession = nil
					if e != nil {
						return fmt.Errorf("resource limit cleanup: %w", e)
					}
					r.MemoryPeakBytes = m.MemoryPeak
					r.OOMEvents = m.OOMEvents
					r.OOMKillEvents = m.OOMKillEvents
					r.MeasurementsIncomplete = m.ReadIncomplete
					if m.OOMEvents > 0 || m.OOMKillEvents > 0 || m.ReadIncomplete {
						reasons := []string{}
						if m.OOMEvents > 0 || m.OOMKillEvents > 0 {
							reasons = append(reasons, "cgroup_oom_events")
						}
						if m.ReadIncomplete {
							reasons = append(reasons, "cgroup_measurements_unavailable")
						}
						doc.Coverage = append(doc.Coverage, mapdoc.QuestionCoverage{Question: "resource_enforcement", Scope: ".", Coverage: mapdoc.Coverage{Status: mapdoc.CoveragePartial, Reasons: reasons}})
						doc.Status = mapdoc.CoveragePartial
					}
				}
				doc.ResourceEnforcement = r
				doc, err = mapdoc.Normalize(doc)
				if err != nil {
					return err
				}
			}
			if rec != nil {
				rec.endBuild()
				// Stats failures are non-fatal. The map is still written.
				sourceMode := report.Discovery.Source.Mode
				statsDoc := buildStatsDoc("map", sourceMode, report, counters, rec)
				if statsJSONPath != "" {
					if sourceMode == "git" {
						snapshot := gitMetrics.Snapshot()
						statsDoc.Measurements.Git = &snapshot
					}
					statsDoc.Measurements.Workers = &workerMeasurements{TasksStarted: counters.TasksStarted.Load(), IdleNanos: counters.WorkerIdleNanos.Load(), MaxQueueDepth: counters.MaxQueueDepth.Load()}
				}
				if statsText {
					rss := "unavailable"
					if peak := statsDoc.Measurements.PeakRSSBytes; peak > 0 {
						rss = strconv.FormatInt(peak, 10) + " bytes"
					}
					if _, e := fmt.Fprintf(cmd.ErrOrStderr(), "stats: wall=%s peak_rss=%s files=%d\n", time.Duration(statsDoc.Measurements.WallTimeNs), rss, statsDoc.DeterministicCosts.FilesEnumerated); e != nil {
						return e
					}
				}
				if statsJSONPath != "" {
					if statsErr := writeStatsJSON(statsJSONPath, statsDoc); statsErr != nil {
						if _, ferr := fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", statsErr); ferr != nil {
							return ferr
						}
					}
				}
			}
			profileErr := stopProfiles()
			stopProfiles = nil
			if profileErr != nil {
				return profileErr
			}
			// Write heap profile after the scan and build are complete.
			if memProfilePath != "" {
				if profErr := writeHeapProfile(memProfilePath); profErr != nil {
					if _, ferr := fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", profErr); ferr != nil {
						return ferr
					}
				}
			}
			if summary || !opts.json && terminalOutput(cmd.OutOrStdout()) {
				return writeMapSummary(cmd.OutOrStdout(), doc)
			}
			applyMapSettings(&doc, settings)
			if budgetBackend != "" {
				origin := "--enforce-limits"
				if settingsFlags.StrictLimits {
					origin = "--strict-limits"
				}
				doc.EffectiveSettings = append(doc.EffectiveSettings, mapdoc.EffectiveSetting{Name: "runtime.enforcement_backend", Value: budgetBackend, Unit: "backend", Category: "resource-enforcement", Origin: origin})
			}
			// Build and attachment joins already normalize the document.
			data, err := json.MarshalIndent(doc, "", "  ")
			if err != nil {
				return err
			}
			data = append(data, '\n')
			n, err := cmd.OutOrStdout().Write(data)
			if err != nil {
				return err
			}
			if n != len(data) {
				return io.ErrShortWrite
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&summary, "summary", false, "Print a compact human-readable map summary")
	cmd.Flags().StringArrayVar(&namespaces, "namespace", nil, "Match a declared package namespace (maven, gradle, nuget, npm, pypi, go, cargo) (repeatable, implies --resolution-units). Cargo prefixes such as cargo:acme-* or cargo:acme.* match acme-lib and acme_lib")
	cmd.Flags().BoolVar(&resolutionUnits, "resolution-units", false, "Include dependency resolution units")
	cmd.Flags().StringVar(&cacheDir, "cache", "", "Optional local directory for verified language facts")
	cmd.Flags().BoolVar(&forestDetails, "forest-details", false, "Inspect bounded archive and non-Git forest details")
	cmd.Flags().BoolVar(&forestMode, "forest", false, "Discover nested Git roots and produce a forest document instead of a single map")
	cmd.Flags().IntVar(&budgetFiles, "budget-files", scanner.DefaultMaxTreeSize, "Maximum source entries to inventory; a hit returns partial coverage and exit 0")
	cmd.Flags().StringArrayVar(&attachments, "attach", nil, "Join a saved provider report as KIND=PATH (repeatable: syft-json, cyclonedx-json, sarif, noir-json, bifrost-code-query-json)")
	cmd.Flags().StringArrayVar(&attachIdentities, "attach-identity", nil, "Bind a report by SHA256=GIT_TREE (repeatable; caller supplied)")
	cmd.Flags().StringArrayVar(&attachCoverage, "attach-coverage", nil, "Assert package scope and member coverage as SHA256=JSON (repeatable)")
	cmd.Flags().StringVar(&attachBinding, "attach-binding", "", "Assert saved reports belong to this fully digested plain directory: caller-asserted (never verified)")
	cmd.Flags().BoolVar(&statsText, "stats", false, "Print run statistics to stderr")
	cmd.Flags().StringVar(&progressFormat, "progress", "", "Print live progress to stderr (text or json)")
	cmd.Flags().Lookup("progress").NoOptDefVal = "text"
	cmd.Flags().StringVar(&tracePath, "trace", "", "Write a Go runtime trace")
	cmd.Flags().StringVar(&blockProfilePath, "blockprofile", "", "Write a Go blocking profile")
	cmd.Flags().StringVar(&mutexProfilePath, "mutexprofile", "", "Write a Go mutex profile")
	cmd.Flags().StringVar(&statsJSONPath, "stats-json", "", "Write a run-statistics document (deterministic cost counters and timing) to this path; never enters the map payload")
	cmd.Flags().StringVar(&cpuProfilePath, "cpuprofile", "", "Write a Go CPU profile to this path (off by default; for diagnostic use)")
	cmd.Flags().StringVar(&memProfilePath, "memprofile", "", "Write a Go heap profile to this path after the scan completes (off by default; for diagnostic use)")
	addMapSettingsFlags(cmd, &settingsFlags, opts.displayName)
	cmd.Flags().BoolVar(&settingsFlags.EnforceLimits, "enforce-limits", false, "Request OS-enforced limits in an explicitly delegated cgroup v2")
	cmd.Flags().BoolVar(&settingsFlags.StrictLimits, "strict-limits", false, "Fail if OS-enforced limits cannot be established")
	cmd.Flags().StringVar(&settingsFlags.CgroupParent, "cgroup-parent", "", "Delegated cgroup v2 directory for OS enforcement")

	cmd.AddCommand(newMapScopeCommand(opts), newMapLocateCommand(opts), newMapRouteCommand(opts), newMapSettingsCommand(opts))
	return cmd
}

// apply rounds fractional CPU budgets only for the Go scheduler. OS
// enforcement and reports keep the requested quota.
func (limits runtimeLimits) apply() func() {
	var previousCPU int
	if limits.CPUQuota > 0 {
		previousCPU = runtime.GOMAXPROCS(int(math.Ceil(limits.CPUQuota)))
	}
	var previousMemory int64
	if limits.MemoryLimit > 0 {
		previousMemory = debug.SetMemoryLimit(limits.MemoryLimit)
	}
	return func() {
		if limits.MemoryLimit > 0 {
			debug.SetMemoryLimit(previousMemory)
		}
		if limits.CPUQuota > 0 {
			runtime.GOMAXPROCS(previousCPU)
		}
	}
}

func terminalOutput(out io.Writer) bool {
	f, ok := out.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func writeMapSummary(out io.Writer, d mapdoc.Document) error {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("Directory map: %s (%s source)", d.Status, d.Source.Mode)
	components, deployables, interfaces, capabilities := []mapdoc.Node{}, []mapdoc.Node{}, []mapdoc.Node{}, []mapdoc.Node{}
	populations, packages := 0, 0
	type languageSummary struct {
		name       string
		percentage float64
	}
	languages := []languageSummary{}
	visibleIDs := map[string]bool{}
	// Pre-pass: build a component-ID → role map so that interface and
	// capability nodes can be filtered by their owning component's role.
	componentRoles := map[string]string{}
	for _, n := range d.Nodes {
		if n.Kind == mapdoc.NodeComponent {
			componentRoles[n.ID] = n.Properties["role"]
		}
	}
	// Returns true if the owning component of an interface or capability node
	// is auxiliary (test/fixture/example/vendored/docs/tooling — not primary).
	ownedByAuxComponent := func(n mapdoc.Node) bool {
		ownerID := n.Properties["owning_component"]
		if ownerID == "" {
			return false
		}
		ownerRole, ok := componentRoles[ownerID]
		if !ok {
			return false
		}
		switch ownerRole {
		case "primary", "":
			return false
		}
		return true
	}
	// auxComponentRoleCounts counts component nodes that are auxiliary (already
	// excluded by auxiliaryMapNode) by their role, for the summary suffix.
	auxComponentRoleCounts := map[string]int{}
	for _, n := range d.Nodes {
		if !auxiliaryMapNode(n) {
			visibleIDs[n.ID] = true
		}
		switch n.Kind {
		case mapdoc.NodeComponent:
			if !auxiliaryMapNode(n) {
				components = append(components, n)
			} else {
				role := n.Properties["role"]
				if role == "" {
					role = "other"
				}
				auxComponentRoleCounts[role]++
			}
		case mapdoc.NodeDeployable:
			if !auxiliaryMapNode(n) {
				deployables = append(deployables, n)
			}
		case mapdoc.NodeInterface:
			if !auxiliaryMapNode(n) && !ownedByAuxComponent(n) {
				interfaces = append(interfaces, n)
			}
		case mapdoc.NodeCapability:
			if !auxiliaryMapNode(n) && !ownedByAuxComponent(n) {
				capabilities = append(capabilities, n)
			}
		case mapdoc.NodePackage:
			packages++
		case mapdoc.NodeContent:
			if n.Properties["scope"] == "inventory_population" {
				populations++
			}
			if n.Properties["role"] != "language_population" {
				continue
			}
			percentage, _ := strconv.ParseFloat(n.Properties["percentage"], 64)
			languages = append(languages, languageSummary{name: n.Name, percentage: percentage})
		}
	}
	slices.SortFunc(languages, func(a, b languageSummary) int {
		if a.percentage > b.percentage {
			return -1
		}
		if a.percentage < b.percentage {
			return 1
		}
		return strings.Compare(a.name, b.name)
	})
	if len(languages) > 0 {
		shown := make([]string, min(6, len(languages)))
		for i := range shown {
			shown[i] = fmt.Sprintf("%s %.1f%%", safeMapLabel(languages[i].name), languages[i].percentage)
		}
		more := ""
		if len(languages) > len(shown) {
			more = fmt.Sprintf(" (+%d more)", len(languages)-len(shown))
		}
		line("Languages: %s%s", strings.Join(shown, ", "), more)
	} else {
		line("Languages: none observed")
	}
	visibleRelationships := 0
	declarationCounts := map[mapdoc.EdgeType]int{}
	type linkedDeclarationCounts struct {
		runs   int
		builds int
	}
	linkedDeclarations := map[string]linkedDeclarationCounts{}
	for _, edge := range d.Edges {
		if visibleIDs[edge.From] && visibleIDs[edge.To] {
			visibleRelationships++
			if edge.Type == mapdoc.EdgeRuns || edge.Type == mapdoc.EdgeBuilds {
				declarationCounts[edge.Type]++
				counts := linkedDeclarations[edge.From]
				if edge.Type == mapdoc.EdgeRuns {
					counts.runs++
				} else {
					counts.builds++
				}
				linkedDeclarations[edge.From] = counts
			}
		}
	}
	line("Content populations: %d   Relationships: %d   Packages: %d", populations, visibleRelationships, packages)
	if r := d.ResolutionUnits; r != nil {
		complete := 0
		for _, u := range r.Units {
			if u.Fingerprint.Status == "complete" {
				complete++
			}
		}
		line("Dependency units: %d (%d local fingerprints, %d unassigned manifests, inventory complete: %t)", len(r.Units), complete, len(r.Unassigned), r.InventoryComplete)
		if r.OmittedManifests > 0 {
			line("Omitted dependency manifests: %d", r.OmittedManifests)
		}
	}
	line("Relationship declarations: %d runs, %d builds", declarationCounts[mapdoc.EdgeRuns], declarationCounts[mapdoc.EdgeBuilds])
	// Segregate components by role: primary components headline the summary;
	// test/fixture/example/vendored/docs/tooling are counted separately.
	primaryComponents := make([]mapdoc.Node, 0, len(components))
	auxRoleCounts := map[string]int{}
	for _, n := range components {
		role := n.Properties["role"]
		switch role {
		case "test", "fixture", "example", "vendored", "docs", "tooling":
			auxRoleCounts[role]++
		default:
			primaryComponents = append(primaryComponents, n)
		}
	}
	ecosystems := map[string]int{}
	for _, n := range primaryComponents {
		ecosystem := n.Properties["ecosystem"]
		if ecosystem == "" {
			ecosystem = "other"
		}
		ecosystems[ecosystem]++
	}
	ecosystemNames := make([]string, 0, len(ecosystems))
	for name := range ecosystems {
		ecosystemNames = append(ecosystemNames, name)
	}
	slices.Sort(ecosystemNames)
	byEcosystem := make([]string, 0, len(ecosystemNames))
	for _, name := range ecosystemNames {
		byEcosystem = append(byEcosystem, fmt.Sprintf("%s %d", safeMapLabel(name), ecosystems[name]))
	}
	// Merge roles from both sources (aux nodes from auxiliaryMapNode, and
	// role-classified primary-excluded nodes from our loop above).
	for role, count := range auxComponentRoleCounts {
		auxRoleCounts[role] += count
	}
	auxSuffix := ""
	if len(auxRoleCounts) > 0 {
		auxRoleNames := make([]string, 0, len(auxRoleCounts))
		for r := range auxRoleCounts {
			auxRoleNames = append(auxRoleNames, r)
		}
		slices.Sort(auxRoleNames)
		auxParts := make([]string, 0, len(auxRoleNames))
		for _, r := range auxRoleNames {
			auxParts = append(auxParts, fmt.Sprintf("%d %s", auxRoleCounts[r], r))
		}
		auxSuffix = fmt.Sprintf(" (+%s)", strings.Join(auxParts, ", "))
	}
	if len(byEcosystem) > 0 {
		line("Components: %d (%s)%s", len(primaryComponents), strings.Join(byEcosystem, ", "), auxSuffix)
	} else {
		line("Components: %d%s", len(primaryComponents), auxSuffix)
	}
	// A solution and its member project often share a name and nest one inside
	// the other; show such a group once, at its shallowest root. Components
	// that still share a name and ecosystem are labeled with their root path,
	// e.g. "api (modules/billing/api) [gradle]".
	// Shallow roots first: the repository's own projects lead, nested ones follow.
	slices.SortFunc(primaryComponents, func(a, b mapdoc.Node) int {
		if da, db := componentDepth(a), componentDepth(b); da != db {
			return da - db
		}
		if c := strings.Compare(mapNodeLabel(a), mapNodeLabel(b)); c != 0 {
			return c
		}
		return strings.Compare(a.Properties["root"], b.Properties["root"])
	})
	type displayComponent struct {
		node  mapdoc.Node
		label string
	}
	shownRoots := map[string][]string{}
	uniquePrimaryComponents := make([]displayComponent, 0, len(primaryComponents))
	for _, n := range primaryComponents {
		key := mapNodeLabel(n) + "\x00" + n.Properties["ecosystem"]
		root := componentRoot(n)
		nested := false
		for _, shown := range shownRoots[key] {
			if shown == "." || root == shown || strings.HasPrefix(root, shown+"/") {
				nested = true
				break
			}
		}
		if nested {
			continue
		}
		shownRoots[key] = append(shownRoots[key], root)
		uniquePrimaryComponents = append(uniquePrimaryComponents, displayComponent{node: n, label: mapNodeLabel(n)})
	}
	for i, dc := range uniquePrimaryComponents {
		if len(shownRoots[mapNodeLabel(dc.node)+"\x00"+dc.node.Properties["ecosystem"]]) > 1 {
			root := componentRoot(dc.node)
			if root == "." {
				root = "(root)"
			}
			uniquePrimaryComponents[i].label = fmt.Sprintf("%s (%s)", mapNodeLabel(dc.node), root)
		}
	}
	for _, dc := range uniquePrimaryComponents[:min(4, len(uniquePrimaryComponents))] {
		line("  %s [%s]", safeMapLabel(dc.label), safeMapLabel(dc.node.Properties["ecosystem"]))
	}
	if len(uniquePrimaryComponents) > 4 {
		line("  (+%d more components)", len(uniquePrimaryComponents)-4)
	}
	// Partition deployables into three buckets:
	//   1. runnableDeployables: container builds, workloads, Compose/Aspire services,
	//      Helm charts, Terraform modules, functions and container tasks. Shown
	//      by name, sorted by link count.
	//   2. ciWorkflows: GitHub Actions / Jenkins / other CI. Shown as "+N CI
	//      workflows" unless runnableDeployables is empty, in which case they fall
	//      back to the named list (so a CI-only repo still shows workflow names).
	//   3. clusterResources: Kubernetes cluster-management objects (ServiceAccounts,
	//      ConfigMaps, …). Other non-runnable deployable declarations are counted as
	//      supporting declarations.
	runnableDeployables := []mapdoc.Node{}
	ciWorkflows := []mapdoc.Node{}
	clusterResourceCount := 0
	supportingResourceCount := 0
	auxiliaryDeployableCount := 0
	for _, n := range deployables {
		kind := n.Properties["kind"]
		provider := n.Properties["provider"]
		if role := n.Properties["role"]; role != "" && role != "primary" {
			// Devcontainers, examples and test fixtures are not what the
			// directory deploys; count them instead of listing them.
			auxiliaryDeployableCount++
		} else if kind == "workflow" {
			ciWorkflows = append(ciWorkflows, n)
		} else if runnableDeployableKind(kind, provider) {
			runnableDeployables = append(runnableDeployables, n)
		} else {
			if provider == "kubernetes" || provider == "tekton" {
				clusterResourceCount++
			} else {
				supportingResourceCount++
			}
		}
	}
	// If there are no non-CI runnable deployables the CI workflows are the only
	// named things the user can act on, so display them inline.
	listedWorkflows := []mapdoc.Node{}
	countedWorkflows := 0
	if len(runnableDeployables) == 0 {
		listedWorkflows = ciWorkflows
	} else {
		countedWorkflows = len(ciWorkflows)
	}
	secondary := []string{}
	if countedWorkflows > 0 {
		secondary = append(secondary, fmt.Sprintf("+%d CI workflows", countedWorkflows))
	}
	if clusterResourceCount > 0 {
		secondary = append(secondary, fmt.Sprintf("+%d cluster resources", clusterResourceCount))
	}
	if supportingResourceCount > 0 {
		secondary = append(secondary, fmt.Sprintf("+%d supporting declarations", supportingResourceCount))
	}
	if auxiliaryDeployableCount > 0 {
		secondary = append(secondary, fmt.Sprintf("+%d tooling, test or example", auxiliaryDeployableCount))
	}
	secondarySuffix := ""
	if len(secondary) > 0 {
		secondarySuffix = " (" + strings.Join(secondary, ", ") + ")"
	}
	line("Deployables: %d%s", len(deployables), secondarySuffix)
	linked := map[string][]string{}
	componentByID := make(map[string]mapdoc.Node, len(components))
	for _, component := range components {
		componentByID[component.ID] = component
	}
	for _, e := range d.Edges {
		if e.Type != mapdoc.EdgeBuilds && e.Type != mapdoc.EdgeRuns {
			continue
		}
		if target, ok := componentByID[e.To]; ok {
			linked[e.From] = append(linked[e.From], string(e.Type)+" "+mapNodeLabel(target))
		}
	}
	sortDeployables := func(nodes []mapdoc.Node) {
		slices.SortFunc(nodes, func(a, b mapdoc.Node) int {
			left, right := linkedDeclarations[a.ID], linkedDeclarations[b.ID]
			leftTotal, rightTotal := left.runs+left.builds, right.runs+right.builds
			if leftTotal != rightTotal {
				return rightTotal - leftTotal
			}
			if left.runs != right.runs {
				return right.runs - left.runs
			}
			if left.builds != right.builds {
				return right.builds - left.builds
			}
			if comparison := strings.Compare(mapNodeLabel(a), mapNodeLabel(b)); comparison != 0 {
				return comparison
			}
			return strings.Compare(a.ID, b.ID)
		})
	}
	sortDeployables(runnableDeployables)
	sortDeployables(listedWorkflows)
	// Combine named list: runnable deployables first, then workflows (if shown inline).
	namedDeployables := append(runnableDeployables, listedWorkflows...)
	for _, n := range namedDeployables[:min(4, len(namedDeployables))] {
		links := linked[n.ID]
		slices.Sort(links)
		suffix := ""
		if len(links) > 0 {
			suffix = " → " + strings.Join(links[:min(2, len(links))], ", ")
		}
		line("  %s [%s]%s", mapNodeLabel(n), safeMapLabel(n.Properties["kind"]), suffix)
	}
	if len(namedDeployables) > 4 {
		line("  (+%d more runnable deployables)", len(namedDeployables)-4)
	}
	writeMapNames := func(title string, nodes []mapdoc.Node) {
		names := make([]string, 0, len(nodes))
		for _, n := range nodes {
			names = append(names, mapNodeLabel(n))
		}
		slices.Sort(names)
		names = slices.Compact(names)
		if len(names) == 0 {
			line("%s: none observed", title)
			return
		}
		more := ""
		if len(names) > 4 {
			more = fmt.Sprintf(" (+%d more)", len(names)-4)
		}
		line("%s: %s%s", title, strings.Join(names[:min(4, len(names))], ", "), more)
	}
	writeMapNames("Interfaces", interfaces)
	writeMapNames("Capabilities", capabilities)
	writeNativeSummary(&b, d.Nodes)
	suggestions := map[string]bool{}
	for _, entry := range d.AnalyzerCoverage {
		if entry.ExpectedApplicable && entry.NotCovered == "not_run" {
			suggestions[entry.Tool] = true
		}
	}
	tools := make([]string, 0, len(suggestions))
	for tool := range suggestions {
		tools = append(tools, tool)
	}
	slices.Sort(tools)
	if len(tools) > 0 {
		line("Possible next analyzers: %s", strings.Join(tools[:min(6, len(tools))], ", "))
	}
	line("Attached provider runs: %d", len(d.CoverageLedger))
	// Pre-count specific partial-coverage patterns so uncertain lines can be
	// specific rather than generic (e.g. "3 Helm charts not rendered").
	specificCounts := mapSpecificCounts(d.Nodes)
	var unknown []string
	for _, q := range d.Coverage {
		if q.Status != mapdoc.CoverageComplete {
			unknown = append(unknown, mapCoverageSummary(q, d.Source.Mode, specificCounts))
		}
	}
	slices.Sort(unknown)
	if len(unknown) > 0 {
		line("Still uncertain:")
		for _, item := range unknown[:min(len(unknown), 6)] {
			line("  %s", item)
		}
		if len(unknown) > 6 {
			line("  (+%d more questions)", len(unknown)-6)
		}
	}
	line("Use --json for evidence and full coverage details.")
	_, err := io.WriteString(out, b.String())
	return err
}

func auxiliaryMapNode(n mapdoc.Node) bool {
	role := n.Properties["role"]
	if role == "test" || role == "fixture" || role == "example" || role == "vendored" {
		return true
	}
	for _, p := range n.Paths {
		p = strings.ToLower(p)
		if strings.HasPrefix(p, "test/") || strings.HasPrefix(p, "tests/") || strings.HasPrefix(p, "testdata/") || strings.HasPrefix(p, "fixtures/") || strings.HasPrefix(p, "examples/") || strings.HasPrefix(p, "vendor/") || strings.Contains(p, "/testdata/") || strings.Contains(p, "/fixtures/") {
			return true
		}
	}
	return false
}

func safeMapLabel(value string) string {
	value = terminalValue(strings.TrimSpace(value))
	runes := []rune(value)
	if len(runes) > 96 {
		value = string(runes[:96]) + "…"
	}
	return value
}

// componentDepth is the number of directories between the repository root
// and the component root.
func componentDepth(n mapdoc.Node) int {
	root := n.Properties["root"]
	if root == "" || root == "." {
		return 0
	}
	return strings.Count(root, "/") + 1
}

func mapNodeLabel(n mapdoc.Node) string {
	name := strings.TrimSpace(n.Name)
	if name == "" || name == "?" {
		root := n.Properties["root"]
		if root == "" || root == "." {
			// The node is at the repository root; a manifest filename is
			// not a useful display name. Use the stable placeholder "(root)".
			name = "(root)"
		} else {
			name = path.Base(root)
		}
	}
	return safeMapLabel(name)
}

// mapCounts holds pre-computed counts of specific partial-coverage patterns
// so that mapCoverageSummary can produce specific rather than generic messages.
type mapCounts struct {
	helmPartial int // NodeDeployable nodes with reason helm_templates_not_rendered
}

// mapSpecificCounts inspects visible nodes and counts specific partial-coverage
// patterns that can make "Still uncertain" lines more informative.
func mapSpecificCounts(nodes []mapdoc.Node) mapCounts {
	var c mapCounts
	for _, n := range nodes {
		if n.Kind == mapdoc.NodeDeployable && n.Coverage.Status == mapdoc.CoveragePartial {
			if slices.Contains(n.Coverage.Reasons, "helm_templates_not_rendered") {
				c.helmPartial++
			}
		}
	}
	return c
}

func mapCoverageSummary(q mapdoc.QuestionCoverage, mode string, counts mapCounts) string {
	switch q.Question {
	case "source_binding":
		if mode == "directory" {
			return "Source identity: live directory has no full-content digest"
		}
		return "Source identity: snapshot could not be fully verified"
	case "content":
		return "Content: some selected files were omitted or unreadable"
	case "components":
		return "Components: some project declarations or references may be unresolved"
	case "deployables":
		if counts.helmPartial > 0 {
			noun := "Helm chart"
			if counts.helmPartial != 1 {
				noun = "Helm charts"
			}
			return fmt.Sprintf("Deployables: %d %s not rendered (templates require evaluation for complete coverage)", counts.helmPartial, noun)
		}
		return "Deployables: some build or deployment declarations may be unrecognized"
	case "interfaces":
		return "Interfaces: some entry points or contracts may be unrecognized"
	case "capabilities":
		return "Capabilities: some service dependencies may be unrecognized"
	case "packages":
		return "Packages: no complete package inventory is established"
	case "routing":
		return "Routing: follow-up plans have not been evaluated"
	case "analyzer_coverage":
		if slices.Contains(q.Reasons, "no_analyzer_report_attached") {
			return "Analyzer coverage: no analyzer report attached"
		}
		return "Analyzer coverage: supplied reports do not prove exhaustive coverage"
	default:
		return safeMapLabel(strings.ReplaceAll(q.Question, "_", " ")) + ": needs review"
	}
}

// runnableDeployableKind returns true for deployable kinds that describe
// something that runs, builds, or orchestrates: container images,
// Compose/Serverless/Aspire services, Kubernetes workloads, Helm charts,
// Terraform modules, CloudFormation functions and container tasks. CI workflows (kind "workflow")
// return false; they are counted separately as "+N CI workflows" and shown by
// name only when no other runnable deployables are present. Kubernetes
// cluster-management objects also return false; unknown kinds are not promoted
// to runnable entries and remain in the supporting-declaration count.
func runnableDeployableKind(kind, provider string) bool {
	switch kind {
	case "container_build", "container":
		return true
	case "workload":
		return true
	case "function", "container_task", "archive", "process":
		return true
	case "service":
		// Kubernetes Service objects are cluster-management; Compose/Serverless/Aspire
		// services describe runnable processes.
		return provider != "kubernetes" && provider != "tekton"
	case "infrastructure":
		// Helm charts and Terraform modules describe runnable deployments;
		// Kubernetes infrastructure objects (ServiceAccounts, ConfigMaps, etc.) do not.
		return provider == "helm" || provider == "terraform"
	case "resource":
		// Kubernetes generic resources are cluster-management objects.
		return false
	case "library":
		// Helm library charts only provide templates to other charts.
		return false
	case "workflow":
		// CI workflows are separated from runnable deployables so that large
		// monorepos with many workflows don't bury the container builds and workloads.
		// The caller handles workflows in a dedicated ciWorkflows bucket.
		return false
	}
	return false
}

// componentRoot returns a component's clean root directory, "." for the
// repository root.
func componentRoot(n mapdoc.Node) string {
	root := n.Properties["root"]
	if root == "" {
		return "."
	}
	return path.Clean(root)
}

func (settings resolvedMapSettings) buildOptions(opts *options, revision string) dircuemap.Options {
	sharedBytes := settings.GitSharedReadBytes
	if sharedBytes == 0 {
		sharedBytes = -1
	}
	digestBytes := settings.DigestBytes
	if digestBytes == 0 {
		digestBytes = -1
	}
	return dircuemap.Options{
		Source:                    opts.source,
		Revision:                  revision,
		Tree:                      opts.tree,
		ErrorPolicy:               opts.onError,
		Workers:                   settings.Workers,
		MaxFiles:                  settings.MaxFiles,
		MaxFileBytes:              settings.MaxFileBytes,
		GitCacheBytes:             settings.GitCacheBytes,
		GitSharedReadBytes:        sharedBytes,
		DigestScope:               settings.DigestScope,
		DigestFormat:              settings.DigestFormat,
		DigestBytes:               digestBytes,
		DisableTreeSummary:        !settings.SummarizeTrees,
		RegistryMaxConfigurations: settings.RegistryMaxConfigurations,
		DeclarationMaxDocuments:   settings.DeclarationMaxDocuments,
		DeclarationMaxInputBytes:  settings.DeclarationMaxInputBytes,
		IntentObservations:        settings.IntentObservations,
		ResolutionWork:            settings.ResolutionWork,
		ResolutionMaxFiles:        settings.ResolutionMaxFiles,
		ResolutionMaxBytes:        settings.ResolutionMaxBytes,
		ResolutionLockfileBytes:   settings.ResolutionLockfileBytes,
	}
}

func applyMapSettings(doc *mapdoc.Document, settings resolvedMapSettings) {
	doc.EffectiveSettings = make([]mapdoc.EffectiveSetting, 0, len(settings.Report.Settings))
	for _, s := range settings.Report.Settings {
		doc.EffectiveSettings = append(doc.EffectiveSettings, mapdoc.EffectiveSetting{Name: s.Name, Value: s.Value, Unit: s.Unit, Category: s.Category, Origin: s.Origin})
	}
}
