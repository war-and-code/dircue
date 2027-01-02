package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func writeReconcileMarkdown(w io.Writer, r *dircuemap.Reconciliation) error {
	var b strings.Builder
	fields := func(values [][2]string) {
		for _, field := range values {
			if field[1] != "" {
				fmt.Fprintf(&b, " · %s %s", field[0], evidenceLabel(field[1]))
			}
		}
	}
	fmt.Fprintf(&b, "## Reconciliation\n\nSnapshot: %s  \nCoverage: %s", evidenceLabel(r.Snapshot.SHA256), evidenceLabel(r.Coverage))
	if len(r.Reasons) > 0 {
		fmt.Fprintf(&b, " · %s", evidenceLabel(strings.Join(r.Reasons, ", ")))
	}
	fmt.Fprintf(&b, " · %d omitted rows\n\nCaller bindings are assertions; they do not authenticate report producers or establish complete coverage.\n", r.OmittedRows)
	if ancestorsUninspected(r.Snapshot) {
		b.WriteString("\n" + ancestorNote + "\n")
	}
	s := r.Summary
	fmt.Fprintf(&b, "\n### Summary\n\n%d components · %d unattributed · %d unique matches · %d missing · %d conflicts · %d indeterminate · %d disagreements\n", s.ComponentCount, s.Unattributed, s.UniqueMatches, s.Missing, s.Conflicts, s.Indeterminate, s.Disagreements)
	for _, report := range r.Reports {
		fmt.Fprintf(&b, "\n### Report %s\n\n%s · coverage %s · shape %s · %d components · %d unattributed\n\nInventory: %s · graph: %s · attribution: %s · graph present: %t · occurrences present: %t\n", evidenceLabel(report.SHA256), evidenceLabel(report.Kind), evidenceLabel(report.Coverage), evidenceLabel(report.Shape), report.ComponentCount, report.Unattributed, evidenceLabel(report.InventoryCoverage), evidenceLabel(report.GraphCoverage), evidenceLabel(report.AttributionCoverage), report.HasDependenciesGraph, report.HasOccurrences)
		fmt.Fprintf(&b, "\nSource: %s · copies: %d · %d omitted rows · %d omitted components · %d omitted edges · %d omitted traversals\n", evidenceLabel(report.SourceStatus), report.Copies, report.OmittedRows, report.OmittedComponents, report.OmittedEdges, report.OmittedTraversals)
		if report.SpecVersion != "" {
			fmt.Fprintf(&b, "\nReport specification %s", evidenceLabel(report.SpecVersion))
			fields([][2]string{{"generator", report.Generator}, {"version", report.GeneratorVersion}, {"composition aggregates", strings.Join(report.CompositionAggregates, ", ")}})
			b.WriteByte('\n')
		}
		if len(report.Reasons) > 0 {
			fmt.Fprintf(&b, "\nReasons: %s\n", evidenceLabel(strings.Join(report.Reasons, ", ")))
		}
		for _, binding := range report.Bindings {
			fmt.Fprintf(&b, "\n- Binding %s: source %s, context %s, root %s", evidenceLabel(binding.ID), evidenceLabel(binding.SourceStatus), evidenceLabel(binding.ContextStatus), evidenceLabel(binding.RootStatus))
			a := binding.Assertion
			fields([][2]string{
				{"unit", a.UnitID}, {"member", a.MemberID}, {"target", a.TargetID},
				{"scope", a.Scope}, {"framework", a.Framework}, {"runtime", a.Runtime},
				{"asserted coverage", a.Coverage}, {"snapshot assertion", a.SnapshotSHA256}, {"tree assertion", a.SourceTree},
				{"context assertion", a.ContextSHA256}, {"saved context", binding.SavedContextSHA256}, {"root reference", a.RootRefSHA256},
			})
		}
		if len(report.Bindings) > 0 {
			b.WriteString("\n")
		}
		for _, row := range report.Comparisons {
			fmt.Fprintf(&b, "\n- %s · %s · member %s · scope %s: %s (presence %s, attribution %s, direct edge %s)", evidenceLabel(row.RuleSet), evidenceLabel(row.Coordinate), evidenceLabel(row.MemberID), evidenceLabel(row.Scope), evidenceLabel(row.Status), evidenceLabel(row.Presence), evidenceLabel(row.Attribution), evidenceLabel(row.DirectEdge))
			fields([][2]string{
				{"unit", row.UnitID}, {"target", row.TargetID}, {"framework", row.Framework},
				{"runtime", row.Runtime}, {"binding", row.BindingID}, {"declared version", row.DeclaredVersion},
				{"observed version", row.ObservedVersion}, {"version source", row.VersionSource}, {"declared scope", row.DeclaredScope},
			})
			if len(row.ObservedFrameworks) > 0 {
				fmt.Fprintf(&b, " · observed frameworks %s", evidenceLabel(strings.Join(row.ObservedFrameworks, ", ")))
			}
			if len(row.ObservedRuntimes) > 0 {
				fmt.Fprintf(&b, " · observed runtimes %s", evidenceLabel(strings.Join(row.ObservedRuntimes, ", ")))
			}
			if row.Reason != "" {
				fmt.Fprintf(&b, " · %s", evidenceLabel(row.Reason))
			}
		}
		if len(report.Comparisons) > 0 {
			b.WriteString("\n")
		}
	}
	if b.Len() > r.Limits.OutputBytes {
		return fmt.Errorf("reconciliation Markdown exceeds output byte limit")
	}
	_, err := io.WriteString(w, b.String())
	return err
}
