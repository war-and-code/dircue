package resolution

import "github.com/war-and-code/dircue/internal/resolutionrules"

// AdapterFile is a bounded, selected-source observation. Only complete
// inputs carry data. Adapters must not reopen a path on the host.
type AdapterFile struct {
	Path, SHA256, Status string
	Data                 []byte
}

// AdapterLimits records the traversal allowance and the first omitted path
// in each lexical prefix. An unselected path beyond a cutoff might exist.
type AdapterLimits struct {
	Work                           int
	FirstOmitted, FirstOmittedText string
}

func (l AdapterLimits) missingStatus(name string) string {
	cutoff := l.FirstOmitted
	if text, root := resolutionrules.RequirementsPath(name); text && !root {
		cutoff = l.FirstOmittedText
	}
	if cutoff != "" && name >= cutoff {
		return "adapter_limit"
	}
	return "missing"
}
