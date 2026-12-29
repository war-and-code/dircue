package osbudget

import (
	"errors"
	"os"
	"path"
	"strings"
	"testing"
)

type fakeOps struct {
	files  map[string][]byte
	dir    string
	fail   string
	writes []string
}

func (f *fakeOps) Mkdir(p string, _ os.FileMode) error { f.dir = p; return nil }
func (f *fakeOps) WriteFile(p string, b []byte, _ os.FileMode) error {
	f.writes = append(f.writes, p)
	if strings.HasSuffix(p, f.fail) && f.fail != "" {
		return errors.New("denied")
	}
	f.files[p] = append([]byte(nil), b...)
	return nil
}
func (f *fakeOps) ReadFile(p string) ([]byte, error) {
	if p == "/proc/self/cgroup" {
		return []byte("0::/user.slice/test\n"), nil
	}
	v, ok := f.files[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	return v, nil
}
func (f *fakeOps) Remove(p string) error {
	if p != f.dir {
		return errors.New("bad path")
	}
	return nil
}
func (*fakeOps) PID() int { return 42 }
func TestBoundedCgroupTransaction(t *testing.T) {
	parent := "/sys/fs/cgroup/user.slice/test"
	fake := &fakeOps{files: map[string][]byte{}}
	s, e := setup(fake, Limits{Parent: parent, MemoryBytes: 512 << 20, CPUs: .5})
	if e != nil {
		t.Fatal(e)
	}
	if s.Backend() != "cgroup_v2" || string(fake.files[path.Join(fake.dir, "cpu.max")]) != "50000 100000" {
		t.Fatal(fake.files)
	}
	fake.files[path.Join(fake.dir, "memory.peak")] = []byte("123\n")
	fake.files[path.Join(fake.dir, "memory.events")] = []byte("oom 2\noom_kill 1\n")
	m, e := s.Close()
	if e != nil || m.MemoryPeak != 123 || m.OOMEvents != 2 || m.OOMKillEvents != 1 {
		t.Fatalf("%+v %v", m, e)
	}
	if fake.writes[len(fake.writes)-1] != path.Join(parent, "cgroup.procs") {
		t.Fatal(fake.writes)
	}
}
func TestCgroupFailureDoesNotJoin(t *testing.T) {
	fake := &fakeOps{files: map[string][]byte{}, fail: "cpu.max"}
	_, e := setup(fake, Limits{Parent: "/sys/fs/cgroup/user.slice/test", CPUs: 1})
	if !errors.Is(e, ErrUnavailable) {
		t.Fatal(e)
	}
	for _, p := range fake.writes {
		if strings.HasSuffix(p, "cgroup.procs") {
			t.Fatal("joined despite failed controller")
		}
	}
	if _, e := setup(fake, Limits{Parent: "/outside", CPUs: 1}); !errors.Is(e, ErrUnavailable) {
		t.Fatal(e)
	}
}

func TestCPUQuotaRoundsUpWithoutDecimalDrift(t *testing.T) {
	for _, tc := range []struct {
		cpus float64
		want string
	}{{0.07, "7000 100000"}, {0.070001, "7001 100000"}, {0.29, "29000 100000"}} {
		f := newScripted()
		s, err := setup(f, Limits{Parent: testParent, CPUs: tc.cpus})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if got := string(f.files[f.dir+"/cpu.max"]); got != tc.want {
			t.Fatalf("cpu.max for %g: got %q, want %q", tc.cpus, got, tc.want)
		}
	}
}
