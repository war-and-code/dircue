//go:build linux

package osbudget

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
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
	// Fault fresh anonymous pages after joining. Existing heap pages may
	// still be charged to the original cgroup even when reused here.
	const size = 8 << 20
	pages, allocErr := unix.Mmap(-1, 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_ANON|unix.MAP_PRIVATE)
	if allocErr == nil {
		defer unix.Munmap(pages)
		for i := 0; i < len(pages); i += os.Getpagesize() {
			pages[i] = 1
		}
	}
	m, err := s.Close()
	if err != nil {
		t.Fatal(err)
	}
	if allocErr != nil {
		t.Fatal(allocErr)
	}
	if m.OOMEvents != 0 || m.OOMKillEvents != 0 {
		t.Fatalf("unexpected OOM: %+v", m)
	}
	if m.ReadIncomplete {
		t.Logf("memory peak/events incomplete on this kernel: %+v", m)
	} else if m.MemoryPeak < size {
		t.Fatalf("peak below test allocation: %+v", m)
	}
}
