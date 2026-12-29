package cli

import (
	"strconv"

	"github.com/war-and-code/dircue/v2/internal/deployables"
	"github.com/war-and-code/dircue/v2/internal/environments"
	"github.com/war-and-code/dircue/v2/internal/formats"
	"github.com/war-and-code/dircue/v2/internal/intentmap"
	"github.com/war-and-code/dircue/v2/internal/projects"
	"github.com/war-and-code/dircue/v2/internal/registries"
	"github.com/war-and-code/dircue/v2/internal/scanner"
	"github.com/war-and-code/dircue/v2/internal/structure"
)

// These entries expose safety and implementation bounds without making them
// tunable or enabling any of the optional analysis modules they describe.
func fixedMapSettings() []mapEffectiveSetting {
	var settings []mapEffectiveSetting
	add := func(name string, value int64, unit, description string) {
		v := strconv.FormatInt(value, 10)
		settings = append(settings, mapEffectiveSetting{Name: name, Value: v, Unit: unit, Category: "fixed-safety-bound", Origin: "fixed", Description: description, Minimum: v, Maximum: v})
	}
	lanes, single, concurrent := scanner.GitStorageBounds()
	add("git.object_lanes", int64(lanes), "lanes", "Maximum concurrent Git object-storage lanes; fixed to bound aggregate reader overhead.")
	add("git.retained_readers_single_lane", int64(single), "readers", "Retained pack readers with one storage lane; delta resolution may open additional transient readers.")
	add("git.retained_readers_per_concurrent_lane", int64(concurrent), "readers", "Retained pack readers per lane when concurrent; excludes transient delta readers.")
	add("worker.read_ahead_bytes", scanner.WorkerReadAheadBytes, "bytes", "Maximum size for an optional full read shared with metrics or structure per worker.")
	add("formats.notebook_file_bytes", formats.MaxNotebookBytes, "bytes", "Maximum complete notebook input for the format observer.")
	add("formats.files", formats.MaxFiles, "files", "Maximum retained format-inspection files; lexical admission and omissions are disclosed in format coverage.")
	add("formats.file_bytes", formats.MaxFileBytes, "bytes", "Maximum inspected prefix per format candidate; formats do not expand archives or execute content.")
	add("formats.input_bytes", formats.MaxInputBytes, "bytes", "Total format-inspection input bound; limits content work independently of the inventory size.")
	add("formats.output_bytes", formats.MaxOutputBytes, "bytes", "Serialized format report safety bound.")
	add("formats.parser_depth", formats.MaxDepth, "levels", "Structured format parser depth bound.")
	add("formats.parser_tokens", formats.MaxTokens, "tokens", "Structured format parser token bound.")
	add("manifests.file_bytes", projects.MaxManifestBytes, "bytes", "Maximum complete manifest read for project declarations; larger inputs are reported as omitted.")
	add("registries.file_bytes", registries.MaxFileBytes, "bytes", "Maximum registry configuration read during registry analysis, which map enables.")
	add("environments.inventory_paths", environments.DefaultMaxInventoryPaths, "paths", "Maximum retained paths for environment analysis, which map enables.")
	add("environments.file_bytes", environments.DefaultMaxGlobalJSONBytes, "bytes", "Maximum global.json input in environment analysis.")
	add("environments.input_bytes", environments.DefaultMaxInputBytes, "bytes", "Total input bound for environment analysis.")
	add("environments.requirements", environments.DefaultMaxRequirements, "requirements", "Retained requirement bound for environment analysis.")
	add("environments.contexts", environments.DefaultMaxContexts, "contexts", "Retained context bound for environment analysis.")
	add("environments.output_bytes", environments.DefaultMaxOutputBytes, "bytes", "Serialized environment report bound.")
	add("structure.report_functions", int64(scanner.FunctionReportLimit()), "functions", "Maximum retained functions across an explicitly requested structural report; the optional worker is not enabled by map.")
	add("structure.file_functions", structure.FunctionLimit, "functions", "Maximum retained function records per file for explicitly requested structural analysis.")
	add("intent.import_tokens_per_file", intentmap.DefaultMaxLexicalTokensPerFile, "tokens", "Maximum retained lexical tokens per Java, Kotlin, C#, Visual Basic, JavaScript, or TypeScript import candidate; reaching this bound makes import coverage partial.")
	lineBytes, processLines, inventoryFiles, inventoryBytes := deployables.ProcfileBounds()
	add("deployables.procfile_line_bytes", int64(lineBytes), "bytes", "Maximum bytes per root Procfile declaration line; longer lines are omitted with a diagnostic.")
	add("deployables.procfile_process_lines", int64(processLines), "lines", "Maximum nonblank process declaration lines inspected in a root Procfile.")
	add("deployables.procfile_inventory_paths", int64(inventoryFiles), "paths", "Maximum retained Python/JavaScript paths for Procfile target binding; reaching the cap disables binding rather than choosing from an incomplete inventory.")
	add("deployables.procfile_inventory_bytes", int64(inventoryBytes), "bytes", "Maximum retained path bytes for Procfile target binding; map reports qualification if a Procfile needs an incomplete inventory.")
	tokens, interpolationDepth, sourceReferences := deployables.AspireBounds()
	add("deployables.aspire_tokens_per_file", int64(tokens), "tokens", "Maximum lexical tokens per Aspire AppHost candidate; reaching the cap omits that source declaration with a diagnostic.")
	add("deployables.aspire_interpolation_depth", int64(interpolationDepth), "levels", "Maximum nested C# string interpolation depth in an Aspire AppHost candidate.")
	add("deployables.aspire_source_references", int64(sourceReferences), "references", "Maximum direct AddProject source observations per Aspire AppHost file; reaching the cap omits the candidate with a diagnostic.")
	aliasFiles, aliasFileBytes, aliasInputBytes := deployables.AspireAliasBounds()
	add("deployables.aspire_alias_source_files", int64(aliasFiles), "files", "Maximum selected helper C# files and same-root C# project declarations in each AppHost alias context; the host's own Program.cs has a separate declaration budget.")
	add("deployables.aspire_alias_source_file_bytes", int64(aliasFileBytes), "bytes", "Maximum complete size of one selected file in an AppHost alias context; oversize files qualify that AppHost as incomplete.")
	add("deployables.aspire_alias_source_input_bytes", aliasInputBytes, "bytes", "Separate alias-context budget per AppHost source subtree; it does not consume the deployable declaration input budget.")
	return settings
}
