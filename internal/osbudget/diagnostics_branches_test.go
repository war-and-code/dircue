package osbudget

import (
	"errors"
	"math"
	"os"
	"path"
	"strings"
	"testing"
)

type scriptedOps struct {
	fakeOps
	membership                     string
	readFail, writeFail, wrongRead string
	mkdirFail, removeFail          bool
	removed                        int
}

func (s *scriptedOps) Mkdir(p string, m os.FileMode) error {
	if s.mkdirFail {
		return errors.New("mkdir rejected")
	}
	return s.fakeOps.Mkdir(p, m)
}
func (s *scriptedOps) ReadFile(p string) ([]byte, error) {
	if p == "/proc/self/cgroup" {
		if s.readFail == "proc" {
			return nil, errors.New("denied")
		}
		if s.membership != "" {
			return []byte(s.membership), nil
		}
	}
	if s.readFail != "" && strings.HasSuffix(p, s.readFail) {
		return nil, errors.New("read rejected")
	}
	if s.wrongRead != "" && strings.HasSuffix(p, s.wrongRead) {
		return []byte("wrong"), nil
	}
	return s.fakeOps.ReadFile(p)
}
func (s *scriptedOps) WriteFile(p string, b []byte, m os.FileMode) error {
	if s.writeFail != "" && strings.HasSuffix(p, s.writeFail) {
		return errors.New("write rejected")
	}
	return s.fakeOps.WriteFile(p, b, m)
}
func (s *scriptedOps) Remove(p string) error {
	s.removed++
	if s.removeFail {
		return errors.New("remove rejected")
	}
	return s.fakeOps.Remove(p)
}
func newScripted() *scriptedOps {
	return &scriptedOps{fakeOps: fakeOps{files: map[string][]byte{}, pageSize: 4096}}
}

const testParent = "/sys/fs/cgroup/user.slice/test"

func TestSetupRejectsInvalidLimitsAndMembership(t *testing.T) {
	for _, limits := range []Limits{
		{},
		{Parent: testParent, MemoryBytes: -1},
		{Parent: testParent, CPUs: -1},
		{Parent: testParent, CPUs: math.Copysign(0, -1), MemoryBytes: 1 << 20},
		{Parent: testParent, CPUs: math.NaN()},
		{Parent: testParent, CPUs: math.Inf(1)},
		{Parent: testParent, CPUs: 1025},
		{Parent: "/elsewhere", CPUs: 1},
	} {
		s, e := setup(newScripted(), limits)
		if s != nil || !errors.Is(e, ErrUnavailable) {
			t.Fatalf("%+v: %v %v", limits, s, e)
		}
	}
	for _, member := range []string{"0::/user.slice/test\n0::/other\n", "0::relative\n", "0::/x/../escape\n", "5:cpu:/x\n", "0::/user.slice/test-other\n"} {
		f := newScripted()
		f.membership = member
		if _, e := setup(f, Limits{Parent: testParent, CPUs: 1}); !errors.Is(e, ErrUnavailable) {
			t.Fatalf("%q: %v", member, e)
		}
	}
	f := newScripted()
	f.readFail = "proc"
	if _, e := setup(f, Limits{Parent: testParent, CPUs: 1}); !errors.Is(e, ErrUnavailable) {
		t.Fatal(e)
	}
}
func TestSetupFailsClosedBeforeJoin(t *testing.T) {
	for _, tc := range []struct {
		name, read, write, wrong string
		mkdir                    bool
		limits                   Limits
	}{
		{"mkdir", "", "", "", true, Limits{Parent: testParent, CPUs: 1}},
		{"memory-write", "", "memory.max", "", false, Limits{Parent: testParent, MemoryBytes: 1 << 20}},
		{"memory-read", "memory.max", "", "", false, Limits{Parent: testParent, MemoryBytes: 1 << 20}},
		{"memory-mismatch", "", "", "memory.max", false, Limits{Parent: testParent, MemoryBytes: 1 << 20}},
		{"cpu-read", "cpu.max", "", "", false, Limits{Parent: testParent, CPUs: 1}},
		{"cpu-mismatch", "", "", "cpu.max", false, Limits{Parent: testParent, CPUs: 1}},
		{"quota-too-small", "", "", "", false, Limits{Parent: testParent, CPUs: .001}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScripted()
			f.readFail, f.writeFail, f.wrongRead, f.mkdirFail = tc.read, tc.write, tc.wrong, tc.mkdir
			if _, e := setup(f, tc.limits); !errors.Is(e, ErrUnavailable) {
				t.Fatalf("%v", e)
			}
			for _, p := range f.writes {
				if strings.HasSuffix(p, "cgroup.procs") {
					t.Fatalf("joined: %v", f.writes)
				}
			}
			if !tc.mkdir && f.removed != 1 {
				t.Fatalf("child not cleaned: %+v", f)
			}
		})
	}
}
func TestSetupVerifiesMembershipAndRestores(t *testing.T) {
	f := newScripted()
	f.wrongRead = "cgroup.procs"
	if _, e := setup(f, Limits{Parent: testParent, CPUs: 1}); !errors.Is(e, ErrUnavailable) {
		t.Fatal(e)
	}
	if f.removed != 1 || string(f.files[path.Join(testParent, "cgroup.procs")]) != "42" {
		t.Fatalf("missing rollback: %+v", f)
	}
	f = newScripted()
	f.writeFail = "cgroup.procs"
	if _, e := setup(f, Limits{Parent: testParent, CPUs: 1}); !errors.Is(e, ErrUnavailable) {
		t.Fatal(e)
	}
}
func TestSessionPartialMeasurementsAndCleanup(t *testing.T) {
	for _, tc := range []struct {
		name, peak, events string
		wantIncomplete     bool
	}{{"missing", "", "", true}, {"bad peak", "x", "oom 0\noom_kill 0\n", true}, {"bad event", "9", "oom x\n", true}, {"valid", "123", "oom 1\noom_kill 2\n", false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScripted()
			s, e := setup(f, Limits{Parent: testParent, MemoryBytes: 1 << 20})
			if e != nil {
				t.Fatal(e)
			}
			if tc.peak != "" {
				f.files[path.Join(f.dir, "memory.peak")] = []byte(tc.peak)
			}
			if tc.events != "" {
				f.files[path.Join(f.dir, "memory.events")] = []byte(tc.events)
			}
			m, e := s.Close()
			if e != nil || m.ReadIncomplete != tc.wantIncomplete {
				t.Fatalf("%+v %v", m, e)
			}
			if _, e = s.Close(); e != nil {
				t.Fatal(e)
			}
		})
	}
	for _, remove := range []bool{false, true} {
		f := newScripted()
		s, e := setup(f, Limits{Parent: testParent, CPUs: 1})
		if e != nil {
			t.Fatal(e)
		}
		if remove {
			f.removeFail = true
		} else {
			f.writeFail = "cgroup.procs"
		}
		if _, e = s.Close(); e == nil {
			t.Fatal("cleanup failure ignored")
		}
	}
}

