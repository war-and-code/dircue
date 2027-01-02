package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/reportdiff"
)

func newReconcileCommand(opts *options) *cobra.Command {
	var attachments []string
	var bindings, contextFile, selection string
	var limits dircuemap.ReconcileLimits
	var targetLimits dircuemap.TargetLimits
	var sharedBytes int64
	c := &cobra.Command{Use: "reconcile SNAPSHOT | ROOT", Short: "Reconcile a snapshot with offline package reports", Long: "Reconcile explicitly supplied report bytes with saved evidence, or select a live directory or Git source with --source. Bindings are caller assertions, not authenticated provenance. No report paths are followed and no external tools are run.",
		Example: "  " + opts.displayName + " reconcile snapshot.json --attach cyclonedx-json=bom.json --bindings bindings.json --json\n  " + opts.displayName + " reconcile --source git --rev HEAD --attach cyclonedx-json=bom.json .",
		Args:    cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			for _, flag := range languageOutputFlags {
				if cmd.Flags().Changed(flag) {
					return fmt.Errorf("--%s does not apply to reconciliation", flag)
				}
			}
			live := cmd.Flags().Changed("source")
			if live && opts.source != "directory" && opts.source != "git" {
				return fmt.Errorf("--source must be directory or git for live reconciliation")
			}
			if !live {
				for _, flag := range analysisFlagNames {
					if cmd.Flags().Changed(flag) {
						return fmt.Errorf("--%s requires live reconciliation with --source directory or git", flag)
					}
				}
				for _, flag := range []string{"context-file", "selection-sha256", "git-shared-read-bytes", "target-rows", "target-hash-bytes", "target-inspection-bytes", "target-inspection-files", "target-file-bytes", "target-output-bytes"} {
					if cmd.Flags().Changed(flag) {
						return fmt.Errorf("--%s requires live reconciliation", flag)
					}
				}
			} else {
				for _, flag := range []string{"rev", "tree", "on-error", "context-file", "selection-sha256"} {
					if cmd.Flags().Changed(flag) && cmd.Flags().Lookup(flag).Value.String() == "" {
						return fmt.Errorf("--%s requires a value", flag)
					}
				}
				if sharedBytes < 0 {
					return fmt.Errorf("--git-shared-read-bytes cannot be negative")
				}
				if cmd.Flags().Changed("tree-size") && opts.maxTreeSize < 1 {
					return fmt.Errorf("--tree-size must be positive")
				}
				if opts.source != "git" && (cmd.Flags().Changed("rev") || cmd.Flags().Changed("tree")) {
					return fmt.Errorf("--rev and --tree require --source git")
				}
			}
			if err := limits.Validate(); err != nil {
				return err
			}
			if len(attachments) == 0 {
				return fmt.Errorf("at least one --attach is required")
			}
			if len(attachments) > dircuemap.MaxReportAttachments {
				return fmt.Errorf("attachments exceed report count limit")
			}
			paths := make([]reportPath, 0, len(attachments))
			for i, value := range attachments {
				kind, path, ok := strings.Cut(value, "=")
				if !ok || path == "" || kind != "cyclonedx-json" && kind != "syft-json" {
					return fmt.Errorf("attachment[%d]: --attach requires cyclonedx-json=PATH or syft-json=PATH", i)
				}
				paths = append(paths, reportPath{kind, path})
			}
			var parsed []dircuemap.ReportBinding
			if cmd.Flags().Changed("bindings") {
				if bindings == "" {
					return fmt.Errorf("--bindings requires a value")
				}
				data, err := readReconcileInput(bindings, "bindings file", dircuemap.MaxBindingsBytes)
				if err != nil {
					return err
				}
				parsed, err = dircuemap.ParseReportBindings(data)
				if err != nil {
					return err
				}
			}
			reports, err := readReconcileAttachments(cmd.Context(), paths)
			if err != nil {
				return err
			}
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			var snapshot []byte
			if live {
				q := dircuemap.SnapshotOptions{Targets: &targetLimits, ScopeSHA256: selection}
				q.Map.GitSharedReadBytes = sharedBytes
				if sharedBytes == 0 {
					q.Map.GitSharedReadBytes = -1
				}
				q.Map.Source, q.Map.Tree, q.Map.Workers, q.Map.MaxFiles, q.Map.MaxFileBytes, q.Map.ErrorPolicy = opts.source, opts.tree, opts.workers, opts.maxTreeSize, opts.maxFileBytes, opts.onError
				if cmd.Flags().Changed("rev") {
					q.Map.Revision = opts.revision
				}
				if cmd.Flags().Changed("context-file") {
					contexts, err := readGenerationContexts(contextFile)
					if err != nil {
						return err
					}
					q.Contexts = contexts
				}
				r, err := dircuemap.Snapshot(cmd.Context(), args[0], q)
				if err != nil {
					return err
				}
				var b bytes.Buffer
				if err = json.NewEncoder(&b).Encode(r); err != nil {
					return err
				}
				snapshot = b.Bytes()
			} else {
				snapshot, err = readReconcileInput(args[0], "snapshot", reportdiff.MaxInputBytes)
				if err != nil {
					return err
				}
			}
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			result, err := dircuemap.Reconcile(snapshot, reports, dircuemap.ReconcileOptions{Bindings: parsed, Limits: limits})
			if err != nil {
				return err
			}
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			if opts.json {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
			}
			return writeReconcileMarkdown(cmd.OutOrStdout(), result)
		}}
	f := c.Flags()
	f.StringArrayVar(&attachments, "attach", nil, "Attach a CycloneDX or Syft JSON report as KIND=PATH (repeatable)")
	f.StringVar(&bindings, "bindings", "", "Read caller assertions from a JSON bindings array")
	f.StringVar(&contextFile, "context-file", "", "Read scoped generation contexts for a live source")
	f.StringVar(&selection, "selection-sha256", "", "Caller SHA-256 of the live selection scope")
	f.Int64Var(&sharedBytes, "git-shared-read-bytes", dircuemap.DefaultOptions().GitSharedReadBytes, "Maximum Git bytes shared with live observers (0 disables sharing)")
	f.IntVar(&targetLimits.Rows, "target-rows", 0, "Maximum live target entries (0 selects default)")
	f.Int64Var(&targetLimits.HashBytes, "target-hash-bytes", 0, "Total bytes for live target digests (0 selects default)")
	f.Int64Var(&targetLimits.InspectionBytes, "target-inspection-bytes", 0, "Total bytes for live target inspection (0 selects default)")
	f.IntVar(&targetLimits.InspectionFiles, "target-inspection-files", 0, "Maximum live artifacts inspected (0 selects default)")
	f.Int64Var(&targetLimits.FileBytes, "target-file-bytes", 0, "Maximum bytes read per live target (0 selects default)")
	f.IntVar(&targetLimits.OutputBytes, "target-output-bytes", 0, "Maximum encoded live target bytes (0 selects default)")
	f.IntVar(&limits.Components, "max-components", 0, "Maximum report components (0 selects default)")
	f.IntVar(&limits.Edges, "max-edges", 0, "Maximum graph edges (0 selects default)")
	f.IntVar(&limits.Visits, "max-visits", 0, "Maximum graph traversal visits (0 selects default)")
	f.IntVar(&limits.Rows, "max-rows", 0, "Maximum reconciliation rows (0 selects default)")
	f.IntVar(&limits.OutputBytes, "max-output-bytes", 0, "Maximum encoded result bytes (0 selects default)")
	c.SetUsageFunc(inventoryUsage)
	return c
}

