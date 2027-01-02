// Package cli provides legacy language analysis and structured profiling commands.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/deployables"
	"github.com/war-and-code/dircue/v2/internal/detectors"
	"github.com/war-and-code/dircue/v2/internal/focus"
	"github.com/war-and-code/dircue/v2/internal/lockfiles"
	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/internal/projects"
	"github.com/war-and-code/dircue/v2/internal/registries"
	"github.com/war-and-code/dircue/v2/internal/scanner"
	"github.com/war-and-code/dircue/v2/internal/structure"
)

// nameContextKey is the unexported context key for the display name.
type nameContextKey struct{}

// contextName retrieves the display name stored by ExecuteAs. It returns
// "dircue" when no name has been set (e.g. in tests that call Execute directly).
func contextName(ctx context.Context) string {
	if name, ok := ctx.Value(nameContextKey{}).(string); ok && name != "" {
		return name
	}
	return "dircue"
}

// Version may be set by release builds with -ldflags "-X github.com/war-and-code/dircue/v2/internal/cli.Version=...".
var Version = defaultVersion

type options struct {
	declarationDocuments   int
	declarationInputBytes  int64
	registryConfigurations int
	lockfileCount          int
	lockfileBytes          int64
	lockfileInputBytes     int64
	// displayName is the human-facing program name, either "dircue" or "dirq".
	// It is set once per Execute/ExecuteAs call and must not be mutated after
	// the cobra tree is built.
	displayName            string
	environments           bool
	lockfiles              bool
	npmWorkspaceLocks      bool
	assessment             bool
	availability           bool
	focusProject           string
	focusRelated           []string
	focusAffectedBy        string
	json                   bool
	breakdown              bool
	workers                int
	maxFileBytes           int64
	source                 string
	revision               string
	tree                   string
	onError                string
	maxTreeSize            int
	strategies             bool
	fileStrategies         map[string]string
	metrics                bool
	metricsScope           string
	metricsMaxFileBytes    int64
	metricsFiles           bool
	projects               bool
	declarations           bool
	discovery              bool
	registries             bool
	graph                  bool
	structure              bool
	structureFunctions     bool
	structureHotspots      bool
	formats                bool
	structuralWorker       string
	structuralMaxFileBytes int64
	structuralTimeout      time.Duration
	rulesFile              string
	syftReport             string
	syftRoot               string
	syftReportSHA256       string
	syftSourceTree         string
	syftMaxBytes           int64
}

// Execute runs one invocation using the binary's invoked name (os.Args[0]) to
// determine the display name shown in help and error text. It is the entry
// point for the repo-root main.go. For an explicit name selection use
// ExecuteAs directly.
//
// Errors are returned without printing; the caller decides how to display them
// and which process exit code to use.
func Execute(ctx context.Context, args []string, out, errOut io.Writer) error {
	return ExecuteAs(ctx, detectName(os.Args[0]), args, out, errOut)
}

// ExecuteAs is the core entry point. The name parameter sets the display name
// shown in help, usage, and error-hint text; it must be "dircue" or "dirq".
// Unrecognised values are silently normalised to "dircue". JSON output always
// uses "dircue" regardless of name so that machine-readable consumers are
// unaffected by the invoked alias.
func ExecuteAs(ctx context.Context, name string, args []string, out, errOut io.Writer) error {
	if name != "dircue" && name != "dirq" {
		name = "dircue"
	}
	// Store the display name in the context so that diagnostic helper functions
	// (which only receive cmd or ctx) can emit the right name in error messages.
	ctx = context.WithValue(ctx, nameContextKey{}, name)

	// Cobra treats nil as a request to consume the host process's arguments.
	// This API always uses only the arguments supplied by its caller.
	if args == nil {
		args = []string{}
	}
	root := newRootCommand(name, out, errOut)
	root.SetArgs(args)
	command, executeErr := root.ExecuteContextC(ctx)
	err := safeCLIError(executeErr)
	if err == nil {
		return nil
	}
	var outcome *comparisonExit
	if !errors.As(err, &outcome) && command != nil && command.Name() == "compare" && command.Parent() != nil && command.Parent().Name() == "map" {
		_, commandArgs, findErr := root.Find(args)
		if findErr == nil && mapCompareExitCodesSelected(command, commandArgs) {
			return &comparisonErrorExit{cause: err}
		}
	}
	return err
}

