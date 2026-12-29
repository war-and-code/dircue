package scanner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExplicitGitSubtreeAndBare(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{"src/a.go": "package a\n", "other/x.py": "print(1)\n"})
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	expected := git("rev-parse", "HEAD:src")
	if err := os.WriteFile(filepath.Join(root, "src/a.go"), []byte("not committed"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Scan(context.Background(), filepath.Join(root, "src"), Options{Source: "git", Discovery: true, IncludeFiles: true})
	if err != nil {
		t.Fatal(err)
	}
	if r.Discovery.Source.Tree != expected || len(r.Languages) != 1 || r.Languages[0].Name != "Go" || r.Languages[0].Files[0] != "a.go" {
		t.Fatalf("subtree=%+v", r)
	}
	replay, err := Scan(t.Context(), filepath.Join(root, "src"), Options{Source: "git", Tree: expected, Discovery: true, IncludeFiles: true})
	if err != nil || replay.Discovery.Source.Tree != expected || replay.Discovery.Source.Commit != "" || len(replay.Languages) != 1 || replay.Languages[0].Files[0] != "a.go" {
		t.Fatalf("subtree replay: %+v %v", replay, err)
	}
	bare := filepath.Join(t.TempDir(), "bare.git")
	cmd := exec.Command("git", "clone", "--bare", root, bare)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bare clone: %v %s", err, out)
	}
	r, err = Scan(context.Background(), bare, Options{Source: "git", Discovery: true})
	if err != nil || r.Discovery.Source.Mode != "git" {
		t.Fatalf("bare Git: %+v %v", r, err)
	}
	if _, err := Scan(t.Context(), bare, Options{Source: "auto", Revision: "HEAD"}); err == nil {
		t.Fatal("explicit bare revision replaced by live directory")
	}
	r, err = Scan(context.Background(), bare, Options{Source: "auto", Discovery: true})
	if err != nil || r.Discovery.Source.Mode != "directory" {
		t.Fatalf("auto bare: %+v %v", r, err)
	}
}
func TestGitSourceRejectsImplicitExternalStores(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{"a.go": "package a\n"})
	p := filepath.Join(root, ".git", "objects", "info", "alternates")
	if err := os.WriteFile(p, []byte("/outside/objects\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"auto", "git"} {
		_, err := Scan(context.Background(), root, Options{Source: mode})
		if err == nil || !strings.Contains(err.Error(), "alternate") {
			t.Fatalf("%s: %v", mode, err)
		}
	}
	target := t.TempDir()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+filepath.Join(target, "outside")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Scan(context.Background(), dir, Options{Source: "auto"})
	if err == nil || !strings.Contains(err.Error(), "outside scan root") {
		t.Fatalf("external gitdir: %v", err)
	}
}

func TestCorruptGitSourceIsNotLiveEvidence(t *testing.T) {
	for _, tc := range []struct{ path, replace string }{
		{"HEAD", ""}, {"HEAD", "ref: refs/heads/../missing\n"}, {"config", "[extensions]\nobjectFormat = unsupported\n"}, {"config", "[unterminated"}, {"commondir", "missing\n"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			root, _, _ := gitFixture(t, map[string]string{"live.go": "package live\n"})
			name := filepath.Join(root, ".git", tc.path)
			if tc.replace == "" {
				if err := os.Remove(name); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(name, []byte(tc.replace), 0600); err != nil {
				t.Fatal(err)
			}
			for _, mode := range []string{"auto", "git"} {
				if result, err := Scan(t.Context(), root, Options{Source: mode}); err == nil || result != nil {
					t.Errorf("%s accepted corrupt %s", mode, tc.path)
				}
			}
		})
	}
}

func TestGitRevisionLimitsAndRootConfinement(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{"mod/x.go": "package x\n"})
	for _, rev := range []string{"HEAD~2147483647", "HEAD~99999^1~1", "HEAD" + strings.Repeat("^0", 100001)} {
		if _, _, err := parseRevisionOperations(rev); err == nil {
			t.Errorf("accepted over-budget revision of length %d", len(rev))
		}
	}
	if _, err := Scan(t.Context(), filepath.Join(root, "mod"), Options{Source: "git", ResolutionOnly: true}); err == nil {
		t.Fatal("scoped scan opened parent store")
	}
	for _, rev := range []string{"refs/heads/../../HEAD", "../HEAD", "refs/heads/.invalid"} {
		if _, err := Scan(t.Context(), root, Options{Source: "git", Revision: rev}); err == nil {
			t.Errorf("accepted %q", rev)
		}
	}
}

func TestExcludedFilesDoNotConsumeDirectoryBudget(t *testing.T) {
	root := fixtures(t, map[string]string{"kept.go": goSource, "data.sqlite": "ignored", "nested/one.go": goSource})
	r, err := Scan(t.Context(), root, Options{Source: "directory", MaxTreeSize: 2, ExcludePaths: map[string]bool{"data.sqlite": true, "nested": true}})
	if err != nil || r.Summary.ScannedFiles != 1 || len(r.Languages) != 1 {
		t.Fatalf("residual scan: %+v err=%v", r, err)
	}
}

func TestGitSubtreeRepositoryAttributeCoordinates(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{"src/x.go": goSource, "src/y.go": goSource, "src/.gitattributes": "/y.go linguist-language=Python\n"})
	if err := os.MkdirAll(filepath.Join(root, ".git/info"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git/info/attributes"), []byte("/y.go linguist-language=Java\n/src/x.go linguist-language=Ruby\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Scan(t.Context(), filepath.Join(root, "src"), Options{Source: "git", IncludeFiles: true})
	if err != nil {
		t.Fatal(err)
	}
	got := languageFiles(r)
	if len(got) != 2 || len(got["Ruby"]) != 1 || got["Ruby"][0] != "x.go" || len(got["Python"]) != 1 || got["Python"][0] != "y.go" {
		t.Fatalf("subtree attributes: %+v", got)
	}
}

func TestForestCannotReopenExternalMetadata(t *testing.T) {
	other, _, _ := gitFixture(t, map[string]string{"x.go": goSource})
	forest := t.TempDir()
	child := filepath.Join(forest, "nested")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child, ".git"), []byte("gitdir: "+filepath.Join(other, ".git")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Scan(t.Context(), child, Options{Source: "git", GitBoundary: forest}); err == nil || !strings.Contains(err.Error(), "outside scan root") {
		t.Fatalf("forest boundary: %v", err)
	}
}
