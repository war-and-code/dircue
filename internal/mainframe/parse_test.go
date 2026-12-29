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

func TestCOBOLFreeIndicatorsRemainSource(t *testing.T) {
	for _, header := range []string{
		"IDENTIFICATION DIVISION.\nPROGRAM-ID. FREEFMT.",
		"      PROGRAM-ID. FREEFMT.",
		">>source format is free\n       PROGRAM-ID. FREEFMT.",
		"       >>SOURCE FREE\n       PROGRAM-ID. FREEFMT.",
	} {
		src := header + "\nIF A  / B CALL 'PROG2'.\nIF A  * B CALL 'PROG2'.\nCALL 'DEBUG'.\nCALL 'debug'.\nIF A  - B CALL 'PROG2'.\n" + strings.Repeat(" ", 80) + "CALL 'PROG2'.\n"
		got := parseCOBOL("free.cbl", src, false)
		if len(got) != 1 || got[0].name != "FREEFMT" || len(got[0].refs) != 6 {
			t.Errorf("header %q: %+v", header, got)
			continue
		}
		for _, r := range got[0].refs {
			if r.kind != "call" || r.dynamic || (r.name != "PROG2" && r.name != "DEBUG") {
				t.Errorf("unexpected call: %+v", r)
			}
		}
	}
}

func TestCOBOLFixedIndicatorsAndSequenceArea(t *testing.T) {
	src := "CHG000 IDENTIFICATION DIVISION.\r\nCHG001 PROGRAM-ID. TAGGED.\r\nCHG002D    CALL 'DEBUGONLY'.\r\nCHG003d    CALL 'DEBUGLOW'.\r\nV1R2  / COPY BAD.\r\nCHG004* CALL 'COMMENT'.\r\nCHG005 COPY BOOK.\r\nCHG006-    OF LIB.\r\nCHG007 CALL 'REAL'." + strings.Repeat(" ", 60) + "CALL 'TRAILER'.\r\n"
	got := parseCOBOL("fixed.cbl", src, false)
	if len(got) != 1 || got[0].name != "TAGGED" || len(got[0].refs) != 3 {
		t.Fatalf("%+v", got)
	}
	refs := got[0].refs
	if !refs[0].dynamic || refs[0].kind != "copy" || refs[1].kind != "continuation" || refs[1].line != 8 || !refs[1].dynamic || refs[2].name != "REAL" || refs[2].line != 9 {
		t.Fatalf("%+v", refs)
	}
}

func TestCOBOLSourceSwitchAndDirectiveLookalikes(t *testing.T) {
	src := "       PROGRAM-ID. APP.\nCHG001*>>SOURCE FORMAT FREE\nCHG002D    CALL 'BAD'.\nCHG003 >>SOURCE FORMAT IS FREE\nDISPLAY '>>SOURCE FIXED'.\n*> >>SOURCE FORMAT FIXED\nIF A  / B CALL 'FREE'.\n>>SOURCE FORMAT FIXED *> reset\nCHG004d    CALL 'BAD'.\n       CALL 'FIXED'.\n"
	got := parseCOBOL("switch.cbl", src, false)
	if len(got) != 1 || len(got[0].refs) != 2 || got[0].refs[0].name != "FREE" || got[0].refs[0].line != 7 || got[0].refs[1].name != "FIXED" {
		t.Fatalf("%+v", got)
	}
}

func TestCOBOLHeaderlessInputsAndQuotedText(t *testing.T) {
	src := "CHG002D    CALL 'DEBUG'.\nCHG003* CALL 'COMMENT'.\nIF A  / B CALL 'FREE'.\nCALL 'DIRECT'.\n" +
		"DISPLAY \"text \"\" CALL 'HIDDEN' \"\" text\". *> CALL 'COMMENT'.\n" +
		"       >>SOURCE FORMAT IS FIXED\nABCDEFd    CALL 'DEBUG'.\nABCDEF COPY REAL.\n"
	got := parseCOBOL("x.cpy", src, true)
	if len(got) != 1 || len(got[0].refs) != 3 || got[0].refs[0].name != "FREE" || got[0].refs[1].name != "DIRECT" || got[0].refs[2].name != "REAL" {
		t.Fatalf("%+v", got)
	}
}

func TestCOBOLContinuationBudget(t *testing.T) {
	got := parseCOBOL("x.cbl", "       PROGRAM-ID. A.\n"+strings.Repeat("CHG002-\n", maxFacts)+"       CALL 'EXCESS'.\n", false)
	if len(got) != 2 || got[1].kind != "limit" || len(got[0].refs) != maxFacts-1 {
		t.Fatal("continuations did not respect the observation limit")
	}
}
