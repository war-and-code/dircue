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

func TestConfigurationCandidateComparatorIsSymmetric(t *testing.T) {
	a := Candidate{Path: "z/settings.xml"}
	b := Candidate{Path: "a/other.xml"}
	if compareConfigurationCandidate(a, b) != -compareConfigurationCandidate(b, a) {
		t.Fatal("candidate ordering is not symmetric")
	}
}

func TestDeepNuGetAncestorsAreBounded(t *testing.T) {
	c, _ := New(Source{Mode: "directory"}, Options{MaxConfigurations: 100})
	dir := ""
	for i := 0; i < 70; i++ {
		p := dir + "NuGet.Config"
		if err := c.Add(Candidate{Path: p, Read: func(context.Context, int64) ([]byte, int64, error) { return nil, 0, nil }}); err != nil {
			t.Fatal(err)
		}
		dir += "a/"
	}
	r, err := c.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	last := r.Configurations[len(r.Configurations)-1]
	if len(last.AncestorCandidates) != 63 || last.Omissions["ancestor_candidates_limit"] != 6 || r.Status != "partial" {
		t.Fatalf("ancestors=%d omissions=%v status=%s", len(last.AncestorCandidates), last.Omissions, r.Status)
	}
}

func BenchmarkDeepNuGetAncestors(b *testing.B) {
	for n := 0; n < b.N; n++ {
		c, _ := New(Source{Mode: "directory"}, Options{MaxConfigurations: 256})
		dir := ""
		for i := 0; i < 200; i++ {
			p := dir + "NuGet.Config"
			c.Add(Candidate{Path: p, Read: func(context.Context, int64) ([]byte, int64, error) { return nil, 0, nil }})
			dir += "a/"
		}
		c.Finish(context.Background())
	}
}

func TestPythonIncludeReportsConfigurationBudget(t *testing.T) {
	c, _ := New(Source{Mode: "directory"}, Options{MaxConfigurations: 1})
	root := []byte("-r extra.txt\n")
	if err := c.Add(Candidate{Path: "requirements.txt", Size: int64(len(root)), Read: func(context.Context, int64) ([]byte, int64, error) { return root, int64(len(root)), nil }}); err != nil {
		t.Fatal(err)
	}
	if err := c.AddSource(Candidate{Path: "extra.txt", Read: func(context.Context, int64) ([]byte, int64, error) { return nil, 0, nil }}); err != nil {
		t.Fatal(err)
	}
	r, err := c.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.OmissionsByEcosystem["python"]["max_configurations_per_ecosystem"] != 1 || r.Status != "partial" {
		t.Fatalf("%+v", r)
	}
}
