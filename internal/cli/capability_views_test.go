package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v5"
	"github.com/war-and-code/dircue/v2/internal/capabilities"
	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/schema"
)

func TestCapabilityDefaultDescriptorBytesRemainUnchanged(t *testing.T) {
	expected, err := json.Marshal(capabilities.Dircue(Version))
	if err != nil {
		t.Fatal(err)
	}
	out, stderr, err := invoke("capabilities", "--json")
	if err != nil || stderr != "" || out != string(expected)+"\n" {
		t.Fatalf("default descriptor changed: %s %s %v", out, stderr, err)
	}
}

func TestCLIContractDerivesActualCommandsFlagsAndDefaultValues(t *testing.T) {
	out, stderr, err := invoke("capabilities", "--cli", "--json")
	if err != nil || stderr != "" {
		t.Fatalf("%s %v", stderr, err)
	}
	var contract cliContract
	if err := json.Unmarshal([]byte(out), &contract); err != nil {
		t.Fatal(err)
	}
	if len(contract.Commands) != 39 || contract.Kind != "dircue-cli-capabilities" {
		t.Fatalf("commands=%d kind=%s", len(contract.Commands), contract.Kind)
	}
	flagLine := regexp.MustCompile(`(?m)^\s+(?:-[A-Za-z0-9],\s+)?--([a-z0-9-]+)(?:\s|$)`)
	commands := make(map[string]cliCommandContract, len(contract.Commands))
	for _, command := range contract.Commands {
		commands[strings.Join(command.Path, " ")] = command
		help, stderr, err := invoke(append(append([]string{}, command.Path[1:]...), "--help")...)
		if err != nil || stderr != "" {
			t.Fatalf("%v: %s %v", command.Path, stderr, err)
		}
		if !strings.Contains(help, command.Usage) {
			t.Errorf("usage missing from help: %s", command.Usage)
		}
		seen := map[string]bool{}
		for _, flag := range command.Flags {
			if seen[flag.Name] || !strings.Contains(help, "--"+flag.Name) {
				t.Errorf("%v: duplicate or undocumented flag %s", command.Path, flag.Name)
			}
			seen[flag.Name] = true
			if flag.Name == "json" && flag.Default != "false" {
				t.Errorf("default reflects invocation value: %+v", flag)
			}
		}
		for _, match := range flagLine.FindAllStringSubmatch(help, -1) {
			if !seen[match[1]] {
				t.Errorf("%v: help advertises --%s but the CLI catalog omits it", command.Path, match[1])
			}
		}
		if len(command.Path) == 2 && command.Path[1] == "plan" && (seen["source"] || !seen["module"] || !seen["json"]) {
			t.Fatalf("plan flag scope: %+v", command)
		}
	}
	for _, output := range contract.OutputContracts {
		if output.ID == "languages-file" && (output.Schema != "" || output.SchemaScope != "unavailable") {
			t.Fatal("single-file falsely mapped to directory schema")
		}
	}
	snapshotRestrictions := strings.Join(commands["dircue snapshot"].Restrictions, " ")
	for _, want := range []string{"--cache", "outside the source", "DIRCUE_CACHE_DIR", "--cpu-limit", "--memory-limit", "cooperative"} {
		if !strings.Contains(snapshotRestrictions, want) {
			t.Errorf("snapshot restrictions omit %q: %q", want, snapshotRestrictions)
		}
	}
	mapRestrictions := strings.Join(commands["dircue map"].Restrictions, " ")
	if !strings.Contains(mapRestrictions, "bifrost-code-query-json") {
		t.Fatalf("map attachment contract omits a supported provider: %q", mapRestrictions)
	}
	if !strings.Contains(mapRestrictions, "--resolution-units cannot be used with --forest") {
		t.Fatal("missing forest restriction")
	}
	for _, extra := range [][]string{{"--resolution-units"}, {"--namespace", "maven:example"}, {"--attach", "syft-json=absent.json"}, {"--attach-binding", "caller-asserted"}} {
		if _, _, err := invoke(append([]string{"map", "--forest"}, extra...)...); err == nil {
			t.Fatalf("accepted %v in forest mode", extra)
		}
	}
	reconcile := commands["dircue reconcile"]
	reconcileFound := strings.Contains(strings.Join(reconcile.Restrictions, " "), "--bindings") && len(reconcile.OutputContracts) == 1 && reconcile.OutputContracts[0] == "reconciliation"
	var bindingsFound bool
	for _, resource := range contract.SchemaResources {
		if resource.Name == "report-bindings" && resource.Scope == "input document" {
			bindingsFound = true
		}
	}
	if !reconcileFound || !bindingsFound {
		t.Fatal("reconciliation command or bindings schema missing from CLI contract")
	}
	for _, resource := range contract.SchemaResources {
		if resource.Name == "hotspots" && (resource.Scope != "profile component" || resource.Pointer != "/structure/hotspots") {
			t.Fatal("component schema mislabeled")
		}
	}
	again, _, err := invoke("--json", "capabilities", "--cli")
	if err != nil || again != out {
		t.Fatal("CLI metadata depends on invocation order or mutable values")
	}
}

