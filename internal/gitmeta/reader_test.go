package gitmeta

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"testing"
)

func testReader(t *testing.T) Reader {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return Reader{Root: root, Read: func(root *os.Root, name string, limit int64) ([]byte, error) {
		info, err := root.Lstat(name)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() > limit {
			return nil, fs.ErrInvalid
		}
		return root.ReadFile(name)
	}}
}

func write(t *testing.T, r Reader, name, contents string) {
	t.Helper()
	if err := r.Root.MkdirAll(path.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.Root.WriteFile(name, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestGitDirAndCommonDir(t *testing.T) {
	r := testReader(t)
	if _, ok := r.GitDir("."); ok {
		t.Fatal("found missing .git")
	}
	write(t, r, "main/.git/worktrees/linked/commondir", "../..\n")
	write(t, r, "linked/.git", "gitdir: ../main/.git/worktrees/linked\r\n")
	for _, tc := range []struct {
		dir, gitDir string
		bare        bool
	}{
		{"main", "main/.git", false},
		{"main", "main/.git", true},
		{"linked", "main/.git/worktrees/linked", false},
	} {
		dir, ok := r.GitDir(tc.dir)
		if !ok || dir != tc.gitDir {
			t.Fatalf("GitDir(%q) = %q, %v", tc.dir, dir, ok)
		}
		if common, ok := r.CommonDir(dir, tc.bare); !ok || common != "main/.git" {
			t.Fatalf("CommonDir(%q, %v) = %q, %v", dir, tc.bare, common, ok)
		}
	}
	if _, ok := r.CommonDir("main/.git/worktrees/linked", true); ok {
		t.Fatal("bare store followed commondir")
	}
}

func TestInvalidDirectoryPointers(t *testing.T) {
	r := testReader(t)
	write(t, r, "store/HEAD", "ref: refs/heads/main")
	for _, target := range []string{
		"", "/store", "C:/store", `..\store`, "../store\nextra", "../store\x00",
		"../missing", "../store/HEAD", "../../outside", "../store" + strings.Repeat(" ", 4090),
	} {
		write(t, r, "repo/.git", "gitdir: "+target)
		if dir, ok := r.GitDir("repo"); ok {
			t.Errorf("accepted .git target %.32q as %q", target, dir)
		}
		write(t, r, "repo/commondir", target)
		if dir, ok := r.CommonDir("repo", false); ok {
			t.Errorf("accepted commondir target %.32q as %q", target, dir)
		}
	}
	for _, marker := range []string{"gitdir: .", "../store", "gitdir:../store"} {
		write(t, r, "repo/.git", marker)
		if _, ok := r.GitDir("repo"); ok {
			t.Errorf("accepted .git marker %q", marker)
		}
	}
}

func TestSymlinkPointers(t *testing.T) {
	r := testReader(t)
	write(t, r, "store/HEAD", "ref: refs/heads/main")
	if err := r.Root.Symlink("store", ".git"); err != nil {
		t.Skip(err)
	}
	if _, ok := r.GitDir("."); ok {
		t.Fatal("accepted symlink as .git")
	}
	write(t, r, "linked/.git", "gitdir: ../.git")
	write(t, r, "linked/commondir", "../.git")
	if _, ok := r.GitDir("linked"); ok {
		t.Fatal("accepted symlink gitdir target")
	}
	if _, ok := r.CommonDir("linked", false); ok {
		t.Fatal("accepted symlink commondir target")
	}
}

func TestUnreadableMetadataDoesNotFallBack(t *testing.T) {
	r := testReader(t)
	write(t, r, "packed-refs", strings.Repeat("a", 40)+" refs/heads/main\n")
	read := r.Read
	r.Read = func(root *os.Root, name string, limit int64) ([]byte, error) {
		if name == "commondir" || name == "refs/heads/main" {
			return nil, fs.ErrPermission
		}
		return read(root, name, limit)
	}
	if _, ok := r.CommonDir(".", false); ok {
		t.Fatal("used local store despite unreadable commondir")
	}
	if got, err := r.ResolveHEAD(".", ".", "ref: refs/heads/main", 40, 512); !errors.Is(err, fs.ErrPermission) || got != "" {
		t.Fatalf("unreadable loose ref resolved to %q, %v", got, err)
	}
}

func TestResolveHEADPrivateAndShared(t *testing.T) {
	r := testReader(t)
	id, stale := strings.Repeat("a", 40), strings.Repeat("b", 40)
	write(t, r, "private/refs/heads/main", stale)
	write(t, r, "common/refs/heads/main", strings.ToUpper(id)+"\n")
	for _, prefix := range []string{"bisect", "worktree", "rewritten"} {
		ref := "refs/" + prefix + "/test"
		write(t, r, "common/"+ref, stale)
		write(t, r, "common/packed-refs", stale+" "+ref+"\n"+stale+" refs/heads/main\n")
		if got, err := r.ResolveHEAD("private", "common", "ref: "+ref, 40, 512); !errors.Is(err, fs.ErrNotExist) || got != "" {
			t.Errorf("missing private %s resolved to %q, %v", ref, got, err)
		}
		write(t, r, "private/"+ref, "ref: refs/heads/main\n")
		if got, err := r.ResolveHEAD("private", "common", "ref: "+ref, 40, 512); err != nil || got != id {
			t.Errorf("private %s to shared loose ref = %q, %v", ref, got, err)
		}
	}
}

func TestResolveHEADValidity(t *testing.T) {
	r := testReader(t)
	for _, width := range []int{40, 64} {
		id := strings.Repeat("A", width)
		if got, err := r.ResolveHEAD(".", ".", id, width, 0); err != nil || got != strings.ToLower(id) {
			t.Errorf("detached HEAD = %q, %v", got, err)
		}
		for _, head := range []string{"", id[1:], id + "0", id[1:] + "z", strings.Repeat("0", width),
			"ref: HEAD", "ref: refs/../secret", "ref: refs/heads/a.lock", "ref: refs/heads/a\nextra"} {
			if got, err := r.ResolveHEAD(".", ".", head, width, 0); !errors.Is(err, fs.ErrInvalid) || got != "" {
				t.Errorf("invalid HEAD %q = %q, %v", head, got, err)
			}
		}
	}
	if _, err := r.ResolveHEAD(".", ".", "1234abcd", 8, 0); !errors.Is(err, fs.ErrInvalid) {
		t.Error("accepted abbreviated ID")
	}
}

func TestResolveHEADPackedFallback(t *testing.T) {
	r := testReader(t)
	id := strings.Repeat("C", 40)
	const head = "ref: refs/heads/main"
	if _, err := r.ResolveHEAD(".", ".", head, 40, 512); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing packed-refs: %v", err)
	}
	packed := "# pack-refs with: peeled\n" + id + " refs/tags/v1\n^" + id + "\n" + id + " refs/heads/main2\n"
	for _, record := range []string{
		"", "bad refs/heads/main\n", strings.Repeat("0", 40) + " refs/heads/main\n",
		"bad refs/heads/main\n" + id + " refs/heads/main\n",
		id + " refs/heads/main\n" + strings.Repeat("a", 40) + " refs/heads/main\n",
	} {
		write(t, r, "packed-refs", packed+record)
		if got, err := r.ResolveHEAD(".", ".", head, 40, 512); !errors.Is(err, fs.ErrInvalid) || got != "" {
			t.Errorf("damaged or missing record %q = %q, %v", record, got, err)
		}
	}
	packed += id + " refs/heads/main\n"
	write(t, r, "packed-refs", packed)
	if got, err := r.ResolveHEAD(".", ".", head, 40, int64(len(packed))); err != nil || got != strings.ToLower(id) {
		t.Errorf("packed HEAD = %q, %v", got, err)
	}
	if _, err := r.ResolveHEAD(".", ".", head, 40, int64(len(packed)-1)); !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("packed-refs exceeded caller's limit: %v", err)
	}
	for _, loose := range []string{"", "invalid", id + strings.Repeat(" ", 64<<10), head} {
		write(t, r, "refs/heads/main", loose)
		if got, err := r.ResolveHEAD(".", ".", head, 40, 512); !errors.Is(err, fs.ErrInvalid) || got != "" {
			t.Errorf("invalid loose ref %.45q fell back to %q, %v", loose, got, err)
		}
	}
}

func TestResolveHEADDepthBound(t *testing.T) {
	r := testReader(t)
	id := strings.Repeat("d", 40)
	for i := range 8 {
		write(t, r, fmt.Sprintf("refs/heads/%d", i), fmt.Sprintf("ref: refs/heads/%d", i+1))
	}
	write(t, r, "packed-refs", id+" refs/heads/8\n")
	for _, storage := range []string{"packed", "loose"} {
		if storage == "loose" {
			write(t, r, "refs/heads/8", id)
		}
		if got, err := r.ResolveHEAD(".", ".", "ref: refs/heads/1", 40, 512); err != nil || got != id {
			t.Errorf("eight hops to %s ref = %q, %v", storage, got, err)
		}
		if _, err := r.ResolveHEAD(".", ".", "ref: refs/heads/0", 40, 512); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("nine hops to %s ref: %v", storage, err)
		}
	}
}
