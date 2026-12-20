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