// mapCompareExitCodesSelected reparses only the resolved command's arguments
// with unknown flags ignored. This lets an explicit --exit-code after an
// unrelated invalid flag select its error contract without scanning strings
// in other commands' flag values or paths. Known non-contract flags are
// registered as no-op values so malformed values do not stop this probe.
func mapCompareExitCodesSelected(command *cobra.Command, args []string) bool {
	var selected bool
	flags := pflag.NewFlagSet("map compare exit-code probe", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	command.Flags().VisitAll(func(flag *pflag.Flag) {
		if flag.Name == "exit-code" {
			flags.BoolVar(&selected, flag.Name, false, flag.Usage)
			probe := flags.Lookup(flag.Name)
			probe.Shorthand = flag.Shorthand
			probe.NoOptDefVal = flag.NoOptDefVal
			return
		}
		copy := *flag
		copy.Value = ignoredFlagValue{kind: flag.Value.Type(), noOpt: flag.NoOptDefVal != ""}
		copy.Changed = false
		flags.AddFlag(&copy)
	})
	flags.ParseErrorsAllowlist.UnknownFlags = true
	err := flags.Parse(args)
	if flags.Lookup("exit-code").Changed && selected {
		return true
	}
	return err != nil && strings.Contains(err.Error(), `--exit-code`)
}

type ignoredFlagValue struct {
	kind  string
	noOpt bool
}

func (v ignoredFlagValue) String() string   { return "" }
func (v ignoredFlagValue) Type() string     { return v.kind }
func (v ignoredFlagValue) Set(string) error { return nil }
func (v ignoredFlagValue) IsBoolFlag() bool { return v.noOpt }

type comparisonErrorExit struct{ cause error }

func (e *comparisonErrorExit) Error() string { return e.cause.Error() }
func (e *comparisonErrorExit) Unwrap() error { return e.cause }

// newRootCommand builds the complete command tree under the given display
// name. capabilities --cli describes a tree built as "dircue", so its JSON is
// the same whichever name was invoked.
func newRootCommand(name string, out, errOut io.Writer) *cobra.Command {
	opts := &options{displayName: name}
	root := &cobra.Command{
		Use:           name + " [path]",
		Short:         "Profile source code repos and other directories of computer content",
		Long:          "Analyze languages in a Git revision, or profile a plain directory without Git. With no subcommand, emit the github-linguist directory output format. Git repository roots use committed HEAD content by default; --source directory scans current files.\n\nAutomation: --json emits data on stdout; diagnostics and warnings go to stderr. Success exits 0; handled errors exit 1 except map compare --exit-code errors, which exit 3. Successful reports may have partial coverage: inspect module status, coverage, and omissions. Empty language statistics do not prove an empty directory; analyze discovery inventories metadata. Legacy --json and analyze all --json have different output contracts. Use capabilities --cli --json for CLI contracts, capabilities --guide for workflows, and capabilities --schema profile --json for an offline schema. Plain capabilities describes planning modules; plan creates inert saved-report follow-ups.",
		Example:       "  " + name + " --json /checkout\n  " + name + " analyze discovery --source directory --json /content\n  " + name + " analyze all --declarations --json /checkout\n  " + name + " capabilities --cli --json",
		Version:       effectiveVersion(),
		Args:          pathArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return missingPathCommandHint(cmd, args, run(cmd, args, opts, "languages"))
		},
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetVersionTemplate(name + " {{.Version}}\n")
	root.SetOut(out)
	root.SetErr(errOut)
	root.SetFlagErrorFunc(flagErrorWithHint)
	flags := root.PersistentFlags()
	flags.BoolVarP(&opts.json, "json", "j", false, "Emit JSON")
	flags.BoolVarP(&opts.breakdown, "breakdown", "b", false, "Include file paths in language results (no effect on other profilers)")
	flags.BoolVarP(&opts.strategies, "strategies", "s", false, "Show the language detection strategy for each file, text output (no effect on other profilers)")
	flags.IntVar(&opts.workers, "workers", 0, "Number of concurrent file workers (0 selects automatically)")
	flags.Int64Var(&opts.maxFileBytes, "max-file-bytes", 0, "Skip files larger than this many bytes (0 disables the optional size limit)")
	flags.StringVar(&opts.source, "source", "auto", "Content source: auto (self-contained checkout), git (including external metadata), or directory")
	flags.StringVarP(&opts.revision, "rev", "r", "HEAD", "Git revision to analyze")
	flags.StringVar(&opts.tree, "tree", "", "Exact Git tree object ID to analyze (mutually exclusive with --rev)")
	flags.StringVar(&opts.onError, "on-error", "fail", "Per-file read errors: fail or continue with explicit omissions")
	root.MarkFlagsMutuallyExclusive("rev", "tree")
	flags.IntVarP(&opts.maxTreeSize, "tree-size", "t", 100000, "Maximum number of files scanned")
	analyze := &cobra.Command{
		Use:     "analyze",
		Short:   "Run a selected profiler",
		Long:    "Choose the profiler for the evidence you need. Discovery inventories metadata; languages retains Linguist-compatible output; all combines languages and ecosystem hints with explicitly selected optional modules. Git repository roots use committed HEAD unless --source directory is selected. No heavier profiler is enabled by choosing this group.",
		Example: "  " + name + " analyze discovery --json /checkout\n  " + name + " analyze languages --source directory --json /content\n  " + name + " analyze all --declarations --metrics --json /checkout",
		RunE:    analysisSelectionError,
	}
	for _, mode := range []string{"languages", "discovery", "formats", "rules", "registries", "metrics", "projects", "declarations", "environments", "lockfiles", "assessment", "focus", "availability", "graph", "packages", "structure", "frameworks", "ecosystems", "all"} {
		command := &cobra.Command{
			Use:   mode + " [path]",
			Short: "Analyze " + mode,
			Args:  pathArgs,
			RunE:  func(cmd *cobra.Command, args []string) error { return run(cmd, args, opts, mode) },
		}
		setExtendedCommandHelp(command, mode, name)
		if mode == "metrics" || mode == "all" || mode == "structure" || mode == "focus" {
			command.Flags().BoolVar(&opts.metricsFiles, "files", false, "Include per-file metrics or structural observations")
		}
		if mode == "structure" || mode == "all" {
			command.Flags().BoolVar(&opts.structureHotspots, "hotspots", false, "Summarize measured function populations and retain highest-valued metric evidence")
			command.Flags().BoolVar(&opts.structureFunctions, "functions", false, "Include bounded function-space metrics from the structural worker")
			command.Flags().StringVar(&opts.structuralWorker, "structural-worker", "", "Path to the optional native structural worker")
			command.Flags().Int64Var(&opts.structuralMaxFileBytes, "structural-max-file-bytes", structure.MaxSourceBytes, "Maximum complete source bytes for structural analysis (at most 8388608)")
			command.Flags().DurationVar(&opts.structuralTimeout, "structural-timeout", 10*time.Second, "Time limit for each structural worker invocation")
		}
		if mode == "metrics" || mode == "all" || mode == "focus" {
			command.Flags().StringVar(&opts.metricsScope, "metrics-scope", "source", "Metrics selection: source (language statistics) or text (all detected text languages)")
			command.Flags().Int64Var(&opts.metricsMaxFileBytes, "metrics-max-file-bytes", 16777216, "Skip metrics for larger files; maximum 268435456 bytes")
		}
		if mode == "rules" || mode == "registries" || mode == "all" {
			command.Flags().BoolVar(&opts.discovery, "discovery", false, "Summarize regular-file metadata and candidate manifests/artifacts")
		}
		if mode == "focus" {
			addFocusFlags(command, opts)
		}
		if mode == "registries" || mode == "all" {
			command.Flags().IntVar(&opts.registryConfigurations, "registry-configurations-per-ecosystem", 0, "Maximum registry configuration files per ecosystem")
		}
		if mode == "declarations" || mode == "lockfiles" || mode == "environments" || mode == "assessment" || mode == "all" {
			command.Flags().IntVar(&opts.declarationDocuments, "declarations-per-ecosystem", 0, "Maximum manifest files per ecosystem; enables isolated budgets")
			command.Flags().Int64Var(&opts.declarationInputBytes, "declaration-input-bytes", 0, "Maximum manifest input bytes per ecosystem; enables isolated budgets")
		}
		if mode == "lockfiles" || mode == "assessment" || mode == "all" {
			command.Flags().IntVar(&opts.lockfileCount, "lockfiles-per-ecosystem", 0, "Maximum lockfiles per ecosystem; enables isolated budgets")
			command.Flags().Int64Var(&opts.lockfileBytes, "lockfile-bytes", 0, "Maximum bytes per lockfile; enables isolated budgets")
			command.Flags().Int64Var(&opts.lockfileInputBytes, "lockfile-input-bytes", 0, "Maximum input bytes per ecosystem; enables isolated budgets")
		}
		if mode == "lockfiles" || mode == "all" {
			command.Flags().BoolVar(&opts.npmWorkspaceLocks, "npm-workspace-locks", false, "Compare npm workspace members with the lockfile of the nearest workspace root that lists them; implies --lockfiles")
		}
		if mode == "all" {
			command.Flags().BoolVar(&opts.assessment, "assessment", false, "Collect factual repository, project, workspace, and lockfile measurements with per-metric coverage")
			command.Flags().BoolVar(&opts.lockfiles, "lockfiles", false, "Associate selected npm and NuGet lockfiles and run named static declaration checks")
			command.Flags().BoolVar(&opts.environments, "environments", false, "Map declared project environments using manifest evidence and bounded global.json and Python/Node/Rust toolchain inputs")
			command.Flags().BoolVar(&opts.availability, "availability", false, "Inspect bounded source-availability evidence without fetching missing material")
			command.Flags().BoolVar(&opts.formats, "formats", false, "Inspect bounded content for format evidence, including data and artifact files")
			command.Flags().BoolVar(&opts.declarations, "declarations", false, "Read declared project identities, workspace relationships, requirements, and interfaces")
			command.Flags().BoolVar(&opts.registries, "registries", false, "Read selected NuGet, npm, Maven and Cargo registry declarations; disclose qualified names and sanitized origins")
			command.Flags().BoolVar(&opts.graph, "graph", false, "Analyze static .NET project-reference graphs (includes project inventory)")
			command.Flags().BoolVar(&opts.projects, "projects", false, "Map projects, declared build requirements, and content composition")
			command.Flags().BoolVar(&opts.structure, "structure", false, "Run optional structural analysis with the specified worker")
			command.Flags().BoolVar(&opts.metrics, "metrics", false, "Count code, comment, and blank lines and estimate complexity with scc")
		}
		if mode == "rules" || mode == "all" {
			command.Flags().StringVar(&opts.rulesFile, "rules-file", "", "Apply an explicit caller-supplied JSON ruleset; never discovers rulesets automatically")
		}
		if mode == "packages" || mode == "all" || mode == "assessment" {
			addPackageFlags(command, opts)
		}
		analyze.AddCommand(command)
	}
	analyze.AddCommand(newExplainCommand(opts), newContentCommand(opts))
	root.AddCommand(analyze)
	history, cache := newHistoryCommand(name), newCacheCommand(name)
	setSavedReportHelp(history)
	setSavedReportHelp(cache)
	root.AddCommand(history, cache)
	root.AddCommand(newSnapshotCommand(opts))
	root.AddCommand(newReconcileCommand(opts))
	root.AddCommand(newCompareCommand(opts))
	root.AddCommand(newPlanCommand(opts))
	root.AddCommand(newCapabilitiesCommand(opts))
	mapCommand := newMapCommand(opts)
	mapCommand.AddCommand(newMapCompareCommand(opts))
	root.AddCommand(mapCommand)
	return root
}

func pathArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 1 {
		return fmt.Errorf("%s%s", fmt.Sprintf("expected at most one directory path, received %d", len(args)), subcommandTypoSuffix(cmd, args[0]))
	}
	return nil
}

