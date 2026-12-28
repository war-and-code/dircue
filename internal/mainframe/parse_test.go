package mainframe

import (
	"strings"
	"testing"
)

func TestCobolLiteralBoundaries(t *testing.T) {
	src := "      PROGRAM-ID. FREE.\n      CALL 'GOOD'.\n      DISPLAY \"CALL 'NO'\".\n      DISPLAY 'unterminated CALL FAKE\n      COPY BOOK OF LIB.\n      COPY MORE\n      IN LIB.\n      * CALL 'COMMENT'.\n"
	got := parseCOBOL("a.cbl", src, false)
	if len(got) != 1 || got[0].name != "FREE" {
		t.Fatalf("%+v", got)
	}
	refs := got[0].refs
	if len(refs) != 3 || refs[0].name != "GOOD" || refs[0].dynamic || !refs[1].dynamic || !refs[2].dynamic {
		t.Fatalf("%+v", refs)
	}
}

func TestJCLDataDelimiterAndJobEnd(t *testing.T) {
	src := "//JOB JOB X\n//S EXEC PGM=REAL,PARM='PGM=FAKE'\n//IN DD DATA,DLM='@@'\n//BAD EXEC PGM=FAKE\n/*\n//BAD2 EXEC PGM=FAKE\n@@\n//NEXT EXEC PGM=REAL\n//\n//AFTER EXEC PGM=FAKE\n"
	got := parseJCL("a.jcl", src)
	if len(got) != 3 || got[1].name != "S" || got[2].name != "NEXT" {
		t.Fatalf("%+v", got)
	}
	if len(got[1].refs) != 3 || got[1].refs[1].name != "REAL" || got[1].refs[1].dynamic {
		t.Fatalf("%+v", got[1].refs)
	}
}

func TestJCLQuotedAndNestedOperands(t *testing.T) {
	got := parseJCL("a.jcl", "//JOB JOB X\n//S EXEC PARM=(PGM=FAKE)\n//D DD DSN='A.B'\n")
	if len(got) != 2 || got[1].refs[1].kind != "proc" || !got[1].refs[1].dynamic || !got[1].refs[2].dynamic {
		t.Fatalf("%+v", got)
	}
}

func TestJCLBudgetStopsParsing(t *testing.T) {
	got := parseJCL("a.jcl", strings.Repeat("//* comment\n", maxFacts)+"//JOB JOB X\n")
	if len(got) != 1 || got[0].kind != "limit" {
		t.Fatalf("%+v", got)
	}
}

func TestFixedContinuationQualifiesCopy(t *testing.T) {
	got := parseCOBOL("a.cbl", "       PROGRAM-ID. A.\n       COPY BOOK.\n      -    OF LIB.\n", false)
	if len(got) != 1 || len(got[0].refs) != 2 || !got[0].refs[0].dynamic || got[0].refs[1].kind != "continuation" {
		t.Fatalf("%+v", got)
	}
}
