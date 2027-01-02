package registries

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func BenchmarkPipSourceInventory(b *testing.B) {
	files := make([]Candidate, 20_000)
	for i := range files {
		files[i] = Candidate{Path: fmt.Sprintf("project/%06d/input", i), Read: func(context.Context, int64) ([]byte, int64, error) {
			b.Fatal("unexpected callback")
			return nil, 0, nil
		}}
	}
	for _, order := range []string{"ascending", "descending"} {
		if order == "descending" {
			slices.Reverse(files)
		}
		b.Run(order, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				c, err := New(Source{Mode: "directory"}, Options{})
				if err != nil {
					b.Fatal(err)
				}
				for _, f := range files {
					if err := c.AddSource(f); err != nil {
						b.Fatal(err)
					}
				}
				if _, err = c.Finish(b.Context()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
func BenchmarkPipConfiguration(b *testing.B) {
	data := []byte(strings.Repeat("package==1.2.3\n", 4000) + "--index-url https://example.org/simple\n")
	f := Candidate{Path: "requirements.txt", Size: int64(len(data)), Read: func(context.Context, int64) ([]byte, int64, error) { return data, int64(len(data)), nil }}
	b.ReportAllocs()
	for b.Loop() {
		c, err := New(Source{Mode: "directory"}, Options{})
		if err != nil {
			b.Fatal(err)
		}
		if err = c.Add(f); err != nil {
			b.Fatal(err)
		}
		if _, err = c.Finish(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
}

func TestPipInventoryRetainsLexicalPrefix(t *testing.T) {
	const root = "-r f0000\n-r f4095\n-r f4096\n"
	for _, order := range []string{"ascending", "descending", "permuted"} {
		t.Run(order, func(t *testing.T) {
			c, err := New(Source{Mode: "directory"}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if err := c.Add(Candidate{Path: "requirements.txt", Size: int64(len(root)), Read: func(context.Context, int64) ([]byte, int64, error) { return []byte(root), int64(len(root)), nil }}); err != nil {
				t.Fatal(err)
			}
			var reads []string
			for i := range 5000 {
				n := i
				switch order {
				case "descending":
					n = 4999 - i
				case "permuted":
					n = (i * 173) % 5000
				}
				name := fmt.Sprintf("f%04d", n)
				if err := c.AddSource(Candidate{Path: name, Read: func(context.Context, int64) ([]byte, int64, error) { reads = append(reads, name); return nil, 0, nil }}); err != nil {
					t.Fatal(err)
				}
			}
			r, err := c.Finish(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(reads, []string{"f0000", "f4095"}) || len(r.Configurations) != 3 || r.Status != "partial" || r.Configurations[2].Omissions["pip_include_inventory_limit"] != 1 || r.Configurations[2].DeclarationCountComplete {
				t.Fatalf("reads %v coverage %+v", reads, r)
			}
		})
	}
}

func TestMavenConfigurationPriority(t *testing.T) {
	c, err := New(Source{Mode: "directory"}, Options{MaxConfigurations: 64})
	if err != nil {
		t.Fatal(err)
	}
	add := func(name string) {
		t.Helper()
		if err := c.Add(Candidate{Path: name, Read: func(context.Context, int64) ([]byte, int64, error) { return nil, 0, nil }}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 100; i++ {
		add(fmt.Sprintf("a%03d/pom.xml", i))
	}
	add("settings.xml")
	add("pom.xml")
	r, err := c.Finish(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, cfg := range r.Configurations {
		found[cfg.Path] = true
	}
	if !found["settings.xml"] || !found["pom.xml"] || r.Omissions["configuration_limit"] != 38 {
		t.Fatalf("priority or limit: %+v", r)
	}
}

func TestPipInventoryIgnoresUnrelatedFiles(t *testing.T) {
	c, _ := New(Source{Mode: "directory"}, Options{})
	for i := 0; i < 4100; i++ {
		if err := c.AddSource(Candidate{Path: fmt.Sprintf("a/%04d.java", i), Read: func(context.Context, int64) ([]byte, int64, error) { t.Fatal("unexpected read"); return nil, 0, nil }}); err != nil {
			t.Fatal(err)
		}
	}
	root := []byte("-r base.txt\n")
	included := []byte("--index-url https://example.org/simple\n")
	if err := c.Add(Candidate{Path: "z/requirements.txt", Size: int64(len(root)), Read: func(context.Context, int64) ([]byte, int64, error) { return root, int64(len(root)), nil }}); err != nil {
		t.Fatal(err)
	}
	if err := c.AddSource(Candidate{Path: "z/base.txt", Size: int64(len(included)), Read: func(context.Context, int64) ([]byte, int64, error) { return included, int64(len(included)), nil }}); err != nil {
		t.Fatal(err)
	}
	r, err := c.Finish(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "complete" || len(r.Configurations) != 2 {
		t.Fatalf("report: %+v", r)
	}
}

func TestPipSourceOptionsAndCycleAreIncomplete(t *testing.T) {
	for _, fixture := range []struct{ name, content string }{{"requirements.txt", "--no-index\n-f https://example.org/wheels\n"}, {"pip.conf", "[global]\nno-index = true\nfind-links = https://example.org/wheels\n"}} {
		cfg := mustParse(t, fixture.name, fixture.content)
		if cfg.Status != "partial" || cfg.DeclarationCountComplete || cfg.Omissions["unsupported_pip_source_option"] != 2 {
			t.Fatalf("%s: %+v", fixture.name, cfg)
		}
	}
	c, _ := New(Source{Mode: "directory"}, Options{})
	data := []byte("-r requirements.txt\n")
	if err := c.Add(Candidate{Path: "requirements.txt", Size: int64(len(data)), Read: func(context.Context, int64) ([]byte, int64, error) { return data, int64(len(data)), nil }}); err != nil {
		t.Fatal(err)
	}
	r, err := c.Finish(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if r.Configurations[0].DeclarationCountComplete || r.Coverage.ParsedFiles != 0 {
		t.Fatalf("cycle: %+v", r)
	}
}