func TestCLIContractDisclosesIgnoredHelpFlagsAndPlainTextOutput(t *testing.T) {
	helpText, stderr, err := invoke("help", "--json", "plan")
	if err != nil || stderr != "" || json.Valid([]byte(helpText)) || !strings.Contains(helpText, "Usage:") {
		t.Fatalf("help --json behavior: stdout=%q stderr=%q err=%v", helpText, stderr, err)
	}

	out, stderr, err := invoke("capabilities", "--cli", "--json")
	if err != nil || stderr != "" {
		t.Fatalf("CLI catalog: %s %v", stderr, err)
	}
	var contract cliContract
	if err := json.Unmarshal([]byte(out), &contract); err != nil {
		t.Fatal(err)
	}
	var help *cliCommandContract
	for i := range contract.Commands {
		if strings.Join(contract.Commands[i].Path, " ") == "dircue help" {
			help = &contract.Commands[i]
			break
		}
	}
	if help == nil {
		t.Fatal("CLI catalog omits the help command")
	}
	if !strings.Contains(strings.Join(help.Restrictions, " "), "Help always emits plain text") ||
		!strings.Contains(strings.Join(help.Restrictions, " "), "capabilities --cli --json") {
		t.Fatalf("help output restriction is incomplete: %+v", help.Restrictions)
	}
	sawJSON := false
	for _, flag := range help.Flags {
		if !flag.Inherited {
			continue
		}
		if !strings.Contains(flag.Description, "Ignored by help") {
			t.Errorf("inherited help flag --%s is not marked ignored: %q", flag.Name, flag.Description)
		}
		if flag.Name == "json" {
			sawJSON = true
			if flag.Type != "bool" || !strings.Contains(flag.Description, "help always emits plain text") || !strings.Contains(flag.Description, "capabilities --guide --json") {
				t.Errorf("help --json contract is inaccurate: %+v", flag)
			}
		}
	}
	if !sawJSON {
		t.Fatal("help command lost its compatibility --json flag")
	}
}

func TestExplicitCapabilityViewsRejectConflictsAndPropagateWriters(t *testing.T) {
	for _, args := range [][]string{
		{"capabilities", "--cli", "--guide"}, {"capabilities", "--guide", "--schema", "profile"},
		{"capabilities", "--cli=false"}, {"capabilities", "--guide=false"},
		{"capabilities", "--schema", ""}, {"capabilities", "--schema", "../../secret"},
		{"capabilities", "--cli", "--workers", "2"},
	} {
		out, stderr, err := invoke(args...)
		if err == nil || out != "" || stderr != "" {
			t.Fatalf("invalid view %v: %q %q %v", args, out, stderr, err)
		}
	}
	for _, args := range [][]string{
		{"capabilities", "--cli"}, {"capabilities", "--cli", "--json"},
		{"capabilities", "--guide"}, {"capabilities", "--guide", "--json"},
		{"capabilities", "--schema", "profile"},
	} {
		var stderr bytes.Buffer
		if err := Execute(t.Context(), args, ergonomicFailWriter{}, &stderr); err == nil {
			t.Fatalf("writer failure lost: %v", args)
		}
	}
	var stderr bytes.Buffer
	if err := Execute(t.Context(), []string{"capabilities", "--schema", "profile"}, capabilityShortWriter{}, &stderr); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("short write: %v", err)
	}
}

type capabilityShortWriter struct{}

func (capabilityShortWriter) Write([]byte) (int, error) { return 0, nil }

