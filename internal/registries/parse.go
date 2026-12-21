package registries

import (
	"bytes"
	"path"
	"unicode/utf8"
)

// Parse observes supported declarations in one complete configuration. It does
// not retain input bytes or expose parser errors, credentials or raw excerpts.
func Parse(filename string, content []byte) (Configuration, error) {
	eco, ok := MatchPath(filename)
	if !ok || !safePath(filename) {
		return Configuration{}, ErrCandidate
	}
	c := configuration(filename, eco)
	parseConfiguration(&c, content)
	return c, nil
}

// The collector also parses unnamed requirements selected by a literal
// include. Return their include edges in the same pass as the declarations.
func parseConfiguration(c *Configuration, content []byte) []string {
	if int64(len(content)) > MaxFileBytes {
		c.fail("file_size_limit", "not_read")
		return nil
	}
	if c.Ecosystem != "maven" {
		if !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
			c.fail("unsupported_encoding", "unsupported")
			return nil
		}
		content = bytes.TrimPrefix(content, []byte{0xef, 0xbb, 0xbf})
	}
	// XML declarations can be validated before any endpoint or label sanitizer
	// runs, so prepare the shared expressions on the registry opt-in path.
	preparePatterns()
	switch c.Ecosystem {
	case "nuget":
		parseXML(c, content)
	case "npm":
		parseNPM(c, content)
	case "maven":
		if path.Base(c.Path) == "pom.xml" {
			parseMavenPOM(c, content)
		} else {
			parseMavenSettings(c, content)
		}
	case "python":
		if path.Base(c.Path) == "pip.conf" {
			parsePipConfig(c, content)
		} else {
			return pipRequirements(c, content)
		}
	case "gradle":
		parseGradle(c, content)
	case "cargo":
		parseCargoConfig(c, content)
	}
	return nil
}
