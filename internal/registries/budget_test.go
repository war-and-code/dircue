package registries

import (
	"context"
	"fmt"
	"testing"
)

func TestConfigurableEcosystemLimit(t *testing.T) {
	c, err := New(Source{Mode: "directory"}, Options{MaxConfigurations: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"a/.npmrc", "b/.npmrc", "a/NuGet.Config"} {
		data := []byte("registry=https://example.invalid\n")
		if err := c.Add(Candidate{Path: p, Size: int64(len(data)), Read: func(context.Context, int64) ([]byte, int64, error) { return data, int64(len(data)), nil }}); err != nil {
			t.Fatal(err)
		}
	}
	r, err := c.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "partial" || r.OmissionsByEcosystem["npm"]["max_configurations_per_ecosystem"] != 1 || len(r.Configurations) != 2 {
		t.Fatalf("%+v", r)
	}
}
func BenchmarkManyConfigurations(b *testing.B) {
	for n := 0; n < b.N; n++ {
		c, _ := New(Source{Mode: "directory"}, Options{MaxConfigurations: 512})
		for i := 0; i < 500; i++ {
			p := fmt.Sprintf("p%03d/.npmrc", i)
			c.Add(Candidate{Path: p, Read: func(context.Context, int64) ([]byte, int64, error) { return nil, 0, nil }})
		}
		c.Finish(context.Background())
	}
}
