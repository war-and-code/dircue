package scanner

import (
	"crypto/sha256"
	"encoding/hex"
	"path"

	"github.com/war-and-code/dircue/v2/internal/factcache"
)

const languageFactVersion = "dircue-enry-fact-v1:dcd5e219f4e5e189001c72b7fe02665199098bf3a8a4f28ae5e92109f3416621"

// detectCached covers only DetectLanguage. Its complete inputs are the base
// filename and classified prefix; all attributes and other observers run as
// usual after this call. The version changes when bundled enry data or this
// observer's implementation changes.
func detectCached(store *factcache.Store, name string, content []byte) (string, string) {
	if store == nil {
		return DetectLanguage(path.Base(name), content)
	}
	sum := sha256.Sum256(content)
	key := factcache.Key{Observer: "enry-language", Version: languageFactVersion, Content: hex.EncodeToString(sum[:]), Path: path.Base(name), Settings: "classified-prefix-v1"}
	var fact struct {
		Language string `json:"language"`
		Strategy string `json:"strategy"`
	}
	if store.Get(key, &fact) && len(fact.Language) <= 1024 && len(fact.Strategy) <= 1024 {
		return fact.Language, fact.Strategy
	}
	fact.Language, fact.Strategy = DetectLanguage(path.Base(name), content)
	store.Put(key, fact)
	return fact.Language, fact.Strategy
}
