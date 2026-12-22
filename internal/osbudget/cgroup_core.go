package osbudget

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type cgOps interface {
	Mkdir(string, os.FileMode) error
	WriteFile(string, []byte, os.FileMode) error
	ReadFile(string) ([]byte, error)
	Remove(string) error
	PID() int
}
type nativeOps struct{}

func (nativeOps) Mkdir(p string, m os.FileMode) error               { return os.Mkdir(p, m) }
func (nativeOps) WriteFile(p string, b []byte, m os.FileMode) error { return os.WriteFile(p, b, m) }
func (nativeOps) ReadFile(p string) ([]byte, error)                 { return os.ReadFile(p) }
func (nativeOps) Remove(p string) error                             { return os.Remove(p) }
func (nativeOps) PID() int                                          { return os.Getpid() }

type session struct {
	ops           cgOps
	parent, child string
	closed        bool
	memory        bool
}

func (*session) Backend() string { return "cgroup_v2" }

// Setup requires a caller-selected delegated cgroup v2 parent. It never enables
// controllers or alters parent limits; it creates one child and moves this
// process only after all requested controller writes have succeeded.
func setup(ops cgOps, l Limits) (Session, error) {
	if l.Parent == "" || l.MemoryBytes < 0 || l.CPUs < 0 || math.IsNaN(l.CPUs) || math.IsInf(l.CPUs, 0) || l.CPUs > 1024 || l.MemoryBytes == 0 && l.CPUs == 0 {
		return nil, fmt.Errorf("%w: invalid or empty limits", ErrUnavailable)
	}
	// Restore to the exact original cgroup; an explicitly delegated ancestor
	// may host the child while the original cgroup remains separately populated.
	membership, err := ops.ReadFile("/proc/self/cgroup")
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read current cgroup", ErrUnavailable)
	}
	var current string
	for _, line := range strings.Split(string(membership), "\n") {
		if strings.HasPrefix(line, "0::") {
			current = strings.TrimPrefix(line, "0::")
			break
		}
	}
	if current == "" || !filepath.IsAbs(current) || filepath.Clean(current) != current {
		return nil, fmt.Errorf("%w: invalid current cgroup", ErrUnavailable)
	}
	// The common unified mount must match the process membership. Alternate mount
	// layouts are deliberately unsupported rather than guessed.
	expected := filepath.Join("/sys/fs/cgroup", current)
	rel, err := filepath.Rel(filepath.Clean(l.Parent), filepath.Clean(expected))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, fmt.Errorf("%w: current cgroup must lie under the delegated parent", ErrUnavailable)
	}
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, fmt.Errorf("%w: random name unavailable", ErrUnavailable)
	}
	child := filepath.Join(l.Parent, "dircue-"+strconv.Itoa(ops.PID())+"-"+hex.EncodeToString(random[:]))
	if err := ops.Mkdir(child, 0755); err != nil {
		return nil, fmt.Errorf("%w: cannot create delegated child", ErrUnavailable)
	}
	cleanup := func(err error) (Session, error) {
		_ = ops.Remove(child)
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if l.MemoryBytes > 0 {
		value := strconv.FormatInt(l.MemoryBytes, 10)
		if err := ops.WriteFile(filepath.Join(child, "memory.max"), []byte(value), 0644); err != nil {
			return cleanup(errors.New("memory controller unavailable"))
		}
		actual, err := ops.ReadFile(filepath.Join(child, "memory.max"))
		if err != nil || strings.TrimSpace(string(actual)) != value {
			return cleanup(errors.New("memory limit could not be verified"))
		}
	}
	if l.CPUs > 0 {
		quota := int64(math.Ceil(l.CPUs * 100000))
		if quota < 1000 {
			return cleanup(errors.New("CPU quota below kernel minimum"))
		}
		value := fmt.Sprintf("%d 100000", quota)
		if err := ops.WriteFile(filepath.Join(child, "cpu.max"), []byte(value), 0644); err != nil {
			return cleanup(errors.New("CPU controller unavailable"))
		}
		actual, err := ops.ReadFile(filepath.Join(child, "cpu.max"))
		if err != nil || strings.Join(strings.Fields(string(actual)), " ") != value {
			return cleanup(errors.New("CPU limit could not be verified"))
		}
	}
	if err := ops.WriteFile(filepath.Join(child, "cgroup.procs"), []byte(strconv.Itoa(ops.PID())), 0644); err != nil {
		return cleanup(errors.New("cannot join delegated child"))
	}
	members, e := ops.ReadFile(filepath.Join(child, "cgroup.procs"))
	if e != nil || !containsPID(string(members), ops.PID()) {
		_ = ops.WriteFile(filepath.Join(expected, "cgroup.procs"), []byte(strconv.Itoa(ops.PID())), 0644)
		return cleanup(errors.New("cgroup membership could not be verified"))
	}
	return &session{ops: ops, parent: expected, child: child, memory: l.MemoryBytes > 0}, nil
}
func (s *session) Close() (Measurements, error) {
	if s.closed {
		return Measurements{}, nil
	}
	s.closed = true
	m := Measurements{}
	if s.memory {
		peak, e := s.ops.ReadFile(filepath.Join(s.child, "memory.peak"))
		if e != nil {
			m.ReadIncomplete = true
		} else if m.MemoryPeak, e = strconv.ParseUint(strings.TrimSpace(string(peak)), 10, 64); e != nil {
			m.ReadIncomplete = true
		}
		events, e := s.ops.ReadFile(filepath.Join(s.child, "memory.events"))
		if e != nil {
			m.ReadIncomplete = true
		} else {
			for _, line := range strings.Split(string(events), "\n") {
				f := strings.Fields(line)
				if len(f) != 2 {
					continue
				}
				v, e := strconv.ParseUint(f[1], 10, 64)
				if e != nil {
					m.ReadIncomplete = true
					continue
				}
				switch f[0] {
				case "oom":
					m.OOMEvents = v
				case "oom_kill":
					m.OOMKillEvents = v
				}
			}
		}
	}
	move := s.ops.WriteFile(filepath.Join(s.parent, "cgroup.procs"), []byte(strconv.Itoa(s.ops.PID())), 0644)
	if move != nil {
		return m, errors.New("cannot restore original cgroup")
	}
	if err := s.ops.Remove(s.child); err != nil {
		return m, errors.New("cannot remove delegated cgroup")
	}
	return m, nil
}

func containsPID(value string, pid int) bool {
	wanted := strconv.Itoa(pid)
	for _, s := range strings.Fields(value) {
		if s == wanted {
			return true
		}
	}
	return false
}
