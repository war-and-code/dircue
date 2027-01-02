package osbudget

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"strconv"
	"strings"
)

type cgOps interface {
	Mkdir(string, os.FileMode) error
	WriteFile(string, []byte, os.FileMode) error
	ReadFile(string) ([]byte, error)
	Remove(string) error
	PID() int
	PageSize() int
}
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
	if l.Parent == "" || l.MemoryBytes < 0 || math.Signbit(l.CPUs) || math.IsNaN(l.CPUs) || l.CPUs > 1024 || l.MemoryBytes == 0 && l.CPUs == 0 {
		return nil, fmt.Errorf("%w: invalid or empty limits", ErrUnavailable)
	}
	// Restore to the exact original cgroup; an explicitly delegated ancestor
	// may host the child while the original cgroup remains separately populated.
	membership, err := ops.ReadFile("/proc/self/cgroup")
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read current cgroup", ErrUnavailable)
	}
	var current string
	var found bool
	for _, line := range strings.Split(string(membership), "\n") {
		if strings.HasPrefix(line, "0::") {
			if found {
				return nil, fmt.Errorf("%w: multiple current cgroups", ErrUnavailable)
			}
			current = strings.TrimPrefix(line, "0::")
			found = true
		}
	}
	if !path.IsAbs(current) || path.Clean(current) != current {
		return nil, fmt.Errorf("%w: invalid current cgroup", ErrUnavailable)
	}
	// The common unified mount must match the process membership. Alternate mount
	// layouts are deliberately unsupported rather than guessed.
	const mount = "/sys/fs/cgroup"
	parent := strings.TrimRight(l.Parent, "/")
	if path.Clean(parent) != parent || (parent != mount && !strings.HasPrefix(parent, mount+"/")) {
		return nil, fmt.Errorf("%w: invalid delegated parent", ErrUnavailable)
	}
	expected := path.Join(mount, current)
	if parent != expected && !strings.HasPrefix(expected, parent+"/") {
		return nil, fmt.Errorf("%w: current cgroup must lie under the delegated parent", ErrUnavailable)
	}
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, fmt.Errorf("%w: random name unavailable", ErrUnavailable)
	}
	child := path.Join(parent, "dircue-"+strconv.Itoa(ops.PID())+"-"+hex.EncodeToString(random[:]))
	if err := ops.Mkdir(child, 0755); err != nil {
		return nil, fmt.Errorf("%w: cannot create delegated child", ErrUnavailable)
	}
	cleanup := func(reason string) (Session, error) {
		if err := ops.Remove(child); err != nil {
			return nil, fmt.Errorf("%s: cannot remove delegated cgroup: %w", reason, err)
		}
		return nil, fmt.Errorf("%w: %s", ErrUnavailable, reason)
	}
	if l.MemoryBytes > 0 {
		pageSize := int64(ops.PageSize())
		if pageSize <= 0 || l.MemoryBytes < pageSize {
			return cleanup("memory limit below page size or page size unavailable")
		}
		value := strconv.FormatInt(l.MemoryBytes-l.MemoryBytes%pageSize, 10)
		if err := ops.WriteFile(path.Join(child, "memory.max"), []byte(value), 0644); err != nil {
			return cleanup("memory controller unavailable")
		}
		actual, err := ops.ReadFile(path.Join(child, "memory.max"))
		if err != nil || strings.TrimSpace(string(actual)) != value {
			return cleanup("memory limit could not be verified")
		}
	}
	if l.CPUs > 0 {
		// Check the scaled quota against the original request. Ceil alone
		// can add a microsecond to exact decimal inputs such as 0.07.
		quota := int64(l.CPUs * 100000)
		if float64(quota)/100000 < l.CPUs {
			quota++
		}
		if quota < 1000 {
			return cleanup("CPU quota below kernel minimum")
		}
		value := fmt.Sprintf("%d 100000", quota)
		if err := ops.WriteFile(path.Join(child, "cpu.max"), []byte(value), 0644); err != nil {
			return cleanup("CPU controller unavailable")
		}
		actual, err := ops.ReadFile(path.Join(child, "cpu.max"))
		if err != nil || strings.Join(strings.Fields(string(actual)), " ") != value {
			return cleanup("CPU limit could not be verified")
		}
	}
	if err := ops.WriteFile(path.Join(child, "cgroup.procs"), []byte(strconv.Itoa(ops.PID())), 0644); err != nil {
		return cleanup("cannot join delegated child")
	}
	members, e := ops.ReadFile(path.Join(child, "cgroup.procs"))
	if e != nil || !containsPID(string(members), ops.PID()) {
		if err := ops.WriteFile(path.Join(expected, "cgroup.procs"), []byte(strconv.Itoa(ops.PID())), 0644); err != nil {
			return nil, fmt.Errorf("cannot restore original cgroup after failed membership verification: %w", err)
		}
		return cleanup("cgroup membership could not be verified")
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
		peak, e := s.ops.ReadFile(path.Join(s.child, "memory.peak"))
		if e != nil {
			m.ReadIncomplete = true
		} else if n, err := strconv.ParseUint(strings.TrimSpace(string(peak)), 10, 64); err != nil {
			m.ReadIncomplete = true
		} else {
			m.MemoryPeak = n
		}
		events, e := s.ops.ReadFile(path.Join(s.child, "memory.events"))
		if e != nil {
			m.ReadIncomplete = true
		} else {
			var oom, kill bool
			for _, line := range strings.Split(string(events), "\n") {
				f := strings.Fields(line)
				if len(f) == 0 {
					continue
				}
				if len(f) != 2 {
					m.ReadIncomplete = true
					continue
				}
				v, e := strconv.ParseUint(f[1], 10, 64)
				if e != nil {
					m.ReadIncomplete = true
					continue
				}
				switch f[0] {
				case "oom":
					m.ReadIncomplete = m.ReadIncomplete || oom
					oom = true
					m.OOMEvents = v
				case "oom_kill":
					m.ReadIncomplete = m.ReadIncomplete || kill
					kill = true
					m.OOMKillEvents = v
				}
			}
			m.ReadIncomplete = m.ReadIncomplete || !oom || !kill
		}
	}
	move := s.ops.WriteFile(path.Join(s.parent, "cgroup.procs"), []byte(strconv.Itoa(s.ops.PID())), 0644)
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
