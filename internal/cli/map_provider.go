package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/internal/coverageledger"
	"github.com/war-and-code/dircue/internal/providerjoin"
	"github.com/war-and-code/dircue/internal/sariflocate"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

func joinMapAttachments(cmd *cobra.Command, doc mapdoc.Document, specs, identities, coverages []string, callerAsserted bool, settings resolvedMapSettings) (mapdoc.Document, error) {
	if len(specs) == 0 && len(identities) == 0 && len(coverages) == 0 {
		return doc, nil
	}
	attachments, err := parseAttachments(specs)
	if err != nil {
		return mapdoc.Document{}, err
	}
	if err := applyAttachmentAssertions(cmd.Context(), attachments, identities, coverages); err != nil {
		return mapdoc.Document{}, err
	}
	input := providerInput(doc)
	input.Snapshot.CallerAsserted = callerAsserted
	result, err := providerjoin.Join(cmd.Context(), input, attachments, providerjoin.Options{MaxRecords: settings.AttachmentRecordLimit})
	if err != nil {
		return mapdoc.Document{}, err
	}
	doc.Nodes = append(doc.Nodes, result.Nodes...)
	doc.Edges = append(doc.Edges, result.Edges...)
	for _, run := range result.Ledger {
		doc.CoverageLedger = append(doc.CoverageLedger, mapdoc.CoverageLedgerEntry{
			Tool: run.Tool, ReportKind: run.ReportKind, Scope: run.Scope,
			Binding: string(run.Binding), Ran: run.Ran, CoveredFiles: run.CoveredFiles,
			State: run.State, Reason: run.Reason,
		})
	}
	doc.Coverage = mergeQuestionCoverage(doc.Coverage, result.Coverage)
	coverageledger.Reconcile(&doc)
	for _, diagnostic := range result.Diagnostics {
		if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "warning: provider %s: %s\n", terminalValue(diagnostic.Kind), terminalValue(diagnostic.Message)); err != nil {
			return mapdoc.Document{}, err
		}
	}
	return mapdoc.Normalize(doc)
}

func parseAttachments(specs []string) ([]providerjoin.Attachment, error) {
	out := make([]providerjoin.Attachment, 0, len(specs))
	for _, spec := range specs {
		kind, filename, ok := strings.Cut(spec, "=")
		kind, filename = strings.TrimSpace(kind), strings.TrimSpace(filename)
		if !ok || kind == "" || filename == "" {
			return nil, fmt.Errorf("--attach requires KIND=PATH; supported kinds: syft-json, cyclonedx-json, sarif, noir-json, bifrost-code-query-json")
		}
		if !slices.Contains([]string{"syft", "syft-json", "cyclonedx", "cyclonedx-json", "sarif", "noir", "noir-json", "bifrost", "bifrost-json", "bifrost-code-query-json"}, strings.ToLower(kind)) {
			return nil, fmt.Errorf("unsupported --attach kind %q; expected syft-json, cyclonedx-json, sarif, noir-json, or bifrost-code-query-json", kind)
		}
		out = append(out, providerjoin.Attachment{Kind: kind, Path: filename})
	}
	return out, nil
}

func providerInput(doc mapdoc.Document) providerjoin.Input {
	digestComplete := false
	for _, coverage := range doc.Coverage {
		if coverage.Question == mapdoc.QuestionSourceBinding && coverage.Scope == "." {
			digestComplete = coverage.Status == mapdoc.CoverageComplete
			break
		}
	}
	return providerjoin.Input{Snapshot: providerjoin.Snapshot{
		Mode: doc.Source.Mode, Tree: doc.Source.Tree, Commit: doc.Source.Commit, Digest: doc.Source.Digest, DigestComplete: digestComplete,
	}, Nodes: doc.Nodes, Edges: doc.Edges}
}

func mergeQuestionCoverage(base, extra []mapdoc.QuestionCoverage) []mapdoc.QuestionCoverage {
	byKey := make(map[string]mapdoc.QuestionCoverage, len(base)+len(extra))
	for _, q := range base {
		byKey[q.Question+"\x00"+q.Scope] = q
	}
	for _, q := range extra {
		byKey[q.Question+"\x00"+q.Scope] = q
	}
	out := make([]mapdoc.QuestionCoverage, 0, len(byKey))
	for _, q := range byKey {
		out = append(out, q)
	}
	return out
}

