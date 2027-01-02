package scanner

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/profile"
)

func TestSnapshotContentPropagatesInventoryGaps(t *testing.T) {
	s := SnapshotContent{}
	p := &profile.Report{Warnings: []profile.Warning{{Code: "permission_denied"}, {Code: "walk_error"}, {Code: "missing_git_object"}, {Code: "unsupported_gitattributes"}}}
	if err := s.finish(t.Context(), nil, nil, Options{MaxTreeSize: 10}, p, &profile.Warning{Code: "git_no_commits_or_corrupt_gitdir"}); err != nil {
		t.Fatal(err)
	}
	o := s.Report.Omissions
	if s.Report.Status != "partial" || o["directory_unreadable"] != 2 || o["git_object_unreadable"] != 1 || o["git_no_commits_or_corrupt_gitdir"] != 1 || len(o) != 3 {
		t.Fatalf("wrong omissions: %v", o)
	}
}

func TestSnapshotContentMatchesStandalone(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{
		"pom.xml": "<project/>", "a/main.go": goSource, "a/b/test.go": goSource,
		"dotnet/App.csproj": "<Project/>", "dotnet/App.Tests.csproj": "<Project/>",
		"dotnet/src/App.cs": "class A {}", "dotnet/other/App.Tests.csproj": "<Project/>",
		"dotnet/other/deeper/Unit.cs": "class B {}", "docs/data.jsonl": "{\"x\":1}\n",
		"tools/runner.jar": "PK\x03\x04", "src/a.xml": "<records><r/></records>",
	})
	for _, source := range []string{"directory", "git"} {
		t.Run(source, func(t *testing.T) {
			want, err := Content(t.Context(), root, ContentOptions{Source: source, Shapes: true, Artifacts: true})
			if err != nil {
				t.Fatal(err)
			}
			content := &SnapshotContent{Shapes: true, Artifacts: true}
			for _, workers := range []int{1, 8} {
				_, err = Scan(t.Context(), root, Options{Source: source, SharedReads: true, Formats: true,
					Content: content, Workers: workers, GitSharedReadBytes: 4 << 20})
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(content.Report, want) {
					t.Fatalf("workers %d: snapshot %+v, standalone %+v", workers, content.Report, want)
				}
			}
		})
	}
}

func TestSnapshotContentOmissionsAndReuse(t *testing.T) {
	content := &SnapshotContent{}
	content.add(&job{path: "nested/.git"})
	content.add(&job{path: "bad\xff.go"})
	content.add(&job{path: "kept.go"})
	content.pathBytes = 32 << 20
	content.add(&job{path: "overflow.go"})
	if err := content.finish(t.Context(), nil, nil, Options{MaxTreeSize: 10}, &profile.Report{}, nil); err != nil {
		t.Fatal(err)
	}
	if r := content.Report; r.Status != "partial" || !r.Overflow || r.Total.Files != 0 || r.Omissions["invalid_path"] != 1 || r.Omissions["snapshot_inventory_limit"] != 1 {
		t.Fatalf("incomplete population reported as %+v", r)
	}
	root := fixtures(t, map[string]string{"module/.git": "gitdir: ../git", "app.go": goSource})
	if _, err := Scan(t.Context(), root, Options{Source: "directory", Content: content}); err != nil {
		t.Fatal(err)
	}
	if r := content.Report; r.Status != "complete" || r.Overflow || r.Total.Files != 1 || len(r.Omissions) != 0 {
		t.Fatalf("reused content reported as %+v", r)
	}
}

func TestSnapshotContentInventoryBoundaries(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*SnapshotContent)
	}{
		{"file count", func(s *SnapshotContent) { s.files = make([]*job, DefaultMaxTreeSize-1) }},
		{"path bytes", func(s *SnapshotContent) { s.pathBytes = (32 << 20) - 1 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &SnapshotContent{}
			tt.setup(s)
			s.add(&job{path: "a"})
			if s.overflow {
				t.Fatal("exact limit overflowed")
			}
			s.add(&job{path: "b"})
			if !s.overflow || s.files != nil {
				t.Fatal("exceeding limit did not discard inventory")
			}
			if err := s.finish(t.Context(), nil, nil, Options{MaxTreeSize: DefaultMaxTreeSize + 1}, &profile.Report{}, nil); err != nil {
				t.Fatal(err)
			}
			if !s.Report.Overflow || s.Report.Omissions["snapshot_inventory_limit"] != 1 {
				t.Fatalf("report: %+v", s.Report)
			}
		})
	}
}

func TestSnapshotContentTreeLimitOverflow(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{"a.go": goSource, "b.go": goSource})
	for _, source := range []string{"directory", "git"} {
		for _, tc := range []struct {
			limit    int
			overflow bool
		}{{1, true}, {3, false}} {
			t.Run(fmt.Sprintf("%s/%d", source, tc.limit), func(t *testing.T) {
				content := &SnapshotContent{}
				_, err := Scan(t.Context(), root, Options{Source: source, MaxTreeSize: tc.limit, Content: content})
				if err != nil {
					t.Fatal(err)
				}
				if content.Report.Overflow != tc.overflow || (content.Report.Omissions["tree_size_limit"] > 0) != tc.overflow {
					t.Fatalf("report: %+v", content.Report)
				}
			})
		}
	}
}
