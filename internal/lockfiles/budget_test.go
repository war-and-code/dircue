package lockfiles

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/declarations"
)

func TestEcosystemPoolsKeepNuGetAfterNPMCountLimit(t *testing.T) {
	records := []declarations.ProjectRecord{npmRecord("a"), npmRecord("b"), nugetRecord("z", "z/App.csproj")}
	content := map[string]string{"a/package-lock.json": `{"lockfileVersion":3,"packages":{"":{}}}`, "b/package-lock.json": `{"lockfileVersion":3,"packages":{"":{}}}`, "z/packages.lock.json": `{"version":2,"dependencies":{"net8.0":{}}}`}
	in := testInput(records, content, true)
	r, err := Analyze(context.Background(), in, Limits{EcosystemPools: true, Lockfiles: 1})
	if err != nil {
		t.Fatal(err)
	}
	if r.BudgetOmissions["npm"]["lockfiles"] != 1 {
		t.Fatalf("missing attribution: %+v", r)
	}
	var observed bool
	for _, c := range r.Contexts {
		if c.Ecosystem == "nuget" && c.AssociationState == "observed" {
			observed = true
		}
	}
	if !observed {
		t.Fatalf("NuGet crowded out: %+v", r.Contexts)
	}
	if err := ValidateReport(r); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkManyProjectsLargeLockfiles(b *testing.B) {
	records := make([]declarations.ProjectRecord, 0, 300)
	content := map[string]string{}
	lock := `{"lockfileVersion":3,"packages":{"":{}}}` + strings.Repeat(" ", 2<<20)
	for i := 0; i < 300; i++ {
		root := fmt.Sprintf("p%03d", i)
		records = append(records, npmRecord(root))
		content[root+"/package-lock.json"] = lock
	}
	in := testInput(records, content, true)
	limits := Limits{EcosystemPools: true, Lockfiles: 300, FileBytes: 3 << 20, InputBytes: 128 << 20}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Analyze(context.Background(), in, limits); err != nil {
			b.Fatal(err)
		}
	}
}

func TestNuGetFailedReadReservesRemainingBudget(t *testing.T) {
	limits := Limits{EcosystemPools: true, FileBytes: 10, InputBytes: 3}
	var calls []int64
	in := Input{ErrorPolicy: "continue", ReadSelected: func(_ context.Context, _ string, limit int64) ([]byte, int64, error) {
		calls = append(calls, limit)
		return nil, 0, fmt.Errorf("failed")
	}}
	files := map[string]File{"a": {Path: "a", Size: 1}, "b": {Path: "b", Size: 1}, "empty": {Path: "empty", Size: 0}}
	cache := map[string]selectedFileRead{}
	var used int64
	_, _, err := readNuGetSelected(context.Background(), in, files, "a", limits, &used, cache)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = readNuGetSelected(context.Background(), in, files, "b", limits, &used, cache)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = readNuGetSelected(context.Background(), in, files, "empty", limits, &used, cache)
	if err != nil {
		t.Fatal(err)
	}
	if used != 3 || len(calls) != 2 || calls[0] != 3 || calls[1] != 0 || !cache["b"].inputBudget {
		t.Fatalf("used=%d calls=%v cache=%+v", used, calls, cache)
	}
}
