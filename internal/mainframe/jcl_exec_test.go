package mainframe

import "testing"

func TestJCLExecPositionalProcedureAndComments(t *testing.T) {
	cases := []struct {
		tail, kind, name string
		dynamic          bool
	}{
		{"myproc2\tINLINE JCL COMMENT", "proc", "MYPROC2", false},
		{"PROC = myproc,PARM=X", "proc", "MYPROC", false},
		{"PGM = prog1\tINLINE COMMENT", "pgm", "PROG1", false},
		{"PROC=&SYMBOL comment", "proc", "", true},
		{"PGM=&SYMBOL comment", "pgm", "", true},
		{"PARM = X", "proc", "", true},
		{"MYPROC comment text", "proc", "MYPROC", false},
		{"MYPROC,PARM='hello world' comment", "proc", "MYPROC", false},
		{"MYPROC comment PGM=FAKE", "proc", "MYPROC", false},
		{"MYPROC comment PROC=FAKE", "proc", "MYPROC", false},
		{"&SYM comment", "proc", "", true},
		{"PARM=VALUE comment PGM=FAKE", "proc", "", true},
		{"PGM=REAL comment PROC=FAKE", "pgm", "REAL", false},
		{"PROC=REAL comment PGM=FAKE", "proc", "REAL", false},
	}
	for _, tc := range cases {
		t.Run(tc.tail, func(t *testing.T) {
			ds := parseJCL("x.jcl", "//JOB JOB X\n//STEP EXEC "+tc.tail+"\n")
			if len(ds) != 2 || len(ds[1].refs) != 2 {
				t.Fatalf("declarations: %#v", ds)
			}
			r := ds[1].refs[1]
			if r.kind != tc.kind || r.name != tc.name || r.dynamic != tc.dynamic {
				t.Errorf("got %#v; want kind=%s name=%s dynamic=%v", r, tc.kind, tc.name, tc.dynamic)
			}
		})
	}
}
