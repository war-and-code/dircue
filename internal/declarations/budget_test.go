package declarations

import (
	"context"
	"fmt"
	"testing"
)

func TestEcosystemBudgetsIsolateManifestCountsAndBytes(t *testing.T) {
	c := New("directory", "", 0)
	if err := c.SetEcosystemBudgets(1, 100); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"a/package.json": `{"name":"a"}`, "b/package.json": `{"name":"b"}`, "c/go.mod": "module example.test/c\n"}
	for p, v := range files {
		data := []byte(v)
		candidate := Candidate{Path: p, Size: int64(len(data)), Read: func(context.Context, int64) ([]byte, int64, error) { return data, int64(len(data)), nil }}
		c.Add(p, &candidate)
	}
	r, err := c.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !r.EcosystemBudgets || r.Status != "partial" || r.BudgetOmissions["npm"]["documents"] != 1 || len(r.Projects) != 2 {
		t.Fatalf("%+v", r)
	}
}
func BenchmarkManyEcosystemManifests(b *testing.B) {
	for i := 0; i < b.N; i++ {
		c := New("directory", "", 0)
		c.SetEcosystemBudgets(4096, 64<<20)
		for j := 0; j < 500; j++ {
			p := fmt.Sprintf("p%04d/package.json", j)
			data := []byte(`{"name":"p"}`)
			c.Add(p, &Candidate{Path: p, Size: int64(len(data)), Read: func(context.Context, int64) ([]byte, int64, error) { return data, int64(len(data)), nil }})
		}
		c.Finish(context.Background())
	}
}

func TestGrowingManifestAttributesByteBudget(t *testing.T) {
	c := New("directory", "", 0)
	if err := c.SetEcosystemBudgets(1, 3); err != nil {
		t.Fatal(err)
	}
	c.Add("package.json", &Candidate{Path: "package.json", Size: 1, Read: func(context.Context, int64) ([]byte, int64, error) { return []byte("1234"), 4, nil }})
	r, err := c.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.BudgetOmissions["npm"]["input_bytes"] != 1 || r.Status != "partial" {
		t.Fatalf("%+v", r)
	}
}

func TestFailedReadReservesEcosystemBudget(t *testing.T) {
	c := New("directory", "", 0)
	c.SetErrorPolicy("continue")
	if err := c.SetEcosystemBudgets(2, 3); err != nil {
		t.Fatal(err)
	}
	var calls []int64
	c.Add("a/package.json", &Candidate{Path: "a/package.json", Size: 1, Read: func(_ context.Context, limit int64) ([]byte, int64, error) {
		calls = append(calls, limit)
		return nil, 0, fmt.Errorf("read failed")
	}})
	c.Add("b/package.json", &Candidate{Path: "b/package.json", Size: 1, Read: func(_ context.Context, limit int64) ([]byte, int64, error) {
		calls = append(calls, limit)
		return []byte("x"), 1, nil
	}})
	r, err := c.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0] != 3 || r.BudgetOmissions["npm"]["input_bytes"] != 1 {
		t.Fatalf("calls=%v report=%+v", calls, r)
	}
}

func TestManifestFamilyRespectsFileKind(t *testing.T) {
	for name, want := range map[string]string{"requirements/App.csproj": "nuget", "requirements/pom.xml": "maven", "requirements.txt": "python", "toolchains.xml": "maven", "requirements/test.txt": "python"} {
		if got := manifestFamily(name); got != want {
			t.Errorf("%q: got %s, want %s", name, got, want)
		}
	}
}

func TestNativeFilenameBudgetAndSelectionAgree(t *testing.T) {
	for name, family := range map[string]string{"Makefile": "make", "GNUmakefile": "make", "makefile": "make", "BUCK.v2": "bazel"} {
		if !IsManifest(name) || manifestFamily(name) != family {
			t.Errorf("%s: selected=%v family=%q", name, IsManifest(name), manifestFamily(name))
		}
	}
}
