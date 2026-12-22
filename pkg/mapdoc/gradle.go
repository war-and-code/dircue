package mapdoc

// GradleDependency preserves a source declaration, not an evaluated dependency.
type GradleDependency struct {
	Configuration string `json:"configuration"`
	Kind          string `json:"kind"`
	Value         string `json:"value"`
	Evidence      string `json:"evidence"`
	State         string `json:"state"`
}
