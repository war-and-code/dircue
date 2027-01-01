package ecosystems

import "strings"

// helmfileCharts reports whether a release uses a chart from a repository that
// the file declares. Helmfile locks nothing else: not a repository without a
// release, a local chart or an OCI reference. The answer is whole when every
// release names its chart and no other file or release template adds to them.
func helmfileCharts(doc map[string]any) (found, whole bool) {
	known := map[string]bool{}
	repositories, _ := doc["repositories"].([]any)
	for _, item := range repositories {
		repository, _ := item.(map[string]any)
		if name, _ := repository["name"].(string); name != "" && name != "." && name != ".." {
			known[name] = true
		}
	}
	releases, _ := doc["releases"].([]any)
	whole = len(releases) > 0 && doc["bases"] == nil && doc["helmfiles"] == nil
	for _, item := range releases {
		release, _ := item.(map[string]any)
		chart, _ := release["chart"].(string)
		repository, _, _ := strings.Cut(chart, "/")
		parts := strings.Count(chart, "/") + 1
		found = found || known[repository] && !strings.Contains(chart, "://") && (parts == 2 || parts == 3)
		whole = whole && chart != "" && !strings.Contains(chart, "://") && release["inherit"] == nil
	}
	return found, whole
}

// maxBazelOptions bounds the options that named configurations expand to.
const maxBazelOptions = 4096

// bazelLockOff reports whether a .bazelrc file turns the module lockfile off for
// every build. An option for another command or in a configuration that nothing
// selects does not, and the last value of the most specific command wins. Files
// that this one imports are not read.
func bazelLockOff(text string) bool {
	options := map[string][]string{} // By command and configuration.
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\\\n", "")
	for line := range strings.Lines(text) {
		words, ok := shellWords(line)
		if !ok || len(words) == 0 {
			continue
		}
		command, config, _ := strings.Cut(words[0], ":")
		if command == "always" {
			command = "common"
		}
		if command == "common" || command == "build" {
			options[command+":"+config] = append(options[command+":"+config], words[1:]...)
		}
	}
	mode, budget := "", maxBazelOptions
	var apply func(config string, depth int)
	apply = func(config string, depth int) {
		for _, command := range []string{"common", "build"} {
			words := options[command+":"+config]
			for i := 0; i < len(words); i++ {
				if budget--; budget < 0 {
					return
				}
				name, value, assigned := strings.Cut(words[i], "=")
				if name != "--lockfile_mode" && name != "--config" {
					continue
				}
				if !assigned {
					if i++; i == len(words) {
						return
					}
					value = words[i]
				}
				if name == "--lockfile_mode" {
					mode = value
				} else if depth < 16 && value != "" {
					apply(value, depth+1)
				}
			}
		}
	}
	apply("", 0)
	return budget >= 0 && mode == "off"
}

// shellWords splits one line like a shell. It reports false when a quote never
// closes.
func shellWords(line string) (words []string, ok bool) {
	var word strings.Builder
	quote, started := byte(0), false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0 && c == quote:
			quote = 0
		case c == '\\' && quote != '\'' && i+1 < len(line):
			i++
			word.WriteByte(line[i])
			started = true
		case quote != 0:
			word.WriteByte(c)
		case c == '"' || c == '\'':
			quote, started = c, true
		case strings.IndexByte(" \t\r\n", c) >= 0:
			if started {
				words = append(words, word.String())
			}
			word.Reset()
			started = false
		case c == '#' && !started:
			return words, true
		default:
			word.WriteByte(c)
			started = true
		}
	}
	if started {
		words = append(words, word.String())
	}
	return words, quote == 0
}
