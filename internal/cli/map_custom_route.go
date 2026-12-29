package cli

import (
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/v2/internal/customroute"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func runCustomUnitRoutes(cmd *cobra.Command, reportPath, descriptorPath string, expectedSpecs []string, jsonOutput bool) error {
	data, err := readRegularFileBounded(cmd.Context(), descriptorPath, customroute.MaxBytes, "descriptor")
	if err != nil {
		return err
	}
	desc, err := customroute.Parse(data)
	if err != nil {
		return err
	}
	report, err := readRegularFileBounded(cmd.Context(), reportPath, maxMapComparisonBytes, "map document")
	if err != nil {
		return err
	}
	doc, err := mapdoc.UnmarshalStrict(report)
	if err != nil {
		return err
	}
	if doc.Kind != "map" {
		return fmt.Errorf("input is not a map document")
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
		i := strings.LastIndexByte(value, '=')
		if i < 0 {
			return fmt.Errorf("--expect-unit-input requires a unique known UNIT_ID and full lowercase SHA256")
		}
		id, digest := value[:i], value[i+1:]
		if !known[id] || expected[id] != "" || len(digest) != 64 || digest != strings.ToLower(digest) {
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
	return writeCustomUnitRoutes(cmd.OutOrStdout(), result)
}

func writeCustomUnitRoutes(out io.Writer, result customroute.Result) error {
	for _, p := range result.Proposals {
		if _, err := fmt.Fprintf(out, "%s\t%s\t%s\t%s\n", terminalValue(p.DescriptorID), terminalValue(p.UnitID), p.State, terminalValue(p.UnitRoot)); err != nil {
			return err
		}
	}
	if slices.Contains(result.Reasons, "non_applicable_pairs_omitted") {
		if _, err := fmt.Fprintln(out, "Non-applicable descriptor and unit pairs omitted to fit the proposal limit."); err != nil {
			return err
		}
	}
	if len(result.Proposals) == 0 {
		_, err := fmt.Fprintln(out, "No unit proposals; inspect --json for reasons.")
		return err
	}
	return nil
}