type reportPath struct{ kind, path string }

func readReconcileAttachments(ctx context.Context, paths []reportPath) ([]dircuemap.ReportAttachment, error) {
	reports := make([]dircuemap.ReportAttachment, 0, len(paths))
	read := make(map[string]dircuemap.ReportAttachment, len(paths))
	remaining := dircuemap.MaxAttachmentsBytes
	for i, a := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if remaining == 0 {
			return nil, fmt.Errorf("attachment[%d] exceeds total byte limit", i)
		}
		report, present := read[a.path]
		if !present {
			data, err := readReconcileInput(a.path, fmt.Sprintf("attachment[%d]", i), min(dircuemap.MaxAttachmentBytes, remaining))
			if err != nil {
				return nil, err
			}
			report = dircuemap.ReportAttachment{Kind: a.kind, Data: data}
			read[a.path] = report
		} else if report.Kind != a.kind {
			return nil, fmt.Errorf("attachment[%d] sha256=%x: conflicting attachment kinds for the same file", i, sha256.Sum256(report.Data))
		}
		remaining -= len(report.Data)
		if remaining < 0 {
			return nil, fmt.Errorf("attachment[%d] exceeds total byte limit", i)
		}
		reports = append(reports, report)
	}
	return reports, nil
}

func readReconcileInput(path, label string, limit int) ([]byte, error) {
	f, err := openInputFile(path, label)
	if err != nil {
		return nil, fmt.Errorf("cannot open %s; a readable regular file is required", label)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a readable regular file", label)
	}
	if st.Size() > int64(limit) {
		return nil, fmt.Errorf("%s exceeds byte limit (%d bytes)", label, limit)
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("cannot read %s", label)
	}
	if len(data) > limit {
		return nil, fmt.Errorf("%s exceeds byte limit (%d bytes)", label, limit)
	}
	return data, nil
}
