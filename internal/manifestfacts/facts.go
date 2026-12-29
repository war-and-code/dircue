// Package manifestfacts captures bounded structural hashes and safe literal catalog evidence.
package manifestfacts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
)

const Version = "3"
const MaxFiles = 16384
const MaxOrderTokens = 65536

type Report struct {
	Version   string `json:"version"`
	Files     []File `json:"files"`
	Truncated bool   `json:"truncated,omitempty"`
}
type File struct {
	Path              string         `json:"path"`
	Status            string         `json:"status"`
	SHA256            string         `json:"sha256,omitempty"`
	RemainderSHA256   string         `json:"remainder_sha256,omitempty"`
	OrderSHA256       string         `json:"order_sha256,omitempty"`
	ExclusionsSHA256  string         `json:"exclusions_sha256,omitempty"`
	IndirectionSHA256 string         `json:"indirection_sha256,omitempty"`
	ProfilesSHA256    string         `json:"profiles_sha256,omitempty"`
	ImportsSHA256     string         `json:"imports_sha256,omitempty"`
	Order             []string       `json:"order,omitempty"`
	Unmodeled         bool           `json:"unmodeled,omitempty"`
	CatalogStatus     string         `json:"catalog_status,omitempty"`
	CatalogEntries    []CatalogEntry `json:"catalog_entries,omitempty"`
}

func New() *Collector { return &Collector{} }

// Collector is safe for concurrent selected readers. Duplicate observations with
// different content are retained as changed, never arbitrarily chosen.
type Collector struct {
	mu             sync.Mutex
	files          map[string]File
	truncated      bool
	orderTokens    int
	orderLimited   bool
	catalogBytes   int
	catalogLimited bool
}