func TestCapabilityJSONViewsConformToTheirOfflineSchemas(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"cli-capabilities", []string{"capabilities", "--cli", "--json"}},
		{"guide", []string{"capabilities", "--guide", "--json"}},
	} {
		raw, err := schema.Export(tc.name)
		if err != nil {
			t.Fatal(err)
		}
		compiler := jsonschema.NewCompiler()
		compiler.LoadURL = func(url string) (io.ReadCloser, error) { return nil, fmt.Errorf("unexpected schema IO: %s", url) }
		if err := compiler.AddResource("https://test.invalid/schema.json", bytes.NewReader(raw)); err != nil {
			t.Fatal(err)
		}
		compiled, err := compiler.Compile("https://test.invalid/schema.json")
		if err != nil {
			t.Fatal(err)
		}
		out, stderr, err := invoke(tc.args...)
		if err != nil || stderr != "" {
			t.Fatalf("%s %v", stderr, err)
		}
		var value any
		if err := json.Unmarshal([]byte(out), &value); err != nil {
			t.Fatal(err)
		}
		if err := compiled.Validate(value); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
}

func TestGuideTextAndJSONShareSafeExamples(t *testing.T) {
	out, stderr, err := invoke("capabilities", "--guide", "--json")
	if err != nil || stderr != "" {
		t.Fatalf("%s %v", stderr, err)
	}
	var guide cliGuide
	if err := json.Unmarshal([]byte(out), &guide); err != nil {
		t.Fatal(err)
	}
	plain, _, err := invoke("capabilities", "--guide")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plain, "dircue snapshot --source git") || !strings.Contains(plain, "dircue capabilities --schema snapshot") {
		t.Fatal("missing snapshot guidance")
	}
	for _, section := range guide.Sections {
		if !strings.Contains(plain, section.Guidance) {
			t.Fatalf("guide drift: %s", section.Title)
		}
		for _, argv := range section.Examples {
			if !strings.Contains(plain, strings.Join(argv, " ")) {
				t.Fatalf("missing example: %v", argv)
			}
		}
	}
	if !strings.Contains(plain, "inert argv") || !strings.Contains(plain, "not a sandbox") || !strings.Contains(plain, "no bundled schema") {
		t.Fatalf("missing boundaries: %s", plain)
	}
}

// TestGuideListsMapLocate verifies that dircue map locate appears in both
// --cli and --guide output, satisfying issue #82 acceptance.
func TestGuideListsMapLocate(t *testing.T) {
	cli, _, err := invoke("capabilities", "--cli")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cli, "dircue map locate") {
		t.Fatalf("map locate missing from --cli output")
	}

	guide, _, err := invoke("capabilities", "--guide")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(guide, "map locate") {
		t.Fatalf("map locate missing from --guide output")
	}
	// Verify the guide mentions SARIF specifically for locate context.
	if !strings.Contains(guide, "SARIF") {
		t.Fatalf("guide does not mention SARIF in locate section")
	}
}

func TestGuideIncludesUnitRoutingFlags(t *testing.T) {
	out, _, err := invoke("capabilities", "--guide", "--json")
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--descriptor", "--expect-unit-input", "--resolution-units"} {
		if !strings.Contains(out, flag) {
			t.Errorf("guide lacks %s", flag)
		}
	}
}

func TestCapabilitiesFormatsVersionMatchesObserver(t *testing.T) {
	var capabilityOutput, capabilityErr bytes.Buffer
	if err := Execute(context.Background(), []string{"capabilities", "--json"}, &capabilityOutput, &capabilityErr); err != nil {
		t.Fatal(err)
	}
	var descriptor capabilities.Descriptor
	if err := json.Unmarshal(capabilityOutput.Bytes(), &descriptor); err != nil {
		t.Fatal(err)
	}
	var observedOutput, observedErr bytes.Buffer
	if err := Execute(context.Background(), []string{"analyze", "formats", "--json", t.TempDir()}, &observedOutput, &observedErr); err != nil {
		t.Fatal(err)
	}
	var report profile.Report
	if err := json.Unmarshal(observedOutput.Bytes(), &report); err != nil || report.Formats == nil {
		t.Fatalf("invalid formats report: %v", err)
	}
	for _, module := range descriptor.Modules {
		if module.ID == "formats" {
			if module.ProviderVersion != report.Formats.ProviderVersion {
				t.Fatalf("advertised %s; observed %s", module.ProviderVersion, report.Formats.ProviderVersion)
			}
			return
		}
	}
	t.Fatal("formats capability missing")
}
