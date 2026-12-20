package cli

import (
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/internal/customroute"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

func runCustomUnitRoutes(cmd *cobra.Command, reportPath, descriptorPath string, expectedSpecs []string, jsonOutput bool) error {
	report, err := readRegularFileBounded(cmd.Context(), reportPath, maxMapComparisonBytes, "map document")
	if err != nil {
		return err
	}
	if err := customroute.ValidateJSON(report); err != nil {
		return fmt.Errorf("invalid map JSON: %w", err)
	}
	doc, err := mapdoc.UnmarshalStrict(report)
	if err != nil {
		return fmt.Errorf("invalid map document: %w", err)
	}
	if doc.Kind != "map" {
		return fmt.Errorf("input is not a map document")
	}
	data, err := readRegularFileBounded(cmd.Context(), descriptorPath, customroute.MaxBytes, "descriptor")
	if err != nil {
		return err
	}
	desc, err := customroute.Parse(data)
	if err != nil {
		return err
	}
	if doc.ResolutionUnits != nil && len(doc.ResolutionUnits.Units) > customroute.MaxProposals/len(desc.Descriptors) {
		return fmt.Errorf("unit routing proposals exceed %d limit", customroute.MaxProposals)
	}
	if len(expectedSpecs) > customroute.MaxProposals {
		return fmt.Errorf("--expect-unit-input exceeds %d limit", customroute.MaxProposals)
	}
	expected := map[string]string{}
	known := map[string]bool{}
	if doc.ResolutionUnits != nil {
		for _, u := range doc.ResolutionUnits.Units {
			known[u.ID] = true
		}
	}
	for _, value := range expectedSpecs {
		id, digest, ok := strings.Cut(value, "=")
		if !ok || !known[id] || expected[id] != "" || len(digest) != 64 || digest != strings.ToLower(digest) {
			return fmt.Errorf("--expect-unit-input requires a unique known UNIT_ID and full lowercase SHA256")
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return fmt.Errorf("--expect-unit-input requires a full lowercase SHA256")
		}
		expected[id] = digest
	}
	result, err := customroute.Build(doc, report, data, desc, expected)
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeJSON(cmd.OutOrStdout(), result)
	}
	for _, p := range result.Proposals {
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\t%s\n", terminalValue(p.DescriptorID), terminalValue(p.UnitID), p.State, terminalValue(p.UnitRoot)); err != nil {
			return err
		}
	}
	if len(result.Proposals) == 0 {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), "No unit proposals; inspect --json for reasons.")
		return err
	}
	return nil
}
