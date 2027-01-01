package resolution

import (
	"path"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/ecosystems"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// catalogPlans groups the manifests of package managers that have no ownership
// rules of their own. Each directory is one project. The reader checks for
// declared dependencies and a lockfile but models nothing else, so the inputs
// are always partial.
func (a *adapterInventory) catalogPlans() []*adapterPlan {
	var plans []*adapterPlan
	byProject := map[string]*adapterPlan{}
	a.projects = map[string]bool{}
	a.catalog = map[string]catalogManifest{}
	names := map[string][]string{}
	for _, name := range a.paths {
		dir := path.Dir(name)
		names[dir] = append(names[dir], name)
		for _, match := range ecosystems.Find(name) {
			m, f := match.Manager, a.files[name]
			if match.Role != ecosystems.Manifest || m.Dedicated {
				continue
			}
			if m.Ambiguous() && f.Status != "complete" {
				// Another tool can use the same name. Leave the file unassigned.
				continue
			}
			key := m.ID + ":" + dir
			if f.Status == "complete" {
				c := readCatalog(m, name, f.Data)
				if c.unrelated {
					a.ignored[name] = true
				}
				if c.unrelated || c.unconfirmed {
					continue
				}
				a.catalog[m.ID+":"+name] = c
			}
			a.projects[key] = true
			if m.PerFile {
				key = m.ID + ":" + name
			}
			p := byProject[key]
			if p == nil {
				p = a.newPlan(m.ID, name)
				p.unit.Coverage.LocalMembership = "partial"
				a.partial(p, "manifest_semantics_unmodeled")
				byProject[key] = p
				plans = append(plans, p)
			} else {
				p.unit.Members = append(p.unit.Members, name)
			}
			a.add(p, name, "manifest")
		}
	}
	for _, p := range plans {
		if a.limited {
			break
		}
		m := ecosystems.ByID(p.unit.Ecosystem)
		for _, l := range m.Locks {
			role := "lockfile"
			if l.Partial {
				role = "additional-lockfile"
			}
			target := ecosystems.LockPath(l, p.root())
			if !strings.Contains(target, "*") {
				a.adopt(p, target, role)
				continue
			}
			for _, name := range names[path.Dir(target)] {
				if ecosystems.MatchPath(target, name) {
					a.adopt(p, name, role)
				}
			}
		}
		for _, c := range m.Settings {
			if c.File != "" {
				a.optional(p, path.Join(p.unit.Root, c.File), "manager-config")
			}
		}
		for name, roles := range p.inputs {
			if roles["lockfile"] {
				a.lockUsers[name]++
			}
		}
	}
	return plans
}

// catalogLock applies the shared rules to one project.
func (a *adapterInventory) catalogLock(p *adapterPlan, m *ecosystems.Manager) lockEvidence {
	e := lockEvidence{manager: m.ID, support: m.Support}
	slot := lockSlot{needs: dependenciesNone}
	for _, name := range p.unit.Members {
		c, ok := a.catalog[m.ID+":"+name]
		if !ok && len(m.Settings) > 0 {
			e.question("lockfile_settings_uninspected")
		}
		slot.needs = widen(slot.needs, c.needs)
		if c.off {
			e.disable()
		}
		if c.moved {
			e.relocate()
		}
		if c.movable {
			e.question("lockfile_location_configured")
		}
		if c.unresolved {
			e.question("lockfile_settings_unresolved")
		}
	}
	for _, l := range m.Locks {
		if l.Expected {
			slot.expected = append(slot.expected, ecosystems.LockPath(l, p.root()))
		}
	}
	for name, roles := range p.inputs {
		if !roles["lockfile"] {
			continue
		}
		e.see(&slot, a.files[name])
		if m.PerFile && a.lockUsers[name] > 1 {
			// Nothing says which of these manifests the file was made from.
			e.remark("lockfile_association_unresolved")
		}
	}
	e.slots = []lockSlot{slot}
	for _, c := range m.Settings {
		if c.File == "" {
			continue
		}
		name := path.Join(p.unit.Root, c.File)
		switch text, ok := a.text(name); {
		case !ok && a.has(name):
			e.question("lockfile_settings_uninspected")
		case !c.Match.MatchString(text):
		case c.Off:
			e.disable()
		default:
			e.question("lockfile_location_configured")
		}
	}
	if !m.Single && a.above(m.ID, p.unit.Root, func(dir string) bool { return a.projects[m.ID+":"+dir] }) {
		e.doubt("ancestor_project")
	}
	for _, id := range m.Unless {
		if a.projects[id+":"+p.unit.Root] || a.above(id, p.unit.Root, func(dir string) bool { return a.projects[id+":"+dir] }) {
			e.doubt("other_manager_project")
		}
	}
	return e
}

// root is the manifest that names the unit.
func (p *adapterPlan) root() string {
	return strings.TrimPrefix(p.unit.ID, p.unit.Ecosystem+":")
}

// adopt adds a lockfile when it exists, even if another group selected it. It
// reports whether the file is now an input.
func (a *adapterInventory) adopt(p *adapterPlan, name, role string) bool {
	if !a.has(name) {
		f, ok := a.shared[name]
		if !ok {
			return false
		}
		a.files[name] = a.limits.verified(f)
	}
	a.add(p, name, role)
	return p.inputs[name] != nil
}

func (a *adapterInventory) has(name string) bool { _, ok := a.files[name]; return ok }

func (a *adapterInventory) text(name string) (string, bool) {
	f, ok := a.files[name]
	return string(f.Data), ok && f.Status == "complete"
}

// above reports whether found holds for any strict ancestor of dir. Results
// are kept per question, so a deep tree costs one step for each directory. An
// exhausted allowance answers yes, which can only add a doubt.
func (a *adapterInventory) above(question, dir string, found func(string) bool) bool {
	known := a.enclosed[question]
	if known == nil {
		known = map[string]bool{}
		if a.enclosed == nil {
			a.enclosed = map[string]map[string]bool{}
		}
		a.enclosed[question] = known
	}
	var visited []string
	result := false
	for ; dir != "."; dir = path.Dir(dir) {
		if answer, ok := known[dir]; ok {
			result = answer
			break
		}
		visited = append(visited, dir)
		if a.lockWork--; a.lockWork < 0 || found(path.Dir(dir)) {
			result = true
			break
		}
	}
	for _, d := range visited {
		known[d] = result
	}
	return result
}

// lockfileAllowed charges an observation to its own allowance. Lockfile
// reporting never makes the rest of an inventory partial.
func (a *adapterInventory) lockfileAllowed(o *mapdoc.ResolutionLockfile) bool {
	size := 256
	for _, values := range [][]string{o.Paths, o.ExpectedPaths, o.Reasons} {
		for _, s := range values {
			size += len(s) + 8
		}
	}
	a.lockText -= size
	return a.lockText >= 0 && a.lockWork >= 0
}