func run(cmd *cobra.Command, args []string, opts *options, mode string) error {
	if opts.workers < 0 {
		return fmt.Errorf("--workers must be zero or greater")
	}
	if opts.maxFileBytes < 0 {
		return fmt.Errorf("--max-file-bytes must be zero or greater")
	}
	packageReport, err := loadPackageEvidence(cmd, opts, mode)
	if err != nil {
		return err
	}
	ruleProgram, err := loadRules(cmd, opts, mode)
	if err != nil {
		return err
	}
	var metrics *scanner.MetricsOptions
	if mode == "metrics" || ((mode == "all" || mode == "focus") && opts.metrics) {
		if opts.metricsScope != "source" && opts.metricsScope != "text" {
			return enumValueError("--metrics-scope", "source or text", opts.metricsScope, []string{"source", "text"})
		}
		if opts.metricsMaxFileBytes <= 0 || opts.metricsMaxFileBytes > 268435456 {
			return fmt.Errorf("--metrics-max-file-bytes must be between 1 and 268435456")
		}
		metrics = &scanner.MetricsOptions{Scope: opts.metricsScope, MaxFileBytes: opts.metricsMaxFileBytes, IncludeFiles: opts.metricsFiles}
	} else if mode == "all" || mode == "focus" {
		for _, flag := range []string{"files", "metrics-scope", "metrics-max-file-bytes"} {
			if cmd.Flags().Changed(flag) && !(flag == "files" && opts.structure) {
				return fmt.Errorf("--%s requires --metrics", flag)
			}
		}
	}
	var structural *structure.Client
	if mode == "structure" || (mode == "all" && opts.structure) {
		if opts.structuralMaxFileBytes < 1 || opts.structuralMaxFileBytes > structure.MaxSourceBytes {
			return fmt.Errorf("--structural-max-file-bytes must be between 1 and %d", structure.MaxSourceBytes)
		}
		if opts.structuralTimeout <= 0 {
			return fmt.Errorf("--structural-timeout must be positive")
		}
		if opts.structuralWorker == "" {
			return fmt.Errorf("structure requires --structural-worker /path/to/dircue-structural-worker; select a trusted matching worker explicitly")
		}
		var err error
		structural, err = structure.New(structure.Options{Hotspots: opts.structureHotspots, Functions: opts.structureFunctions, Worker: opts.structuralWorker, MaxFileBytes: opts.structuralMaxFileBytes, Timeout: opts.structuralTimeout})
		if err != nil {
			return err
		}
	} else if mode == "all" {
		for _, flag := range []string{"hotspots", "functions", "structural-worker", "structural-max-file-bytes", "structural-timeout"} {
			if cmd.Flags().Changed(flag) {
				return fmt.Errorf("--%s requires --structure", flag)
			}
		}
	}
	path := "."
	if len(args) == 1 {
		path = args[0]
	}
	if opts.source != "auto" && opts.source != "git" && opts.source != "directory" {
		return enumValueError("--source", "auto, git, or directory", opts.source, []string{"auto", "git", "directory"})
	}
	if cmd.Flags().Changed("rev") && opts.revision == "" {
		return fmt.Errorf("--rev requires a Git revision")
	}
	if cmd.Flags().Changed("tree") && opts.tree == "" {
		return fmt.Errorf("--tree requires a full Git tree object ID")
	}
	if opts.onError != "fail" && opts.onError != "continue" {
		return enumValueError("--on-error", "fail or continue", opts.onError, []string{"fail", "continue"})
	}
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		if opts.tree != "" {
			return fmt.Errorf("--tree requires a directory path")
		}
		if mode != "languages" {
			return fmt.Errorf("%s analysis requires a directory", mode)
		}
		if cmd.Flags().Changed("rev") && opts.source == "directory" {
			return fmt.Errorf("--rev requires a Git content source")
		}
		// Linguist's single-file branch always inspects HEAD (or a flat
		// FileBlob), independently of the directory-only --rev argument.
		fileOpts := *opts
		fileOpts.revision = ""
		return runFile(cmd, path, &fileOpts)
	}
	if cmd.Flags().Changed("rev") && opts.source == "directory" {
		return fmt.Errorf("--rev requires a Git content source")
	}
	if (cmd.Flags().Changed("rev") || cmd.Flags().Changed("tree")) && opts.source == "auto" {
		opts.source = "git"
	}
	if !cmd.Flags().Changed("rev") || opts.source == "directory" {
		opts.revision = ""
	}
	var focusRequest *focus.Request
	if mode == "focus" {
		if err := validateFocusFlags(cmd, opts); err != nil {
			return err
		}
		focusRequest = &focus.Request{Project: opts.focusProject, Related: opts.focusRelated, AffectedBy: opts.focusAffectedBy}
	}
	var hooks []profile.Detector
	var assessmentDeployables *deployables.Collector
	if mode == "all" || mode == "assessment" || mode == "frameworks" || mode == "ecosystems" {
		hooks = detectors.Default()
	}
	if mode == "assessment" || (mode == "all" && opts.assessment) {
		assessmentDeployables = deployables.NewCollector(deployables.Options{})
		hooks = append(hooks, assessmentDeployables)
	}
	if mode == "all" {
		if opts.registryConfigurations != 0 && !opts.registries {
			return fmt.Errorf("registry configuration limit requires --registries")
		}
		if (opts.lockfileCount != 0 || opts.lockfileBytes != 0 || opts.lockfileInputBytes != 0) && !opts.lockfiles && !opts.assessment && !opts.npmWorkspaceLocks {
			return fmt.Errorf("lockfile limits require --lockfiles or --assessment")
		}
		if (opts.declarationDocuments != 0 || opts.declarationInputBytes != 0) && !opts.declarations && !opts.lockfiles && !opts.assessment && !opts.npmWorkspaceLocks && !opts.environments {
			return fmt.Errorf("declaration limits require --declarations or a dependent module")
		}
	}
	for _, limit := range []struct {
		flag           string
		value, maximum int64
	}{
		{"declarations-per-ecosystem", int64(opts.declarationDocuments), declarations.MaxConfigurableDocuments},
		{"declaration-input-bytes", opts.declarationInputBytes, declarations.MaxConfigurableInputBytes},
		{"registry-configurations-per-ecosystem", int64(opts.registryConfigurations), registries.MaxConfigurableConfigurations},
		{"lockfiles-per-ecosystem", int64(opts.lockfileCount), lockfiles.MaxLockfiles},
		{"lockfile-bytes", opts.lockfileBytes, lockfiles.MaxFileBytes},
		{"lockfile-input-bytes", opts.lockfileInputBytes, lockfiles.MaxInputBytes},
	} {
		if limit.value < 0 || limit.value > limit.maximum {
			return fmt.Errorf("--%s must be between 0 and %d", limit.flag, limit.maximum)
		}
	}
	report, err := scanner.Scan(cmd.Context(), path, scanner.Options{
		DeclarationMaxDocuments: opts.declarationDocuments, DeclarationMaxInputBytes: opts.declarationInputBytes, RegistryMaxConfigurations: opts.registryConfigurations,
		Environments:      mode == "environments" || (mode == "all" && opts.environments),
		Assessment:        mode == "assessment" || (mode == "all" && opts.assessment),
		Lockfiles:         mode == "lockfiles" || (mode == "all" && opts.lockfiles),
		LockfileLimits:    lockfiles.Limits{EcosystemPools: opts.lockfileCount != 0 || opts.lockfileBytes != 0 || opts.lockfileInputBytes != 0, Lockfiles: opts.lockfileCount, FileBytes: opts.lockfileBytes, InputBytes: opts.lockfileInputBytes},
		NPMWorkspaceLocks: (mode == "lockfiles" || mode == "all") && opts.npmWorkspaceLocks,
		Focus:             focusRequest,
		Availability:      mode == "availability" || (mode == "all" && opts.availability),
		AvailabilityOnly:  mode == "availability",
		Source:            opts.source,
		Revision:          opts.revision,
		Tree:              opts.tree,
		ErrorPolicy:       scanner.ErrorPolicy(opts.onError),
		// Linguist accepts nonpositive limits and emits empty statistics.
		// A limit of one has the same result for every nonempty tree,
		// while preserving zero as the embedding API's default sentinel.
		MaxTreeSize:       max(1, opts.maxTreeSize),
		Workers:           opts.workers,
		MaxFileBytes:      opts.maxFileBytes,
		IncludeFiles:      opts.breakdown || opts.strategies,
		IncludeStrategies: opts.strategies,
		Detectors:         hooks,
		Metrics:           metrics,
		Projects:          mode == "projects" || mode == "graph" || packageReport != nil || (mode == "all" && (opts.projects || opts.graph)),
		Declarations:      mode == "declarations" || (mode == "all" && opts.declarations),
		DeclarationsOnly:  mode == "declarations" || mode == "environments" || mode == "lockfiles",
		Formats:           mode == "formats" || (mode == "all" && opts.formats),
		FormatsOnly:       mode == "formats",
		Discovery:         mode == "discovery" || opts.discovery,
		DiscoveryOnly:     mode == "discovery",
		Rules:             ruleProgram,
		RulesOnly:         mode == "rules",
		Registries:        mode == "registries" || (mode == "all" && opts.registries),
		RegistriesOnly:    mode == "registries",
		Structure:         structural,
		StructureFiles:    opts.metricsFiles,
	})
	if err != nil {
		return err
	}
	if assessmentDeployables != nil {
		if err := enrichAssessmentEntryPoints(cmd.Context(), report, assessmentDeployables.Finish()); err != nil {
			return err
		}
	}
	if mode == "graph" || (mode == "all" && opts.graph) {
		report.Graph = projects.AnalyzeGraph(report.Projects)
		report.SchemaVersion = profile.EnhancedSchemaVersion
	}
	if packageReport != nil {
		report.PackageEvidence, err = associatePackages(packageReport, report.Projects, opts)
		if err != nil {
			return err
		}
		report.SchemaVersion = profile.EnhancedSchemaVersion
	}
	if report.Declarations != nil {
		report.SchemaVersion = profile.DeclarationsSchemaVersion
	}
	if report.Formats != nil || (report.Structure != nil && report.Structure.Hotspots != nil) {
		report.SchemaVersion = profile.ContentSchemaVersion
	}
	if report.Focus != nil || report.Availability != nil || report.Explanation != nil {
		report.SchemaVersion = profile.TargetedSchemaVersion
	}
	if report.Environments != nil {
		report.SchemaVersion = profile.EnvironmentSchemaVersion
	}
	if report.Lockfiles != nil {
		report.SchemaVersion = profile.LockfilesSchemaVersion
	}
	if report.Assessment != nil {
		report.SchemaVersion = profile.AssessmentSchemaVersion
	}
	for _, warning := range report.Warnings {
		// The Linguist-compatible language commands have always treated an
		// unusable implicit Git source as an ordinary directory without writing
		// a diagnostic. Keep that process contract for the two auto-source
		// fallbacks that were historically silent. Structured commands, map, and
		// scanner API consumers still receive the warning.
		if mode == "languages" && opts.source == "auto" && legacyLanguageGitFallback(warning.Code) {
			continue
		}
		if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s: %s (%s)\n", terminalValue(warning.Path), terminalValue(warning.Message), warning.Code); err != nil {
			return err
		}
	}
	opts.fileStrategies = report.Strategies
	out := cmd.OutOrStdout()
	if mode == "languages" {
		return writeLanguages(out, report.Languages, opts)
	}
	if opts.json {
		switch mode {
		case "frameworks":
			return writeJSON(out, nonNilFindings(report.Frameworks))
		case "ecosystems":
			return writeJSON(out, nonNilFindings(report.Ecosystems))
		default:
			return writeJSON(out, report)
		}
	}
	switch mode {
	case "frameworks":
		return writeFindings(out, report.Frameworks)
	case "ecosystems":
		return writeFindings(out, report.Ecosystems)
	case "assessment":
		return writeAssessment(cmd.OutOrStdout(), report.Assessment)
	case "lockfiles":
		return writeLockfiles(out, report.Lockfiles)
	case "environments":
		return writeEnvironments(out, report.Environments)
	case "focus":
		return writeFocus(out, report)
	case "availability":
		return writeAvailability(out, report.Availability)
	case "projects":
		return writeProjects(out, report.Projects)
	case "declarations":
		return writeProjectDeclarations(out, report.Declarations)
	case "formats":
		return writeFormats(out, report.Formats)
	case "discovery":
		return writeDiscovery(out, report.Discovery)
	case "rules":
		if err := writeDiscovery(out, report.Discovery); err != nil {
			return err
		}
		return writeRules(out, report.Rules)
	case "registries":
		if err := writeDiscovery(out, report.Discovery); err != nil {
			return err
		}
		return writeRegistries(out, report.Registries)
	case "graph":
		return writeGraph(out, report.Graph)
	case "packages":
		return writePackageEvidence(out, report.PackageEvidence)
	case "structure":
		return writeStructure(out, report.Structure)
	case "metrics":
		return writeMetrics(out, report.Metrics, opts.metricsFiles)
	default:
		if err := writeAvailability(out, report.Availability); err != nil {
			return err
		}
		if err := writeFormats(out, report.Formats); err != nil {
			return err
		}
		if err := writeRegistries(out, report.Registries); err != nil {
			return err
		}
		if err := writeRules(out, report.Rules); err != nil {
			return err
		}
		if err := writePackageEvidence(out, report.PackageEvidence); err != nil {
			return err
		}
		if err := writeDiscovery(out, report.Discovery); err != nil {
			return err
		}
		if err := writeGraph(out, report.Graph); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(out, "Languages:"); err != nil {
			return err
		}
		if err := writeLanguages(out, report.Languages, opts); err != nil {
			return err
		}
		for _, section := range []struct {
			label    string
			findings []profile.Finding
		}{
			{"Ecosystems", report.Ecosystems}, {"Frameworks", report.Frameworks}, {"Layouts", report.Layouts},
		} {
			if _, err := fmt.Fprintf(out, "\n%s:\n", section.label); err != nil {
				return err
			}
			if err := writeFindings(out, section.findings); err != nil {
				return err
			}
		}
		if err := writeLockfiles(out, report.Lockfiles); err != nil {
			return err
		}
		if report.Environments != nil {
			if _, err := fmt.Fprintln(out, "\nEnvironments:"); err != nil {
				return err
			}
		}
		if err := writeEnvironments(out, report.Environments); err != nil {
			return err
		}
		if err := writeProjectDeclarations(out, report.Declarations); err != nil {
			return err
		}
		if report.Projects != nil {
			if _, err := fmt.Fprintln(out, "\nProjects:"); err != nil {
				return err
			}
			if err := writeProjects(out, report.Projects); err != nil {
				return err
			}
		}
		if report.Structure != nil {
			if _, err := fmt.Fprintln(out, "\nStructure:"); err != nil {
				return err
			}
			if err := writeStructure(out, report.Structure); err != nil {
				return err
			}
		}
		if report.Metrics != nil {
			if _, err := fmt.Fprintln(out, "\nMetrics:"); err != nil {
				return err
			}
			return writeMetrics(out, report.Metrics, opts.metricsFiles)
		}
		return nil
	}
}

