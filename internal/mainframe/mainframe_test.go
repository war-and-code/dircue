package mainframe

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestStaticGraphAndUncertainty(t *testing.T) {
	files := map[string]string{"src/A.cbl": "       IDENTIFICATION DIVISION.\n       PROGRAM-ID. A.\n       COPY BOOK1.\n       CALL 'B'.\n       CALL DYNAMIC-NAME.\n       DISPLAY \"CALL 'FAKE'\".\n      * CALL 'COMMENT'.\n", "src/B.cbl": "       PROGRAM-ID. B.\n", "copy/BOOK1.cpy": "       01 FIELD PIC X.\n", "jobs/J.jcl": "//JOB1 JOB (ACCT)\n//STEP1 EXEC PGM=A\n//INPUT DD DSN=ACCT.DATA,DISP=SHR\n//STEP2 EXEC PROC=&P\n"}
	c := New()
	for p, s := range files {
		_, err := c.Detect(context.Background(), profile.File{Path: p, Size: int64(len(s)), Content: []byte(s)})
		if err != nil {
			t.Fatal(err)
		}
	}
	nodes, edges := c.Finish(false)
	var calls, copyRefs, execs, contain int
	for _, e := range edges {
		switch {
		case strings.Contains(e.Discriminator, "mainframe:call"):
			calls++
		case strings.Contains(e.Discriminator, "mainframe:copy"):
			copyRefs++
		case strings.Contains(e.Discriminator, "mainframe:pgm"):
			execs++
		case e.Type == mapdoc.EdgeContains:
			contain++
		}
	}
	if calls != 1 || copyRefs != 1 || execs != 1 || contain != 2 {
		t.Fatalf("edges %+v", edges)
	}
	if strings.Contains(fmt.Sprint(nodes), "FAKE") || strings.Contains(fmt.Sprint(nodes), "COMMENT") {
		t.Fatal("comment/string parsed as declaration")
	}
	seenDD, seenDynamic := false, false
	for _, n := range nodes {
		for _, f := range n.Facts {
			if f.Kind == "jcl_dd" && f.Name == "INPUT" && f.Value == "ACCT.DATA" {
				seenDD = true
			}
			if f.Kind == "mainframe_call" && f.State == "unresolved" {
				seenDynamic = true
			}
		}
	}
	if !seenDD || !seenDynamic {
		t.Fatalf("nodes %+v", nodes)
	}
	_, partialEdges := c.Finish(true)
	if len(partialEdges) != 0 {
		t.Fatal("incomplete selection linked targets")
	}
}
func TestAmbiguousAndContinuations(t *testing.T) {
	c := New()
	for p, s := range map[string]string{"A.cbl": "       PROGRAM-ID. A.\n       CALL 'B'.\n      -    'CONTINUED'\n", "B.cbl": "       PROGRAM-ID. B.\n", "C.cbl": "       PROGRAM-ID. B.\n"} {
		c.Detect(context.Background(), profile.File{Path: p, Size: int64(len(s)), Content: []byte(s)})
	}
	nodes, edges := c.Finish(false)
	if len(edges) != 0 {
		t.Fatal(edges)
	}
	if !strings.Contains(fmt.Sprint(nodes), "unsupported_continuation") || !strings.Contains(fmt.Sprint(nodes), "ambiguous_or_unobserved_target") {
		t.Fatal(nodes)
	}
}
func BenchmarkStaticDeclarations(b *testing.B) {
	content := strings.Repeat("       COPY BOOK1.\n       CALL 'B'.\n", 2000)
	b.SetBytes(int64(len(content)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		parseCOBOL("A.cbl", "       PROGRAM-ID. A.\n"+content, false)
	}
}
