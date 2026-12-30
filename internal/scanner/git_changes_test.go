package scanner

import (
	"errors"
	"slices"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/filemode"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/object"
)

func TestGitChangesModeLinkAndPathBounds(t *testing.T) {
	var diff GitChanges
	file := object.TreeEntry{Hash: plumbing.Hash{1}, Mode: filemode.Regular}
	for _, name := range []string{"z", "dir/x", "mode", "same", "link"} {
		if err := diff.Base(name, file); err != nil {
			t.Fatal(err)
		}
	}
	for name, entry := range map[string]object.TreeEntry{
		"same":  file,
		"added": file,
		"mode":  {Hash: file.Hash, Mode: filemode.Executable},
		"link":  {Hash: file.Hash, Mode: filemode.Symlink},
		"dir/x": {Hash: plumbing.Hash{2}, Mode: file.Mode},
	} {
		if err := diff.Head(name, entry); err != nil {
			t.Fatal(err)
		}
	}
	if diff.Changed("same") || diff.Changed("unknown") || !diff.Changed("mode") ||
		!slices.Equal(diff.Paths(), []string{"added", "dir/x", "link", "mode", "z"}) {
		t.Fatalf("unexpected changes %v", diff.Paths())
	}
	if diff.Head("same", file) == nil {
		t.Fatal("duplicate head accepted")
	}
	diff = GitChanges{headBytes: maxRangePathBytes - 1, baseBytes: maxRangePathBytes - 1}
	if diff.Base("a", file) != nil || diff.Head("b", file) != nil {
		t.Fatal("mixed side budgets")
	}
	if diff.Head("c", file) == nil {
		t.Fatal("path budget ignored")
	}
}

func TestGitEntryFailureStopsTraversal(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{"one": "1", "two": "2"})
	count := 0
	stop := errors.New("stop walk")
	report, err := Scan(t.Context(), root, Options{Source: "git", ErrorPolicy: ErrorPolicyContinue, GitEntry: func(string, object.TreeEntry) error {
		count++
		return stop
	}})
	if report != nil || !errors.Is(err, stop) || count != 1 {
		t.Fatalf("visit count=%d, error=%v", count, err)
	}
}