func TestMemoryEventsRequireBothValidOOMCounters(t *testing.T) {
	for _, events := range []string{"", "oom 0\noom_kill 0\noom_kill\n", "oom 2\noom 3\noom_kill 0\n", "low 2\n", "oom 1\n", "oom_kill 1\n", "oom not-a-number\noom_kill 0\n", "oom 0\noom_kill not-a-number\n", "oom 0\noom_kill\n"} {
		t.Run(strings.ReplaceAll(events, "\n", "_"), func(t *testing.T) {
			f := newScripted()
			s, e := setup(f, Limits{Parent: testParent, MemoryBytes: 1 << 20})
			if e != nil {
				t.Fatal(e)
			}
			f.files[path.Join(f.dir, "memory.peak")] = []byte("100\n")
			f.files[path.Join(f.dir, "memory.events")] = []byte(events)
			m, e := s.Close()
			if e != nil || !m.ReadIncomplete {
				t.Fatalf("events %q: %+v %v", events, m, e)
			}
		})
	}
}

func TestDelegationRequiresCleanCgroupPaths(t *testing.T) {
	for _, parent := range []string{"/", "/sys/fs", "/sys/fs/cgroup/other/../user.slice", "relative"} {
		f := newScripted()
		if _, err := setup(f, Limits{Parent: parent, CPUs: 1}); !errors.Is(err, ErrUnavailable) || f.dir != "" {
			t.Fatalf("unexpected setup under %q: %v", parent, err)
		}
	}
	f := newScripted()
	s, err := setup(f, Limits{Parent: "/sys/fs/cgroup/user.slice/", CPUs: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Close(); err != nil || string(f.files[testParent+"/cgroup.procs"]) != "42" {
		t.Fatalf("failed to return to original group: %v", err)
	}
}

func TestRollbackFailurePreventsCooperativeFallback(t *testing.T) {
	for _, fail := range []string{"cpu.max", "cgroup.procs"} {
		f := newScripted()
		f.wrongRead, f.removeFail = fail, true
		if _, err := setup(f, Limits{Parent: testParent, CPUs: 1}); err == nil || errors.Is(err, ErrUnavailable) || f.removed != 1 {
			t.Fatalf("silent cleanup failure at %s: %v", fail, err)
		}
	}
}

func TestOverflowPeakIsNotReported(t *testing.T) {
	f := newScripted()
	s, err := setup(f, Limits{Parent: testParent, MemoryBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	f.files[f.dir+"/memory.peak"] = []byte("18446744073709551616")
	f.files[f.dir+"/memory.events"] = []byte("oom 0\noom_kill 0\n")
	m, err := s.Close()
	if err != nil || !m.ReadIncomplete || m.MemoryPeak != 0 {
		t.Fatalf("%+v %v", m, err)
	}
}
