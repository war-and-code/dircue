// Package dependencydelta compares saved static declarations, never resolved graphs.
package dependencydelta

type Limits struct {
	Rows        int
	OutputBytes int
	ValueBytes  int
}
type Declaration struct {
	Manifest   string `json:"manifest"`
	Ecosystem  string `json:"ecosystem"`
	Key        string `json:"key"`
	Coordinate string `json:"coordinate"`
	Version    string `json:"version,omitempty"`
	Scope      string `json:"scope,omitempty"`
	Condition  string `json:"condition,omitempty"`
	Optional   string `json:"optional,omitempty"`
	Type       string `json:"type,omitempty"`
	Classifier string `json:"classifier,omitempty"`
}
type Change struct {
	BaseValue Declaration `json:"base_value"`
	HeadValue Declaration `json:"head_value"`
}
type Signal struct {
	Code string `json:"code"`
	Path string `json:"path,omitempty"`
}
type Delta struct {
	Coverage          string        `json:"coverage"`
	Added             []Declaration `json:"added"`
	Removed           []Declaration `json:"removed"`
	Changed           []Change      `json:"changed"`
	StructuralChanges []Signal      `json:"structural_changes"`
	Reasons           []string      `json:"reasons"`
}

func empty() Delta {
	return Delta{Coverage: "complete", Added: []Declaration{}, Removed: []Declaration{}, Changed: []Change{}, StructuralChanges: []Signal{}, Reasons: []string{}}
}

// Unavailable records missing or incompatible observation scope without implying absence.
func Unavailable(reason string) Delta {
	d := empty()
	d.Coverage = "unavailable"
	d.Reasons = append(d.Reasons, reason)
	return d
}
