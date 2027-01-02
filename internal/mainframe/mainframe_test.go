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
	nodes, edges, _ := c.Finish(false)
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
	_, partialEdges, _ := c.Finish(true)
	if len(partialEdges) != 0 {
		t.Fatal("incomplete selection linked targets")
	}
}
func TestAmbiguousAndContinuations(t *testing.T) {
	c := New()
	for p, s := range map[string]string{"A.cbl": "       PROGRAM-ID. A.\n       CALL 'B'.\n      -    'CONTINUED'\n", "B.cbl": "       PROGRAM-ID. B.\n", "C.cbl": "       PROGRAM-ID. B.\n"} {
		c.Detect(context.Background(), profile.File{Path: p, Size: int64(len(s)), Content: []byte(s)})
	}
	nodes, edges, _ := c.Finish(false)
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

func TestCollectorByteBudgetUsesLexicalPrefix(t *testing.T) {
	// A rejected large file must prevent later small files entering the prefix.
	large := []byte(strings.Repeat("x", maxFileBytes))
	small := []byte("x")
	files := make([]profile.File, 0, 18)
	for i := 0; i < 16; i++ {
		files = append(files, profile.File{Path: fmt.Sprintf("%02d.cbl", i), Size: int64(len(large)), Content: large})
	}
	files = append(files, profile.File{Path: "16.cbl", Size: 1, Content: small}, profile.File{Path: "17.cbl", Size: 1, Content: small})
	var got []string
	for _, reverse := range []bool{false, true} {
		c := New()
		for i := range files {
			j := i
			if reverse {
				j = len(files) - 1 - i
			}
			if _, err := c.Detect(context.Background(), files[j]); err != nil {
				t.Fatal(err)
			}
		}
		var names []string
		for _, f := range c.files {
			names = append(names, f.name)
		}
		if len(names) != 16 || !c.partial {
			t.Fatalf("unexpected prefix: %v partial=%v", names, c.partial)
		}
		if got != nil && strings.Join(got, ",") != strings.Join(names, ",") {
			t.Fatalf("order affected prefix: %v / %v", got, names)
		}
		got = names
	}
}

func TestFinishStatusAndGraphIdentity(t *testing.T) {
	c := New()
	_, _, incomplete := c.Finish(true)
	if incomplete {
		t.Fatal("unrelated incomplete source marked mainframe partial")
	}
	s := "//JOB1 JOB X\n//RUN EXEC PGM=A\n//JOB2 JOB X\n//RUN EXEC PGM=A\n"
	c.Detect(context.Background(), profile.File{Path: "jobs.jcl", Size: int64(len(s)), Content: []byte(s)})
	nodes, edges, incomplete := c.Finish(false)
	if incomplete {
		t.Fatal("unexpected partial status")
	}
	steps, contains := 0, 0
	for _, n := range nodes {
		if n.Properties["role"] == "mainframe_step" {
			steps++
		}
	}
	for _, e := range edges {
		if e.Type == mapdoc.EdgeContains {
			contains++
		}
	}
	if steps != 2 || contains != 2 {
		t.Fatalf("steps=%d contains=%d nodes=%+v edges=%+v", steps, contains, nodes, edges)
	}
	_, _, incomplete = c.Finish(true)
	if !incomplete {
		t.Fatal("candidate source incompleteness was lost")
	}
}

func TestDuplicateJobsAndSameLineReferences(t *testing.T) {
	ds := []declaration{
		{path: "J.jcl", kind: "job", name: "JOB", line: 1},
		{path: "J.jcl", kind: "step", name: "RUN", line: 2, refs: []reference{{kind: "job", name: "JOB", line: 2}}},
		{path: "J.jcl", kind: "job", name: "JOB", line: 3},
		{path: "J.jcl", kind: "step", name: "RUN", line: 4, refs: []reference{{kind: "job", name: "JOB", line: 4}}},
		{path: "A.cbl", kind: "program", name: "A", line: 1, refs: []reference{{kind: "call", name: "B", line: 2}, {kind: "call", name: "B", line: 2}, {kind: "parse_limit", line: 3}}},
		{path: "B.cbl", kind: "program", name: "B", line: 1},
	}
	nodes, edges := graph(ds, false)
	if len(edges) != 1 || edges[0].Type != mapdoc.EdgeDependsOnLocal {
		t.Fatalf("unexpected edges %+v", edges)
	}
	if !strings.Contains(fmt.Sprint(nodes), "ambiguous_or_unobserved_target") || !strings.Contains(fmt.Sprint(nodes), "parse_limit") || strings.Contains(fmt.Sprint(nodes), "unsupported_continuation") {
		t.Fatal(nodes)
	}
}

func TestReferenceSpansRetained(t *testing.T) {
	ds := []declaration{
		{path: "A.cbl", kind: "program", name: "A", line: 1, refs: []reference{
			{kind: "call", name: "B", line: 2, endLine: 3},
			{kind: "call", name: "MISSING", line: 4, endLine: 5},
		}},
		{path: "B.cbl", kind: "program", name: "B", line: 1},
	}
	nodes, edges := graph(ds, false)
	if len(edges) != 1 || edges[0].Evidence[0].Span.EndLine != 3 {
		t.Fatalf("edge span: %+v", edges)
	}
	for _, n := range nodes {
		for _, f := range n.Facts {
			if f.Kind == "mainframe_call" && f.Evidence[0].Span.EndLine == 5 {
				return
			}
		}
	}
	t.Fatalf("unresolved reference span missing: %+v", nodes)
}

func TestLiteralProcedureIsNamedButNeverResolved(t *testing.T) {
	ds := parse("run.jcl", []byte("//ONE JOB (A)\n//A EXEC PROC=COPYLIB\n//B EXEC PROC=&DYNAMIC\n"))
	nodes, edges := graph(ds, false)
	var values []string
	for _, n := range nodes {
		for _, f := range n.Facts {
			if f.Kind == "mainframe_proc" && f.State == "unresolved" {
				values = append(values, f.Value)
			}
		}
	}
	if len(edges) != 2 || len(values) != 2 || values[0] != "COPYLIB" || values[1] != "" {
		t.Fatalf("procedures %q, edges %+v", values, edges)
	}
}

func TestAlphanumericSequenceCommentsAndJCLNames(t *testing.T) {
	cobol := "       PROGRAM-ID. PROG1.\nCHG001* CALL 'PHANTOM'.\nV1.0-A* CALL 'FALSE'.\nV1R2  / COPY BAD.\n       CALL 'REAL'.\n"
	ds := parseCOBOL("A.cbl", cobol, false)
	if len(ds) != 1 || len(ds[0].refs) != 1 || ds[0].refs[0].name != "REAL" {
		t.Fatalf("comment interpreted: %+v", ds)
	}
	jcl := "//JOB JOB X\n//STEP EXEC MYPROC,PARM=X\n//MEM DD DSN=CORP.PAY.PARMLIB(CFG01),DISP=SHR\n//DYN DD DSN=&PREFIX(CFG01)\n"
	nodes, _ := graph(parseJCL("J.jcl", jcl), false)
	var proc, member, dynamic bool
	for _, n := range nodes {
		for _, f := range n.Facts {
			proc = proc || f.Kind == "mainframe_proc" && f.Value == "MYPROC" && f.State == "unresolved"
			member = member || f.Kind == "jcl_dd" && f.Name == "MEM" && f.Value == "CORP.PAY.PARMLIB(CFG01)" && f.State == "declared"
			dynamic = dynamic || f.Kind == "jcl_dd" && f.Name == "DYN" && f.Value == "" && f.State == "unresolved"
		}
	}
	if !proc || !member || !dynamic {
		t.Fatalf("missing literal or unresolved evidence: %+v", nodes)
	}
}
