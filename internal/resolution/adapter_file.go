package resolution

import (
	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
)

const (
	DefaultAdapterFiles  = declarations.MaxDocuments
	MaxAdapterFiles      = 16384
	DefaultAdapterBytes  = 16 << 20
	MaxAdapterBytes      = 64 << 20
	DefaultLockfileBytes = 16 << 20
	MaxLockfileBytes     = 32 << 20
)

// AdapterFile is a bounded, selected-source observation. Only complete
// inputs carry data. Adapters must not reopen a path on the host.
type AdapterFile struct {
	Path, SHA256, Status string
	Data                 []byte
	PythonFacts          *declarations.PythonInputFacts
	lockReason           string
	nugetLock            *nugetLockObservation
	compact              bool
}

// AdapterLimits records the traversal allowance and the first omitted path
// in each lexical prefix. An unselected path beyond a cutoff might exist.
type AdapterLimits struct {
	Work, MaxFiles                 int
	MaxBytes, LockfileBytes        int64
	SourceIncomplete               bool
	Omitted                        map[string]string
	MigrationOmitted               map[string]map[string]bool
	FirstOmitted, FirstOmittedText string
}

func (l AdapterLimits) missingStatus(name string) string {
	cutoff := l.FirstOmitted
	if text, root := resolutionrules.RequirementsPath(name); text && !root && AdapterGroup(name) == "python" {
		cutoff = l.FirstOmittedText
	}
	if cutoff != "" && name >= cutoff {
		return "adapter_limit"
	}
	return "missing"
}

// Normalized bounds each independent inventory, including direct Go callers.
func (l AdapterLimits) Normalized() AdapterLimits {
	if l.Work <= 0 {
		l.Work = DefaultWork
	}
	l.Work = min(l.Work, MaxWork)
	if l.MaxFiles <= 0 {
		l.MaxFiles = DefaultAdapterFiles
	}
	l.MaxFiles = min(l.MaxFiles, MaxAdapterFiles)
	if l.MaxBytes <= 0 {
		l.MaxBytes = DefaultAdapterBytes
	}
	l.MaxBytes = min(l.MaxBytes, MaxAdapterBytes)
	if l.LockfileBytes <= 0 {
		l.LockfileBytes = DefaultLockfileBytes
	}
	l.LockfileBytes = min(l.LockfileBytes, MaxLockfileBytes)
	return l
}
