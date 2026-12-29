package capabilities_test

import (
	"reflect"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/assessment"
	"github.com/war-and-code/dircue/v2/internal/availability"
	"github.com/war-and-code/dircue/v2/internal/capabilities"
	"github.com/war-and-code/dircue/v2/internal/codemetrics"
	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/discovery"
	"github.com/war-and-code/dircue/v2/internal/environments"
	"github.com/war-and-code/dircue/v2/internal/focus"
	"github.com/war-and-code/dircue/v2/internal/formats"
	"github.com/war-and-code/dircue/v2/internal/lockfiles"
)

func TestDircueDescriptorIsSmallDeterministicRegistry(t *testing.T) {
	a, b := capabilities.Dircue("0.8.0-test"), capabilities.Dircue("0.8.0-test")
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatal("descriptor changed between calls")
	}
	if len(a.Modules) != 10 {
		t.Fatalf("unexpected planner registry size: %d", len(a.Modules))
	}
	for _, m := range a.Modules {
		if m.Command.ArgvPrefix[0] != "dircue" || m.Command.ArgvPrefix[1] != "analyze" {
			t.Fatalf("non-dircue command: %+v", m)
		}
	}
}

func TestDescriptorRejectsDuplicateOrUnsortedModules(t *testing.T) {
	d := capabilities.Dircue("test")
	d.Modules[1].ID = d.Modules[0].ID
	if d.Validate() == nil {
		t.Fatal("accepted duplicate capability")
	}
}

func TestDescriptorRejectsQuestionCollisionAndUnsafeArgv(t *testing.T) {
	d := capabilities.Dircue("test")
	d.Modules[1].Question = d.Modules[0].Question
	if d.Validate() == nil {
		t.Fatal("accepted ambiguous question")
	}
	d = capabilities.Dircue("test")
	d.Modules[0].Command.ArgvPrefix = []string{"dircue", "analyze", "metrics", "--json", "{source}"}
	if d.Validate() == nil {
		t.Fatal("accepted noncanonical argv")
	}
}

func TestProviderVersionsMatchObservers(t *testing.T) {
	want := map[string]string{
		"assessment":   assessment.Version,
		"availability": availability.ProviderVersion,
		"environments": environments.ProviderVersion,
		"focus":        focus.ProviderVersion,
		"formats":      formats.ProviderVersion,
		"lockfiles":    lockfiles.ProviderVersion,
		"metrics":      codemetrics.EngineVersion,
		"declarations": declarations.ProviderVersion,
		"discovery":    discovery.RuleVersion,
	}
	for _, module := range capabilities.Dircue("test").Modules {
		if version, ok := want[module.ID]; ok {
			if module.ProviderVersion != version {
				t.Errorf("%s advertises %q; observer is %q", module.ID, module.ProviderVersion, version)
			}
			delete(want, module.ID)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing capabilities: %v", want)
	}
}