func newMapRouteCommand(opts *options) *cobra.Command {
	n := opts.displayName
	var descriptorPath string
	var expectedInputs []string
	cmd := &cobra.Command{
		Use:     "route <map.json>",
		Short:   "Create inert analyzer follow-up plans from a saved map",
		Long:    "Read a saved " + n + " map and emit deterministic, non-executable routing plans. Plans contain placeholders and declared prerequisites; " + n + " does not inspect PATH, download tools, or execute any plan.",
		Example: "  " + n + " map --json /checkout > map.json\n  " + n + " map route map.json --json",
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 {
				return fmt.Errorf("map route requires one saved map file; see: %s map route --help", n)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectMapSavedInputFlags(cmd, opts); err != nil {
				return err
			}
			if cmd.Flags().Changed("descriptor") {
				if descriptorPath == "" {
					return fmt.Errorf("--descriptor requires a path")
				}
				return runCustomUnitRoutes(cmd, args[0], descriptorPath, expectedInputs, opts.json)
			}
			if len(expectedInputs) > 0 {
				return fmt.Errorf("--expect-unit-input requires --descriptor")
			}
			doc, err := loadMapDocument(args[0], "map document", n)
			if err != nil {
				return err
			}
			plans := providerjoin.Route(providerInput(doc))
			if opts.json {
				return writeJSON(cmd.OutOrStdout(), plans)
			}
			for _, plan := range plans {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\t%s\n", plan.Tool, plan.Scope, plan.ReportKind, plan.Reason); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&descriptorPath, "descriptor", "", "Read caller-supplied unit routing descriptors from JSON")
	cmd.Flags().StringArrayVar(&expectedInputs, "expect-unit-input", nil, "Require saved unit input digest as UNIT_ID=SHA256 (repeatable)")
	setSavedReportHelp(cmd)
	return cmd
}

func newMapLocateCommand(opts *options) *cobra.Command {
	n := opts.displayName
	var sourceURI, digestSpec string
	var uriBases []string
	var summary bool
	cmd := &cobra.Command{
		Use:     "locate <map.json> <results.sarif>",
		Short:   "Annotate SARIF locations with map ownership",
		Long:    "Read a saved " + n + " map and SARIF 2.1.0 log, then add dircue.map ownership properties to result locations. The inputs are treated as data and are never executed. The annotated SARIF is written to stdout; --summary emits bounded resolution counts instead.",
		Example: "  " + n + " map locate map.json results.sarif > located.sarif\n  " + n + " map locate --summary map.json results.sarif\n  " + n + " map locate --source-uri /checkout map.json results.sarif",
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 2 {
				return fmt.Errorf("map locate requires a saved map and SARIF report; see: %s map locate --help", n)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectMapSavedInputFlags(cmd, opts); err != nil {
				return err
			}
			doc, err := loadMapDocument(args[0], "map document", n)
			if err != nil {
				return err
			}
			input, err := readRegularFileBounded(cmd.Context(), args[1], sariflocate.DefaultLimits().Bytes, "SARIF report")
			if err != nil {
				return err
			}
			digest, err := parseMapDigest(digestSpec)
			if err != nil {
				return err
			}
			bases, err := parseURIBases(uriBases)
			if err != nil {
				return err
			}
			annotated, result, err := sariflocate.Annotate(input, doc, sariflocate.Options{SourceURI: sourceURI, Digest: digest, URIBases: bases})
			if err != nil {
				return err
			}
			if summary {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			n, err := cmd.OutOrStdout().Write(annotated)
			if err != nil {
				return err
			}
			if n != len(annotated) {
				return io.ErrShortWrite
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&sourceURI, "source-uri", "", "Selected source root used only to relativize absolute SARIF URIs")
	cmd.Flags().StringArrayVar(&uriBases, "uri-base", nil, "Define a uriBaseId the report uses but does not declare, as NAME=URI; use NAME=. for the map root (repeatable)")
	cmd.Flags().StringVar(&digestSpec, "source-digest", "", "Directory snapshot identity as ALGORITHM:SCOPE:VALUE")
	cmd.Flags().BoolVar(&summary, "summary", false, "Emit JSON resolution and per-node counts instead of annotated SARIF")
	setSavedReportHelp(cmd)
	return cmd
}

func rejectMapSavedInputFlags(cmd *cobra.Command, _ *options) error {
	for _, flag := range analysisFlagNames {
		if cmd.Flags().Changed(flag) {
			return fmt.Errorf("--%s does not apply to saved map input", flag)
		}
	}
	return cmd.Context().Err()
}

func readRegularFileBounded(ctx context.Context, filename string, limit int, role string) ([]byte, error) {
	file, err := openInputFile(filename, role)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", role, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a readable regular file", role)
	}
	if info.Size() > int64(limit) {
		return nil, fmt.Errorf("%s exceeds %d-byte limit", role, limit)
	}
	var data []byte
	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(data) > limit {
			return nil, fmt.Errorf("%s exceeds %d-byte limit", role, limit)
		}
		n, readErr := file.Read(buf[:min(len(buf), limit+1-len(data))])
		data = append(data, buf[:n]...)
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, readErr
		}
	}
	if len(data) > limit {
		return nil, fmt.Errorf("%s exceeds %d-byte limit", role, limit)
	}
	return data, nil
}

func parseMapDigest(spec string) (*mapdoc.Digest, error) {
	if spec == "" {
		return nil, nil
	}
	parts := strings.SplitN(spec, ":", 3)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, fmt.Errorf("--source-digest requires ALGORITHM:SCOPE:VALUE")
	}
	return &mapdoc.Digest{Algorithm: parts[0], Scope: parts[1], Value: parts[2]}, nil
}

// parseURIBases reads repeated --uri-base NAME=URI values.
func parseURIBases(values []string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(values))
	for _, value := range values {
		name, uri, ok := strings.Cut(value, "=")
		name = strings.Trim(name, "%")
		if !ok || name == "" || uri == "" {
			return nil, fmt.Errorf("--uri-base must be NAME=URI, for example SRCROOT=.; got %q", value)
		}
		out[name] = uri
	}
	return out, nil
}