func (c *Collector) Observe(name, status string, data []byte) {
	if c == nil || name == "" || len(name) > 4096 {
		return
	}
	f := File{Path: name, Status: status}
	if status == "complete" {
		f.SHA256 = digest(data)
		switch path.Base(name) {
		case "pom.xml":
			detail := mavenDetails(data)
			f.RemainderSHA256, f.OrderSHA256 = detail.RemainderSHA256, detail.OrderSHA256
			f.ExclusionsSHA256, f.IndirectionSHA256, f.ProfilesSHA256, f.ImportsSHA256 = detail.ExclusionsSHA256, detail.IndirectionSHA256, detail.ProfilesSHA256, detail.ImportsSHA256
			f.Order = detail.Order
			f.Unmodeled = detail.Unmodeled
		case "package.json":
			f.RemainderSHA256, f.OrderSHA256 = npm(data)
		case "libs.versions.toml":
			f.observeCatalog(data)
		case "go.mod":
			f.RemainderSHA256, f.OrderSHA256 = gomod(data)
		case "Cargo.toml":
			f.RemainderSHA256, f.OrderSHA256 = cargo(data)
		default:
			lower := strings.ToLower(path.Base(name))
			_, requirementsRoot := resolutionrules.RequirementsPath(name)
			switch {
			case resolutionrules.NuGetXMLInput(name):
				f.observeNuGet(data)
			case requirementsRoot:
				f.RemainderSHA256, f.OrderSHA256, f.Order = requirements(data)
			case lower == "build.gradle" || lower == "build.gradle.kts":
				f.RemainderSHA256, f.OrderSHA256, f.Order = gradle(data)
			}

		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.truncated {
		return
	}
	if c.files == nil {
		c.files = map[string]File{}
	}
	if old, ok := c.files[name]; ok {
		if old.Status != f.Status || old.SHA256 != f.SHA256 {
			c.files[name] = File{Path: name, Status: "changed"}
			// The first observation's resource cost depends on read order.
			// Discard the affected aggregate evidence on conflict so later
			// budget decisions cannot depend on which bytes arrived first.
			if len(old.Order) > 0 || len(f.Order) > 0 {
				c.discardOrder()
			}
			if path.Base(name) == "libs.versions.toml" {
				c.discardCatalog()
			}
		}
		return
	}
	if len(c.files) >= MaxFiles {
		c.truncated = true
		c.files = nil
		return
	}
	if c.orderLimited {
		f.Order = nil
	} else if c.orderTokens+len(f.Order) > MaxOrderTokens {
		c.discardOrder()
		f.Order = nil
	} else {
		c.orderTokens += len(f.Order)
	}
	cost := catalogCost(f.CatalogEntries)
	if c.catalogLimited {
		if f.CatalogStatus != "" {
			f.CatalogEntries = nil
			f.CatalogStatus = "partial"
		}
	} else if c.catalogBytes+cost > MaxCatalogBytes {
		c.discardCatalog()
		f.CatalogEntries = nil
		if f.CatalogStatus != "" {
			f.CatalogStatus = "partial"
		}
	} else {
		c.catalogBytes += cost
	}
	c.files[name] = f
}

// Caller holds c.mu.
func (c *Collector) discardOrder() {
	if c.orderLimited {
		return
	}
	c.orderLimited = true
	for key, f := range c.files {
		f.Order = nil
		c.files[key] = f
	}
}

// Caller holds c.mu.
func (c *Collector) discardCatalog() {
	if c.catalogLimited {
		return
	}
	c.catalogLimited = true
	for key, f := range c.files {
		if f.CatalogStatus != "" {
			f.CatalogEntries = nil
			f.CatalogStatus = "partial"
			c.files[key] = f
		}
	}
}
func (c *Collector) Result() *Report {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	r := &Report{Version: Version, Files: make([]File, 0, len(c.files)), Truncated: c.truncated}
	for _, f := range c.files {
		r.Files = append(r.Files, f)
	}
	slices.SortFunc(r.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return r
}
func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

type element struct {
	XMLName  xml.Name
	Attr     []xml.Attr `xml:",any,attr"`
	Content  []byte     `xml:",chardata"`
	Children []element  `xml:",any"`
}

func orderDigest(order []string) string {
	b, _ := json.Marshal(order)
	return digest(b)
}

var emptyOrderDigest = orderDigest(nil)

// HasOrder distinguishes an empty declaration list from a capped list whose
// whole-order digest survived but whose per-declaration tokens did not.
func (f File) HasOrder() bool {
	return len(f.Order) > 0 || f.OrderSHA256 == emptyOrderDigest
}

func orderedFacts(remainder []byte, order []string) (string, string, []string) {
	if len(order) > 128 {
		// A capped sequence can still establish that the overall order differs.
		return digest(remainder), orderDigest(order), nil
	}
	for i, identity := range order {
		order[i] = digest([]byte(identity))
	}
	return digest(remainder), orderDigest(order), order
}

// mavenTree separates ordinary direct declarations from the remaining
// project model. Exclusions and indirection have independent hashes.
func mavenTree(root element) (string, string, []string) {
	var order []string
	var walk func(*element, int, string) bool
	walk = func(e *element, depth int, parent string) bool {
		if depth == 2 && parent == "dependencies" && e.XMLName.Local == "dependency" {
			vals := map[string]string{}
			for _, ch := range e.Children {
				switch ch.XMLName.Local {
				case "groupId", "artifactId", "version", "scope", "type", "classifier", "optional":
					if _, seen := vals[ch.XMLName.Local]; seen || len(ch.Children) > 0 || len(ch.Attr) > 0 {
						return false
					}
					v := strings.TrimSpace(string(ch.Content))
					if strings.ContainsAny(v, "$@{}") && ch.XMLName.Local != "version" {
						return false
					}
					vals[ch.XMLName.Local] = v
				case "exclusions":
					// Retained independently in exclusions_sha256.
				default:
					return false
				}
			}
			g, a := vals["groupId"], vals["artifactId"]
			if g == "" || a == "" || strings.ContainsAny(g+a, "$@{}") || len(e.Attr) > 0 {
				return false
			}
			typ := vals["type"]
			if typ == "" {
				typ = "jar"
			}
			order = append(order, g+":"+a+":"+typ+":"+vals["classifier"])
			return true
		}
		if strings.TrimSpace(string(e.Content)) == "" {
			e.Content = nil
		}
		var children []element
		for i := range e.Children {
			child := e.Children[i]
			if !walk(&child, depth+1, e.XMLName.Local) {
				return false
			}
			if depth == 1 && e.XMLName.Local == "dependencies" && child.XMLName.Local == "dependency" {
				continue
			}
			children = append(children, child)
		}
		e.Children = children
		return true
	}
	if !walk(&root, 0, "") {
		return "", "", nil
	}
	b, err := json.Marshal(root)
	if err != nil {
		return "", "", nil
	}
	return orderedFacts(b, order)
}

// npm separates the four standard literal dependency maps from all other
// package metadata. Duplicate keys and non-string dependency values cannot be
// interpreted reliably and leave the evidence unavailable.
func npm(data []byte) (string, string) {
	obj, err := declarations.ValidateJSON(data)
	if err != nil {
		return "", ""
	}
	for _, key := range []string{"dependencies", "devDependencies", "optionalDependencies", "peerDependencies"} {
		raw, exists := obj[key]
		if !exists {
			continue
		}
		deps, ok := raw.(map[string]any)
		if !ok {
			return "", ""
		}
		for _, v := range deps {
			if _, ok := v.(string); !ok {
				return "", ""
			}
		}
		delete(obj, key)
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return "", ""
	}
	return digest(b), digest([]byte("npm-unordered"))
}
