package manifestfacts

import "path"

// Consistent checks cross-row constraints after the bundled schema has
// validated individual values. Serialization order does not affect admission.
func (r *Report) Consistent() bool {
	if r == nil {
		return true
	}
	seen := make(map[string]bool, len(r.Files))
	tokens, catalogBytes := 0, 0
	for _, f := range r.Files {
		tokens += len(f.Order)
		catalogBytes += catalogCost(f.CatalogEntries)
		if seen[f.Path] || len(f.Path) > 4096 || tokens > MaxOrderTokens || catalogBytes > MaxCatalogBytes {
			return false
		}
		seen[f.Path] = true
		if r.Version == Version && len(f.Order) > 0 && f.OrderSHA256 != orderDigest(f.Order) {
			return false
		}
		if f.CatalogStatus != "" && path.Base(f.Path) != "libs.versions.toml" {
			return false
		}
		aliases := map[string]bool{}
		for _, e := range f.CatalogEntries {
			if aliases[e.Alias] || !ValidCatalogEntry(e) {
				return false
			}
			aliases[e.Alias] = true
		}
	}
	return true
}
