// Package osbudget provides opt-in cgroup v2 resource enforcement.
package osbudget

import "errors"

var ErrUnavailable = errors.New("cgroup v2 enforcement unavailable")

// Limits are applied to a dedicated delegated child cgroup.
type Limits struct {
	Parent      string
	MemoryBytes int64
	CPUs        float64
}
type Measurements struct {
	MemoryPeak     uint64 `json:"memory_peak_bytes,omitempty"`
	OOMEvents      uint64 `json:"oom_events,omitempty"`
	OOMKillEvents  uint64 `json:"oom_kill_events,omitempty"`
	ReadIncomplete bool   `json:"read_incomplete,omitempty"`
}

// Session describes an active limit; callers must close it to leave the cgroup.
type Session interface {
	Backend() string
	Close() (Measurements, error)
}
