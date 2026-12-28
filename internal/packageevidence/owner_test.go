package packageevidence

import "testing"

func TestOwnerIndexNearestAndAmbiguous(t *testing.T) {
	idx := OwnerIndex{}
	idx.Add(".", "root")
	idx.Add("a", "a")
	idx.Add("a", "a")
	if id, found := idx.Lookup("a/file"); !found || id != "a" {
		t.Fatalf("owner = %q, %v", id, found)
	}
	idx.Add("a", "b")
	idx.Add("a", "a")
	if id, found := idx.Lookup("a/file"); !found || id != "" {
		t.Fatalf("ambiguous = %q, %v", id, found)
	}
	if id, found := idx.Lookup("elsewhere/file"); !found || id != "root" {
		t.Fatalf("root = %q, %v", id, found)
	}
	if id, found := (OwnerIndex{}).Lookup("a/file"); found || id != "" {
		t.Fatalf("missing = %q, %v", id, found)
	}
}
