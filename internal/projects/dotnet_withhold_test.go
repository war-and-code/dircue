package projects

import "testing"

func TestWithheldReferenceStaysUnresolved(t *testing.T) {
	d := ParseDotnet("a/A.csproj", []byte(`<Project><Import Project="https://u:p@h/a.props" /><Import Project="b.props" Condition="'$(K)'=='https://u:p@h'" /></Project>`))
	refs := d.Projects[0].References
	if len(refs) != 2 || refs[0].Value != withheldText || refs[0].State != "unresolved" || refs[0].Target != "" {
		t.Fatalf("references %+v", refs)
	}
	if refs[1].Target != "a/b.props" || refs[1].State != "conditional" || refs[1].Condition != withheldText {
		t.Errorf("conditional reference %+v", refs[1])
	}
	if len(d.Diagnostics) != 1 || d.Diagnostics[0].Code != "value-withheld" {
		t.Errorf("diagnostics %+v", d.Diagnostics)
	}
}
