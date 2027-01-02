package cli

import (
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/dependencydelta"
	"github.com/war-and-code/dircue/v2/internal/reportdiff"
)

const ancestorNote = "Files above the scan root were not inspected. Configuration inherited from there is not visible here."

func ancestorsUninspected(id dircuemap.SnapshotIdentity) bool {
	return id.Selection != nil && id.Selection.AncestorInputsUninspected
}

// Keep untrusted paths and values inside a single inline code span.
func evidenceLabel(s string) string {
	return "`" + strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		if r == '`' {
			return '‵'
		}
		return r
	}, s) + "`"
}
func declarationLabel(d dependencydelta.Declaration) string {
	fields := []string{d.Key}
	for _, pair := range [][2]string{{"version", d.Version}, {"scope", d.Scope}, {"optional", d.Optional}, {"type", d.Type}, {"classifier", d.Classifier}, {"condition", d.Condition}} {
		if pair[1] != "" {
			fields = append(fields, pair[0]+"="+pair[1])
		}
	}
	return evidenceLabel(d.Manifest) + " " + evidenceLabel(strings.Join(fields, " "))
}
func writeSnapshotMarkdown(w io.Writer, r *dircuemap.SnapshotComparison) error {
	var b strings.Builder
	b.WriteString("## Snapshot comparison\n\n")
	identity := func(label string, id dircuemap.SnapshotIdentity) {
		fmt.Fprintf(&b, "%s %s · %s", label, evidenceLabel(id.SHA256), id.Mode)
		if id.Commit != "" {
			fmt.Fprintf(&b, " · commit %s", evidenceLabel(id.Commit))
		}
		if id.Tree != "" {
			fmt.Fprintf(&b, " · tree %s", evidenceLabel(id.Tree))
		}
		if id.Digest != nil {
			fmt.Fprintf(&b, " · %s %s", evidenceLabel(id.Digest.Scope), evidenceLabel(id.Digest.Value))
		}
		if id.Selection != nil && id.Selection.ScopeSHA256 != "" {
			fmt.Fprintf(&b, " · selection %s", evidenceLabel(id.Selection.ScopeSHA256))
		}
		if n := id.DeclarationCoverage.OmittedFiles; n > 0 {
			fmt.Fprintf(&b, " · %d declaration files omitted", n)
		}
		if id.TargetCoverage != nil {
			fmt.Fprintf(&b, " · %d targets retained, %d omitted", id.TargetCoverage.Retained, id.TargetCoverage.Omitted)
		}
		b.WriteString("  \n")
	}
	identity("Base", r.Base)
	identity("Head", r.Head)
	b.WriteString("\nLocal observations do not establish transitive equivalence. Context digests are caller assertions.\n")
	if ancestorsUninspected(r.Base) || ancestorsUninspected(r.Head) {
		b.WriteString(ancestorNote + "\n")
	}
	section := func(title string, c dircuemap.ComparisonCoverage) {
		fmt.Fprintf(&b, "\n### %s\n\n%s · %s", title, c.Coverage, c.Compatibility)
		if len(c.Reasons) > 0 {
			fmt.Fprintf(&b, " · %s", evidenceLabel(strings.Join(c.Reasons, ", ")))
		}
		if c.Omitted > 0 {
			fmt.Fprintf(&b, " · %d omitted", c.Omitted)
		}
		b.WriteString("\n\n")
	}
	section("Resolution units", r.ResolutionUnits.ComparisonCoverage)
	for _, u := range r.ResolutionUnits.Units {
		d := u.DependencyDelta
		fmt.Fprintf(&b, "- %s %s · declarations %s", u.Status, evidenceLabel(u.ID), d.Coverage)
		if u.Reason != "" {
			fmt.Fprintf(&b, " · %s", evidenceLabel(u.Reason))
		}
		if len(d.Reasons) > 0 {
			fmt.Fprintf(&b, " · %s", evidenceLabel(strings.Join(d.Reasons, ", ")))
		}
		b.WriteByte('\n')
		if u.OmittedInputs != 0 {
			fmt.Fprintf(&b, "  - %d input changes omitted\n", u.OmittedInputs)
		}
		for _, v := range u.Inputs {
			fmt.Fprintf(&b, "  - Input %s %s%s\n", v.Status, evidenceLabel(v.Path), v.ByteLabel())
		}
		for _, v := range d.Added {
			fmt.Fprintf(&b, "  - Added %s\n", declarationLabel(v))
		}
		for _, v := range d.Removed {
			fmt.Fprintf(&b, "  - Removed %s\n", declarationLabel(v))
		}
		for _, v := range d.Changed {
			fmt.Fprintf(&b, "  - Changed %s → %s\n", declarationLabel(v.BaseValue), declarationLabel(v.HeadValue))
		}
		for _, v := range d.StructuralChanges {
			fmt.Fprintf(&b, "  - Structural %s", evidenceLabel(v.Code))
			if v.Path != "" {
				fmt.Fprintf(&b, " %s", evidenceLabel(v.Path))
			}
			b.WriteByte('\n')
		}
	}
	section("Targets", r.Targets.ComparisonCoverage)
	fmt.Fprintf(&b, "Byte identity %s · inspection %s\n\n", r.Targets.IdentityCoverage, r.Targets.InspectionCoverage)
	for _, v := range r.Targets.Entries {
		e := v.Head
		if e == nil {
			e = v.Base
		}
		fmt.Fprintf(&b, "- %s %s %s · metadata %s", v.Status, e.Kind, evidenceLabel(v.Path), v.MetadataStatus)
		if v.ParentArchive != "" {
			fmt.Fprintf(&b, " · parent %s", evidenceLabel(v.ParentArchive))
		}
		if v.ContextCoverage != "" {
			fmt.Fprintf(&b, " · build context %s", v.ContextCoverage)
		}
		if v.Reason != "" {
			fmt.Fprintf(&b, " · %s", evidenceLabel(v.Reason))
		}
		b.WriteByte('\n')
	}
	section("Unassigned manifests", r.Unassigned.ComparisonCoverage)
	for _, v := range r.Unassigned.Entries {
		fmt.Fprintf(&b, "- %s %s · bytes %s", v.Status, evidenceLabel(v.Path), v.ObservedBytes)
		if v.Reason != "" {
			fmt.Fprintf(&b, " · %s", evidenceLabel(v.Reason))
		}
		b.WriteByte('\n')
	}
	section("Generation contexts", r.Contexts.ComparisonCoverage)
	for _, v := range r.Contexts.Entries {
		fmt.Fprintf(&b, "- %s %s %s %s", v.Status, v.Kind, evidenceLabel(v.ID), evidenceLabel(v.Scope))
		if v.Reason != "" {
			fmt.Fprintf(&b, " · %s", evidenceLabel(v.Reason))
		}
		b.WriteByte('\n')
	}
	if b.Len() > reportdiff.MaxOutputBytes {
		return reportdiff.ErrLimit
	}
	_, err := io.WriteString(w, b.String())
	return err
}