func legacyLanguageGitFallback(code string) bool {
	return code == "git_head_not_found" || code == "git_no_commits_or_corrupt_gitdir"
}

func nonNilFindings(findings []profile.Finding) []profile.Finding {
	if findings == nil {
		return []profile.Finding{}
	}
	return findings
}

func writeJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func writeLanguages(out io.Writer, languages []profile.Language, opts *options) error {
	var totalBytes int64
	for _, language := range languages {
		totalBytes += language.Bytes
	}
	percentage := func(language profile.Language) string {
		if totalBytes == 0 {
			// Linguist formats 0/0 as the string NaN when an attribute forces
			// an otherwise empty file into its language statistics.
			return "NaN"
		}
		return fmt.Sprintf("%.2f", language.Percentage)
	}
	if opts.json {
		type legacyLanguage struct {
			Size       int64     `json:"size"`
			Percentage string    `json:"percentage"`
			Files      *[]string `json:"files,omitempty"`
		}
		result := make(map[string]legacyLanguage, len(languages))
		for _, language := range languages {
			entry := legacyLanguage{Size: language.Bytes, Percentage: percentage(language)}
			if opts.breakdown {
				files := language.Files
				if files == nil {
					files = []string{}
				}
				entry.Files = &files
			}
			result[language.Name] = entry
		}
		return json.NewEncoder(out).Encode(result)
	}
	ordered := slices.Clone(languages)
	slices.SortFunc(ordered, func(a, b profile.Language) int {
		if a.Bytes > b.Bytes {
			return -1
		}
		if a.Bytes < b.Bytes {
			return 1
		}
		// Ruby sorts ascending by size then reverses the stable result.
		return strings.Compare(b.FirstFile, a.FirstFile)
	})
	for _, language := range ordered {
		if _, err := fmt.Fprintf(out, "%-7s %-10s %s\n", percentage(language)+"%", strconv.FormatInt(language.Bytes, 10), language.Name); err != nil {
			return err
		}
	}
	if opts.breakdown || opts.strategies {
		if _, err := fmt.Fprintln(out); err != nil {
			return err
		}
		// Linguist emits breakdown groups in tree encounter order, independent
		// of the descending-size summary above.
		groups := slices.Clone(languages)
		slices.SortFunc(groups, func(a, b profile.Language) int {
			if a.FirstFile != "" && b.FirstFile != "" {
				return strings.Compare(a.FirstFile, b.FirstFile)
			}
			return strings.Compare(a.Name, b.Name)
		})
		for _, language := range groups {
			if _, err := fmt.Fprintf(out, "%s:\n", language.Name); err != nil {
				return err
			}
			for _, path := range language.Files {
				label := path
				if opts.strategies && opts.fileStrategies[path] != "" {
					label += " [" + opts.fileStrategies[path] + "]"
				}
				if _, err := fmt.Fprintf(out, "  %s\n", terminalValue(label)); err != nil {
					return err
				}
			}
			if _, err := fmt.Fprintln(out); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeFindings(out io.Writer, findings []profile.Finding) error {
	for _, finding := range findings {
		if _, err := fmt.Fprintf(out, "%s\t%s\n", terminalValue(finding.Name), terminalValue(finding.Root)); err != nil {
			return err
		}
	}
	return nil
}
