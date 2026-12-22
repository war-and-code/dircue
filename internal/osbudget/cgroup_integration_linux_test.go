//go:build linux

package osbudget

import (
	"os"
	"testing"
)

// Explicit opt-in only: this test writes to the delegated cgroup supplied by
// the operator. It never runs during normal tests or on unsupported hosts.
func TestDelegatedCgroup(t *testing.T) {
	parent := os.Getenv("DIRCUE_CGROUP_TEST_PARENT")
	if parent == "" {
		t.Skip("set DIRCUE_CGROUP_TEST_PARENT to a delegated current cgroup")
	}
	s, err := Setup(Limits{Parent: parent, MemoryBytes: 512 << 20, CPUs: .5})
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.Close()
	if err != nil {
		t.Fatal(err)
	}
	if m.ReadIncomplete {
		t.Log("memory peak/events unavailable on this kernel")
	}
}
