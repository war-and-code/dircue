package reconcilerules

import (
	"strings"

	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

type nugetEvidence struct {
	reference, central, source string
	uncertain                  bool
	locks                      map[lockTarget]lockEvidence
}

// anyRuntime indexes every group of a framework. It is not a valid runtime ID.
const anyRuntime = "*"

type lockTarget struct{ framework, runtime string }
type lockEvidence struct {
	stale, multiple bool
	resolved        string
}

// Index once per declaration. An unscoped comparison must agree with every
// applicable group; a scoped binding need not agree with sibling frameworks.
func (e *nugetEvidence) observe(l mapdoc.NuGetLink) {
	if l.ReferenceVersion != e.reference || l.CentralVersion != e.central || l.CentralPath != e.source ||
		l.State == "indeterminate" && l.Reason != "lock_evidence_unavailable" {
		e.uncertain = true
	}
	if l.State != "match" && l.State != "different" {
		return
	}
	if e.locks == nil {
		e.locks = make(map[lockTarget]lockEvidence)
	}
	framework, runtime, _ := strings.Cut(l.TargetGroup, "/")
	keys := []lockTarget{{}, {framework, anyRuntime}, {framework, runtime}}
	for _, key := range keys {
		s := e.locks[key]
		s.stale = s.stale || l.State == "different"
		if l.Resolved != "" {
			s.multiple = s.multiple || s.resolved != "" && s.resolved != l.Resolved
			s.resolved = l.Resolved
		}
		e.locks[key] = s
	}
}

// LockReason checks a reported package against known NuGet restore evidence.
// A matching lock cannot turn a minimum version request into an exact pin.
func (d Direct) LockReason(observed, framework, runtime string) string {
	if d.nuget == nil {
		return ""
	}
	// Without a runtime, every group of the framework must agree. With one,
	// its own group applies first and then the framework's shared group.
	keys := []lockTarget{{framework, anyRuntime}, {}}
	if runtime != "" {
		keys = []lockTarget{{framework, runtime}, {framework, ""}, {}}
	}
	var s lockEvidence
	for _, key := range keys {
		if found, ok := d.nuget.locks[key]; ok {
			s = found
			break
		}
	}
	if s.stale {
		return "nuget_lock_request_differs"
	}
	if s.multiple || s.resolved != "" && s.resolved != observed {
		return "nuget_lock_resolution_differs"
	}
	return ""
}

func (e *nugetEvidence) centralVersion(inputs map[string]mapdoc.ResolutionInput) string {
	if e == nil || e.uncertain || e.source == "" || e.reference != "" ||
		!resolutionrules.PlainNuGetVersion(e.central) || inputs[e.source].Status != "complete" {
		return ""
	}
	return e.central
}
