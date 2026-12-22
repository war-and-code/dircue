package lockfiles

import (
	"context"
	"fmt"
	"github.com/war-and-code/dircue/v2/internal/declarations"
	"strings"
	"testing"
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
