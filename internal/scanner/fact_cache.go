package scanner

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"runtime"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/factcache"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-enry/regex"
)

const languageFactVersion = "dircue-enry-fact-v1:0752af6489c5f829688a4d30a0649338eae179f1d3d294a79f62d79c33bf4de1"

// filepath semantics, the regex engine and the Go runtime can differ across builds.
var languageFactSettings = "classified-prefix-v1:" + runtime.GOOS + ":" + runtime.GOARCH + ":" + regex.Name + ":" + runtime.Version()

// detectCached covers only DetectLanguage. Its complete inputs are the base
// filename and classified prefix; all attributes and other observers run as
// usual after this call. The version changes when bundled enry data or this
// observer's implementation changes.
func detectCached(store *factcache.Store, name string, content []byte) (string, string) {
	name = path.Base(name)
	// JSON replaces invalid UTF-8, so a lossy basename cannot be a sound key.
	if store == nil || !utf8.ValidString(name) {
		return DetectLanguage(name, content)
	}
	sum := sha256.Sum256(content)
	key := factcache.Key{Observer: "enry-language", Version: languageFactVersion, Content: hex.EncodeToString(sum[:]), Path: name, Settings: languageFactSettings}
	var fact struct {
		Language string `json:"language"`
		Strategy string `json:"strategy"`
	}
	if store.Get(key, &fact) && len(fact.Language) <= 1024 && len(fact.Strategy) <= 1024 {
		return fact.Language, fact.Strategy
	}
	fact.Language, fact.Strategy = DetectLanguage(name, content)
	store.Put(key, fact)
	return fact.Language, fact.Strategy
}
