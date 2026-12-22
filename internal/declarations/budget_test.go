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
