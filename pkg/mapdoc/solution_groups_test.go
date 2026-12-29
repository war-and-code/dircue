package mapdoc

import "testing"

func TestSolutionGroupRejectsForgedMemberKind(t *testing.T) {
	g := SolutionGroup{Version: "1", Path: "App.sln", Status: "partial", Members: []SolutionMember{{Path: "Native.vcxproj", Kind: "other", Status: "observed"}}, Reasons: []string{"mixed_project_unmodeled"}}
	if err := validateSolutionGroups([]SolutionGroup{g}, nil); err == nil {
		t.Fatal("accepted C++ project with forged kind")
	}
}
