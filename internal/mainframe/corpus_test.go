package mainframe

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// These two manually inspected, file-bounded slices are opt-in because their
// upstream source checkouts are not vendored. Labels cover program IDs, COPY,
// CALL, JOB and EXEC PGM/PROC declarations; DD facts are outside these slices.
func TestPinnedCorpusSlices(t *testing.T) {
	cases := []struct {
		name, env string
		files     []string
		want      []string
	}{
		{"CardDemo", "DIRCUE_CARDDEMO_144", []string{"app/cbl/CBACT01C.cbl", "app/cpy/CVACT01Y.cpy", "app/jcl/READACCT.jcl"}, []string{"app/cbl/CBACT01C.cbl:23:program:CBACT01C", "app/cbl/CBACT01C.cbl:89:copy:CVACT01Y", "app/cbl/CBACT01C.cbl:90:copy:CODATECN", "app/cbl/CBACT01C.cbl:231:call:COBDATFT", "app/cbl/CBACT01C.cbl:410:call:CEE3ABD", "app/jcl/READACCT.jcl:1:job:READACCT", "app/jcl/READACCT.jcl:22:pgm:IEFBR14", "app/jcl/READACCT.jcl:32:pgm:CBACT01C"}},
		{"IBM zopeneditor", "DIRCUE_ZOPEN_144", []string{"COBOL/SAM2.cbl", "COPYBOOK/TRANREC.cpy", "JCL/RUNPSAM1.jcl"}, []string{"COBOL/SAM2.cbl:25:program:SAM2", "COBOL/SAM2.cbl:44:copy:CUSTCOPY", "COBOL/SAM2.cbl:46:copy:TRANREC", "JCL/RUNPSAM1.jcl:1:job:ZDEPSM1", "JCL/RUNPSAM1.jcl:25:pgm:IEFBR14", "JCL/RUNPSAM1.jcl:35:pgm:IBMZPLI", "JCL/RUNPSAM1.jcl:46:pgm:IBMZPLI", "JCL/RUNPSAM1.jcl:59:pgm:IEWL", "JCL/RUNPSAM1.jcl:74:pgm:PSAM1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := os.Getenv(tc.env)
			if root == "" {
				t.Skip("set " + tc.env + " to pinned checkout")
			}
			got := []string{}
			for _, p := range tc.files {
				b, err := os.ReadFile(filepath.Join(root, p))
				if err != nil {
					t.Fatal(err)
				}
				for _, d := range parse(p, b) {
					if d.kind == "program" || d.kind == "job" {
						got = append(got, fmt.Sprintf("%s:%d:%s:%s", p, d.line, d.kind, d.name))
					}
					for _, r := range d.refs {
						if r.kind == "copy" || r.kind == "call" || r.kind == "pgm" || r.kind == "proc" {
							got = append(got, fmt.Sprintf("%s:%d:%s:%s", p, r.line, r.kind, r.name))
						}
					}
				}
			}
			sort.Strings(got)
			sort.Strings(tc.want)
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}
