package dircuemap

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestMainframeMapFromSelectedDirectory(t *testing.T) {
	root := t.TempDir()
	for p, s := range map[string]string{"A.cbl": "       PROGRAM-ID. A.\n       COPY BOOK.\n", "BOOK.cpy": "       01 NAME PIC X.\n", "RUN.jcl": "//JOB1 JOB (ACCT)\n//STEP1 EXEC PGM=A\n"} {
		if err := os.WriteFile(filepath.Join(root, p), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	opts := DefaultOptions()
	opts.Source = "directory"
	opts.DigestScope = "off"
	d, err := Build(context.Background(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	var programs, links int
	for _, n := range d.Nodes {
		if n.Properties["role"] == "mainframe_program" {
			programs++
		}
	}
	for _, e := range d.Edges {
		if e.Type == mapdoc.EdgeDependsOnLocal {
			links++
		}
	}
	if programs != 1 || links != 2 {
		t.Fatalf("programs=%d links=%d", programs, links)
	}
}

func TestMainframeGitDirectoryParity(t *testing.T) {
	root := t.TempDir()
	for p, s := range map[string]string{
		"A.cbl":    "       PROGRAM-ID. A.\n       COPY BOOK.\nCHG002D    CALL 'FREEFMT'.\n",
		"FREE.cbl": "IDENTIFICATION DIVISION.\nPROGRAM-ID. FREEFMT.\nIF A  / B CALL 'A'.\n",
		"BOOK.cpy": "       01 NAME PIC X.\n",
		"RUN.jcl":  "//JOB1 JOB (ACCT)\n//STEP1 EXEC PGM=A\n//STEP3 EXEC MYPROC2   INLINE JCL COMMENT PGM=A\n",
	} {
		if err := os.WriteFile(filepath.Join(root, p), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	var all [][]string
	for _, source := range []string{"directory", "git"} {
		opts := DefaultOptions()
		opts.Source = source
		opts.DigestScope = "off"
		d, err := Build(context.Background(), root, opts)
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		var namedProc, freeCall bool
		for _, n := range d.Nodes {
			if n.Name == "STEP3" {
				for _, f := range n.Facts {
					if f.Kind == "mainframe_proc" && f.Value == "MYPROC2" && f.State == "unresolved" {
						namedProc = true
					}
				}
			}
			if strings.HasPrefix(n.Properties["role"], "mainframe_") {
				ids = append(ids, n.ID)
			}
		}
		for _, e := range d.Edges {
			if e.Discriminator == "mainframe:call:FREE.cbl:3" && e.Type == mapdoc.EdgeDependsOnLocal {
				freeCall = true
			}
			if e.Discriminator == "mainframe:call:A.cbl:3" || e.Discriminator == "mainframe:pgm:RUN.jcl:3" {
				t.Fatalf("%s: spurious link from a debug line or comment: %+v", source, e)
			}
			if strings.HasPrefix(e.Discriminator, "mainframe:") {
				ids = append(ids, e.ID)
			}
		}
		if !namedProc || !freeCall {
			t.Fatalf("%s: named procedure=%v free-format call=%v", source, namedProc, freeCall)
		}
		sort.Strings(ids)
		all = append(all, ids)
	}
	if !reflect.DeepEqual(all[0], all[1]) {
		t.Fatalf("directory=%v git=%v", all[0], all[1])
	}
}