// applyAttachmentAssertions matches caller assertions to the exact report bytes.
func applyAttachmentAssertions(ctx context.Context, attachments []providerjoin.Attachment, identities, coverages []string) error {
	type assertion struct {
		tree        string
		scope       string
		status      string
		members     []string
		hasCoverage bool
		used        bool
	}
	entries := map[string]*assertion{}
	for _, item := range identities {
		hash, tree, ok := strings.Cut(item, "=")
		hash = strings.ToLower(hash)
		tree = strings.ToLower(tree)
		if !ok || !validHexID(hash, 64) || !(validHexID(tree, 40) || validHexID(tree, 64)) {
			return fmt.Errorf("--attach-identity requires SHA256=GIT_TREE with full hexadecimal IDs")
		}
		if entries[hash] != nil {
			return fmt.Errorf("duplicate --attach-identity report hash")
		}
		entries[hash] = &assertion{tree: tree}
	}
	for _, item := range coverages {
		if len(item) > 65536 {
			return fmt.Errorf("coverage assertion exceeds 64 KiB")
		}
		hash, raw, ok := strings.Cut(item, "=")
		hash = strings.ToLower(hash)
		a := entries[hash]
		if !ok || !validHexID(hash, 64) || a == nil {
			return fmt.Errorf("--attach-coverage requires an associated --attach-identity")
		}
		if a.hasCoverage {
			return fmt.Errorf("duplicate --attach-coverage report hash")
		}
		var value struct {
			Scope   string   `json:"scope"`
			Status  string   `json:"status"`
			Members []string `json:"members"`
		}
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&value); err != nil {
			return fmt.Errorf("invalid --attach-coverage JSON")
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			return fmt.Errorf("invalid --attach-coverage JSON")
		}
		if (value.Scope != "runtime" && value.Scope != "all") || value.Status != "complete" || len(value.Members) == 0 || len(value.Members) > 1024 {
			return fmt.Errorf("--attach-coverage requires scope runtime or all, status complete, and nonempty members")
		}
		seen := map[string]bool{}
		for _, member := range value.Members {
			if member == "" || len(member) > 1024 || seen[member] {
				return fmt.Errorf("invalid or duplicate coverage member")
			}
			seen[member] = true
		}
		a.scope, a.status, a.members, a.hasCoverage = value.Scope, value.Status, value.Members, true
	}
	if len(entries) == 0 {
		return nil
	}
	for i := range attachments {
		kind := strings.ToLower(attachments[i].Kind)
		if kind != "syft" && kind != "syft-json" && kind != "cyclonedx" && kind != "cyclonedx-json" {
			continue
		}
		data, err := readRegularFileBounded(ctx, attachments[i].Path, 32<<20, "attachment")
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		hash := hex.EncodeToString(sum[:])
		a := entries[hash]
		if a == nil {
			continue
		}
		if a.used {
			return fmt.Errorf("report hash identifies multiple attachments")
		}
		a.used = true
		attachments[i].ReportSHA256, attachments[i].SourceTree = hash, a.tree
		attachments[i].PackageScope, attachments[i].CoverageStatus, attachments[i].CoveredMemberIDs = a.scope, a.status, a.members
	}
	for _, a := range entries {
		if !a.used {
			return fmt.Errorf("--attach-identity does not match a Syft or CycloneDX attachment")
		}
	}
	return nil
}
func validHexID(s string, n int) bool {
	if len(s) != n {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
