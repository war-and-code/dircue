package scanner

import (
	"github.com/war-and-code/dircue/v2/internal/profile"
	"testing"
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
