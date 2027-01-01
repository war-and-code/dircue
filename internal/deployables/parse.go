package deployables

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/war-and-code/dircue/v2/internal/versiontext"
	"github.com/war-and-code/dircue/v2/internal/xmlencoding"
	yaml "go.yaml.in/yaml/v2"
)

var (
	tfBlock        = regexp.MustCompile(`(?m)^\s*(resource|data|module|provider|terraform)\s+"([^"]+)"(?:\s+"([^"]+)")?\s*\{`)
	dockerFrom     = regexp.MustCompile(`(?i)^\s*FROM(?:\s+--platform=\S+)?\s+(\S+)(?:\s+AS\s+(\S+))?\s*$`)
	dockerCopyFrom = regexp.MustCompile(`(?i)^\s*COPY\s+(?:--\S+\s+)*--from=(\S+)\s+`)
	dockerCopy     = regexp.MustCompile(`(?i)^\s*COPY\s+(.+)$`)
	dockerWorkdir  = regexp.MustCompile(`(?i)^\s*WORKDIR\s+(\S+)\s*$`)
	dockerAdd      = regexp.MustCompile(`(?i)^\s*ADD\s+(.+)$`)
	dockerArg      = regexp.MustCompile(`(?i)^\s*ARG\s+([A-Za-z_][A-Za-z0-9_]*)=(.*)$`)
	dockerEnv      = regexp.MustCompile(`(?i)^\s*ENV\s+(.+)$`)
	dockerVarRef   = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)`)
	// Build tools treat these forms as remote sources, not directories.
	remoteSource   = regexp.MustCompile(`^(?i:[a-z][a-z0-9+.-]*://|github\.com/|[^/\\:@\s]+(?::[^/\\@\s]*)?@[^/\\:@\s]+:)`)
	dockerShellAmp = regexp.MustCompile(`(^|\s)&(\s|$)`)
	// Only a two-operand cp can establish a source-to-destination transfer.
	// A third path makes the final operand a directory; matching the first two
	// would invent a transfer that the command does not perform.
	dockerRunCopy = regexp.MustCompile(`(?i)(?:^RUN\s+|&&\s+)cp\s+(?:-a\s+)?(\S+)\s+(\S+)(?:\s*(?:\\|&&|;|#|\|\||$))`)
)

// yamlDocLimitError is returned by parseYAML when the 128-document limit is hit.
// It signals the caller to use partial definitions with a distinct diagnostic.
type yamlDocLimitError struct{}

func (e *yamlDocLimitError) Error() string { return "yaml_document_limit" }

func parse(name string, content []byte) ([]Definition, bool, error) {
	defs, recognized, err := parseDefinitions(name, content)
	withholdCredentials(defs)
	return defs, recognized, err
}

func parseDefinitions(name string, content []byte) ([]Definition, bool, error) {
	base := strings.ToLower(path.Base(name))
	switch {
	case name == "Procfile":
		return parseProcfile(name, content)
	case base == "dockerfile" || strings.HasPrefix(base, "dockerfile."):
		return parseDockerfile(name, content)
	case strings.HasSuffix(base, ".tf"):
		return parseTerraform(name, content)
	case strings.EqualFold(base, "makefile"):
		return parseMakefile(name, content)
	case base == "jenkinsfile" || strings.HasPrefix(base, "jenkinsfile."):
		return parseJenkins(content)
	case base == "program.cs" && isAppHostDir(path.Dir(name)):
		return parseAspireAppHost(name, content)
	case base == "pom.xml":
		return parsePomXML(content)
	default:
		return parseYAML(name, content)
	}
}

func isAppHostDir(dir string) bool {
	base := strings.ToLower(path.Base(dir))
	return strings.HasSuffix(base, ".apphost") || base == "apphost"
}

// dockerfileDisplayName derives a short, human-readable name from a Dockerfile
// path. It uses the parent directory's base name, which is the component or
// service name in almost all layouts (e.g. "src/cartservice/Dockerfile" →
// "cartservice"). The root-level Dockerfile uses the sentinel "(root)" so that
// it matches the component naming convention for the repository root.
func dockerfileDisplayName(filePath string) string {
	dir := path.Dir(filePath)
	if dir == "." || dir == "" {
		return "(root)"
	}
	return path.Base(dir)
}

func parseDockerfile(name string, content []byte) ([]Definition, bool, error) {
	if bytes.IndexByte(content, 0) >= 0 {
		return nil, false, errors.New("Dockerfile contains binary data")
	}
	// Devcontainer Dockerfiles are tooling, not production images; other Dockerfiles
	// are container builds. The role is set by addDeployables via mapPathRole.
	// The name is derived from the parent directory so that "src/api/Dockerfile"
	// displays as "api [container_build]" rather than the opaque "default".
	lines := strings.Split(string(content), "\n")
	d := Definition{Kind: "container_build", Provider: "dockerfile", Name: dockerfileDisplayName(name), Coverage: "complete", Evidence: []Evidence{}, References: []Reference{}}
	d.DockerContextUnknown = path.Dir(name) != "." && path.Dir(name) != ""
	stages := map[string]bool{}
	stageNamesByIndex := map[string]string{}
	currentStage := ""
	stageIndex := 0
	workdir := ""
	// Static ARG and ENV defaults let RUN checks see what a variable such as
	// $MVN_ARGS holds. Values supplied only at build time stay unresolved.
	vars := map[string]string{}
	workdirKnown := false
	inRunContinuation := false
	inDockerLaunchContinuation := false
	lastRunWrite := -1
	launchInstructionSeen := false
	for i, line := range lines {
		trimmedLine := strings.TrimSpace(line)
		launchInstructionSeen = false
		// A backslash-continued Docker instruction is still one instruction.
		// Do not let its body masquerade as FROM, ENV, COPY, or another opcode.
		if inRunContinuation || inDockerLaunchContinuation {
			// RUN body handling below still retains its existing bounded barriers.
		} else if m := dockerFrom.FindStringSubmatch(line); m != nil {
			// The base image's WORKDIR is not available from Dockerfile syntax
			// alone, so relative destinations stay unresolved until WORKDIR is set.
			workdir, workdirKnown = "", false
			currentStage = strconv.Itoa(stageIndex)
			stages[currentStage] = true
			stageIndex++
			if m[2] != "" {
				currentStage = strings.ToLower(m[2])
				stageNamesByIndex[strconv.Itoa(stageIndex-1)] = currentStage
			}
			qual := "external"
			if stages[strings.ToLower(m[1])] {
				qual = "local"
			}
			if dynamic(m[1]) {
				qual = "unresolved"
				d.Coverage = "qualified"
			}
			d.References = append(d.References, Reference{Kind: "base_image_or_stage", Value: bounded(m[1]), Qualification: qual, Evidence: Evidence{Field: "FROM", Value: bounded(m[1]), Line: i + 1, Basis: "dockerfile-instruction"}, Stage: currentStage})
			// Always record the FROM line as evidence so the node is never dropped
			// even when the build has no named stages.
			d.Evidence = append(d.Evidence, Evidence{Field: "FROM", Value: bounded(m[1]), Line: i + 1, Basis: "dockerfile-instruction"})
			if m[2] != "" {
				stages[strings.ToLower(m[2])] = true
				d.Evidence = append(d.Evidence, Evidence{Field: "stage", Value: bounded(m[2]), Line: i + 1, Basis: "dockerfile-instruction"})
			}
		} else if dockerLaunchInstruction(trimmedLine) != "" {
			launchInstructionSeen = true
			// Record the declared launch facet and its source location, but never
			// copy argv into the map: literal arguments can contain credentials,
			// tokens, or private paths. The allowlist is a safe label vocabulary,
			// not verification that the selected image contains the named program.
			field := dockerLaunchInstruction(trimmedLine)
			kind := "docker_" + strings.ToLower(field)
			rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(trimmedLine), strings.Fields(trimmedLine)[0]))
			form := "shell"
			var argv []string
			valid := true
			if strings.HasPrefix(rest, "[") {
				form = "exec"
				valid = json.Unmarshal([]byte(rest), &argv) == nil && len(argv) > 0 && argv[0] != ""
			} else {
				argv = strings.Fields(rest)
				valid = len(argv) > 0
			}
			qual := "declared"
			if !valid || dynamic(trimmedLine) || strings.HasSuffix(trimmedLine, "\\") {
				qual = "unresolved"
				d.Coverage = "qualified"
			}
			value := ""
			if valid && qual == "declared" {
				value = dockerLaunchAllowlistedValue(argv)
			}
			if value == "" && qual == "declared" {
				qual = "withheld_arguments"
			}
			d.References = append(d.References,
				Reference{Kind: kind, Value: value, Qualification: qual, Evidence: Evidence{Field: field, Line: i + 1, Basis: "dockerfile-instruction-" + form}, Stage: currentStage},
				Reference{Kind: kind + "_arguments", Qualification: "withheld_arguments", Evidence: Evidence{Field: field + " arguments withheld (" + form + " form)", Line: i + 1, Basis: "dockerfile-instruction-" + form}, Stage: currentStage},
			)
		} else if m := dockerArg.FindStringSubmatch(line); m != nil {
			// Expand at declaration so chained defaults (B=$A) resolve.
			vars[m[1]] = expandDockerVars(dockerUnquote(strings.TrimSpace(m[2])), vars)
		} else if m := dockerEnv.FindStringSubmatch(line); m != nil {
			pairs := dockerEnvPairs(m[1])
			resolved := make(map[string]string, len(pairs))
			for name, value := range pairs {
				resolved[name] = expandDockerVars(value, vars)
			}
			for name, value := range resolved {
				vars[name] = value
			}
		} else if m := dockerWorkdir.FindStringSubmatch(line); m != nil {
			workdir, workdirKnown = resolveDockerDestination(workdir, workdirKnown, m[1])
		} else if strings.HasPrefix(strings.ToUpper(trimmedLine), "WORKDIR ") {
			// An unsupported WORKDIR form changes later relative destinations,
			// so retaining the previous value would invent a COPY path.
			workdir, workdirKnown = "", false
		} else if m := dockerCopyFrom.FindStringSubmatch(line); m != nil {
			qual := "external"
			if stages[strings.ToLower(m[1])] {
				qual = "local"
			}
			if dynamic(m[1]) {
				qual = "unresolved"
				d.Coverage = "qualified"
			}
			copyFromIndex := len(d.References)
			sourceStage := strings.ToLower(m[1])
			if namedStage, ok := stageNamesByIndex[sourceStage]; ok {
				sourceStage = namedStage
			}
			d.References = append(d.References, Reference{Kind: "copy_from", Value: bounded(m[1]), Qualification: qual, Evidence: Evidence{Field: "COPY --from", Value: bounded(m[1]), Line: i + 1, Basis: "dockerfile-instruction"}, Stage: currentStage, SourceStage: sourceStage})
			// A source copied from a declared build stage is stronger artifact
			// evidence than an arbitrary path in the build context. Retain it
			// separately so consumers can apply stricter matching rules.
			remainder := strings.TrimSpace(strings.TrimPrefix(line, m[0]))
			fields := strings.Fields(remainder)
			var sources []string
			for _, field := range fields {
				if strings.HasPrefix(field, "--") && len(sources) == 0 {
					continue
				}
				sources = append(sources, field)
			}
			unparsed := len(sources) < 2
			resolvedTarget := ""
			if len(sources) >= 2 {
				resolvedTarget, _ = resolveDockerDestination(workdir, workdirKnown, sources[len(sources)-1])
				d.References[copyFromIndex].SourcePath = bounded(sources[0])
				d.References[copyFromIndex].TargetPath = bounded(resolvedTarget)
				for _, source := range sources[:len(sources)-1] {
					if dynamic(source) || strings.ContainsAny(source, "[]{}\"'\\") {
						unparsed = true
						continue
					}
					d.References = append(d.References, Reference{Kind: "copy_source_stage", Value: bounded(source), Qualification: qual, Evidence: Evidence{Field: "COPY --from source", Value: bounded(source), Line: i + 1, Basis: "dockerfile-instruction"}, Stage: currentStage, SourceStage: sourceStage, SourcePath: bounded(source), TargetPath: bounded(resolvedTarget)})
				}
			}
			if unparsed {
				d.DockerPathWrites = append(d.DockerPathWrites, dockerOpaqueCopy(i+1, currentStage, resolvedTarget))
			}
		} else if m := dockerCopy.FindStringSubmatch(line); m != nil {
			// Keep only ordinary, static source paths. Docker's JSON form and
			// quoted shell form are intentionally outside this bounded parser.
			fields := strings.Fields(m[1])
			var sources []string
			for _, field := range fields {
				if strings.HasPrefix(field, "--") && len(sources) == 0 {
					continue
				}
				sources = append(sources, field)
			}
			unparsed := len(sources) < 2
			resolvedTarget := ""
			if len(sources) >= 2 {
				resolvedTarget, _ = resolveDockerDestination(workdir, workdirKnown, sources[len(sources)-1])
				for _, source := range sources[:len(sources)-1] {
					if dynamic(source) || strings.ContainsAny(source, "[]{}\"'\\") {
						unparsed = true
						continue
					}
					ref := Reference{Kind: "copy_source", Value: bounded(source), Qualification: "local", Evidence: Evidence{Field: "COPY source", Value: bounded(source), Line: i + 1, Basis: "dockerfile-instruction"}, Stage: currentStage, TargetPath: bounded(resolvedTarget)}
					d.References = append(d.References, ref)
				}
			}
			if unparsed {
				d.DockerPathWrites = append(d.DockerPathWrites, dockerOpaqueCopy(i+1, currentStage, resolvedTarget))
			}
		} else if m := dockerAdd.FindStringSubmatch(line); m != nil {
			fields := strings.Fields(m[1])
			if len(fields) >= 2 {
				d.DockerPathWrites = append(d.DockerPathWrites, Reference{Kind: "add_source", Qualification: "external", Evidence: Evidence{Field: "ADD", Value: bounded(strings.Join(fields[:len(fields)-1], " ")), Line: i + 1, Basis: "dockerfile-instruction"}, Stage: currentStage, TargetPath: bounded(fields[len(fields)-1])})
			}
		}
		isRunInstruction := strings.HasPrefix(strings.ToUpper(trimmedLine), "RUN ")
		isRunContinuationLine := inRunContinuation && strings.HasPrefix(trimmedLine, "&&")
		if inRunContinuation && !isRunInstruction && !isRunContinuationLine {
			switch {
			case trimmedLine == "" || strings.HasPrefix(trimmedLine, "#"):
				// Docker drops blank and comment lines inside a continued
				// instruction; the instruction continues on the next line.
				continue
			case strings.ContainsAny(trimmedLine, ";|`<>") || strings.Contains(trimmedLine, "$(") || dockerShellAmp.MatchString(trimmedLine):
				// A separator starts a command this bounded reader does not vet.
				d.DockerPathWrites = append(d.DockerPathWrites, Reference{Kind: "run_instruction_opaque", Value: bounded(trimmedLine), Qualification: "local", Evidence: Evidence{Field: "RUN", Value: bounded(trimmedLine), Line: i + 1, Basis: "dockerfile-instruction"}, Stage: currentStage})
			case lastRunWrite >= 0:
				// Plain arguments continue the previous command, so its checks
				// must see them (for example a Maven goal on the next line).
				prev := &d.DockerPathWrites[lastRunWrite]
				joined := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(prev.Value), "\\")) + " " + expandDockerVars(trimmedLine, vars)
				if len(joined) > DefaultStringBytes {
					prev.Kind = "run_instruction_opaque"
				}
				prev.Value = bounded(joined)
			default:
				d.DockerPathWrites = append(d.DockerPathWrites, Reference{Kind: "run_instruction_opaque", Value: bounded(trimmedLine), Qualification: "local", Evidence: Evidence{Field: "RUN", Value: bounded(trimmedLine), Line: i + 1, Basis: "dockerfile-instruction"}, Stage: currentStage})
			}
		}
		if isRunInstruction || isRunContinuationLine {
			runText := expandDockerVars(trimmedLine, vars)
			writeKind := "run_instruction"
			if len(runText) > DefaultStringBytes {
				writeKind = "run_instruction_opaque"
			}
			d.DockerPathWrites = append(d.DockerPathWrites, Reference{Kind: writeKind, Value: bounded(runText), Qualification: "local", Evidence: Evidence{Field: "RUN", Value: bounded(trimmedLine), Line: i + 1, Basis: "dockerfile-instruction"}, Stage: currentStage})
			lastRunWrite = len(d.DockerPathWrites) - 1
			if m := dockerRunCopy.FindStringSubmatch(trimmedLine); m != nil {
				source, target := m[1], m[2]
				loc := dockerRunCopy.FindStringIndex(trimmedLine)
				remainder := strings.TrimSpace(trimmedLine[loc[1]:])
				remainder = strings.ReplaceAll(remainder, "\\", "")
				if and := strings.Index(remainder, "&&"); and >= 0 {
					remainder = strings.TrimSpace(remainder[:and])
				}
				if remainder == "" && strings.HasPrefix(source, "/") && strings.HasPrefix(target, "/") && !dynamic(source) && !dynamic(target) && !strings.ContainsAny(source+target, "[]{}\"'\\") {
					d.DockerPathCopies = append(d.DockerPathCopies, Reference{Kind: "run_copy", Value: bounded(source), Qualification: "local", Evidence: Evidence{Field: "RUN cp source", Value: bounded(source), Line: i + 1, Basis: "dockerfile-instruction"}, Stage: currentStage, SourcePath: bounded(source), TargetPath: bounded(target)})
				}
			}
		}
		inRunContinuation = (isRunInstruction || inRunContinuation) && strings.HasSuffix(trimmedLine, "\\")
		if inDockerLaunchContinuation {
			inDockerLaunchContinuation = strings.HasSuffix(trimmedLine, "\\")
		} else if launchInstructionSeen {
			inDockerLaunchContinuation = strings.HasSuffix(trimmedLine, "\\")
		}
		if !inRunContinuation {
			lastRunWrite = -1
		}
	}
	d.DockerFinalStage = currentStage
	if len(d.References) == 0 {
		return nil, false, nil
	}
	return []Definition{d}, true, nil
}

// dockerLaunchAllowlistedValue exposes only a tiny fixed vocabulary of common
// launch executables and Python modules. Arbitrary executable paths, module
// names, and all arguments stay out of the portable map because they can
// contain credentials or private deployment details.
func dockerLaunchAllowlistedValue(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	allowed := map[string]bool{"python": true, "python3": true, "node": true, "java": true, "dotnet": true, "nginx": true, "httpd": true, "apache2": true, "gunicorn": true, "uvicorn": true, "flask": true}
	if !allowed[argv[0]] {
		return ""
	}
	// Keep only the small label, rather than its backing shell-command line.
	value := strings.Clone(argv[0])
	if (argv[0] == "python" || argv[0] == "python3") && len(argv) >= 3 && argv[1] == "-m" {
		module := argv[2]
		allowedModules := map[string]bool{"http.server": true, "uvicorn": true, "gunicorn": true}
		if allowedModules[module] {
			value += " -m " + module
		}
	}
	return value
}

func dockerLaunchInstruction(line string) string {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	switch strings.ToUpper(fields[0]) {
	case "ENTRYPOINT":
		return "ENTRYPOINT"
	case "CMD":
		return "CMD"
	default:
		return ""
	}
}

// parseTerraform returns ONE definition per file, representing the Terraform module
// (directory) as a whole. Resource type counts are encoded as evidence items.
// data blocks (read-only lookups) are excluded. module blocks are included as
// references for cross-module edge assembly in addDeployables.
//
// One definition per file (not per block) is intentional: the right granularity
// for a Terraform deployable is the module root (directory), not the individual
// resource. addDeployables groups file-level definitions by directory to produce
// one node per module root. See docs/MAP.md, "Terraform granularity".
func parseTerraform(name string, content []byte) ([]Definition, bool, error) {
	if bytes.IndexByte(content, 0) >= 0 {
		return nil, false, errors.New("Terraform file contains binary data")
	}
	matches := tfBlock.FindAllSubmatchIndex(content, -1)
	if len(matches) == 0 {
		return nil, false, nil
	}
	// One definition represents the whole file. Evidence carries each block as
	// a record; module references become typed references.
	evidence := []Evidence{}
	refs := []Reference{}
	for _, m := range matches {
		kind := string(content[m[2]:m[3]])
		// data blocks are read-only lookups, not deployed resources.
		if kind == "data" {
			continue
		}
		first := string(content[m[4]:m[5]])
		second := ""
		if m[6] >= 0 {
			second = string(content[m[6]:m[7]])
		}
		blockName := first
		if second != "" {
			blockName = first + "." + second
		}
		if kind == "provider" {
			// Provider aliases are body attributes, not block labels. Include
			// the literal alias in the identity to distinguish configurations.
			open := bytes.IndexByte(content[m[0]:m[1]], '{') + m[0]
			if open >= m[0] {
				bodyEnd := terraformBlockEnd(content, open)
				if bodyEnd > open {
					if alias := terraformAlias.FindSubmatch(content[open+1 : bodyEnd]); alias != nil {
						blockName += ".alias=" + string(alias[1])
					}
				}
			}
		}
		line := 1 + bytes.Count(content[:m[0]], []byte("\n"))
		ev := Evidence{Field: kind, Value: bounded(blockName), Line: line, Basis: "terraform-literal-block"}
		evidence = append(evidence, ev)
		if kind == "module" {
			open := bytes.IndexByte(content[m[0]:m[1]], '{') + m[0]
			end := -1
			if open >= m[0] {
				end = terraformBlockEnd(content, open)
			}
			if end < 0 {
				refs = append(refs, Reference{Kind: "module_source", Value: "uninspected", Qualification: "unresolved", Evidence: ev})
				continue
			}
			body := content[open+1 : end]
			source, sourceLine, sourceOK := terraformModuleSource(body)
			if !sourceOK || bytes.Contains(content, []byte("/*")) || bytes.Contains(content, []byte("<<")) {
				refs = append(refs, Reference{Kind: "module_source", Value: "uninspected", Qualification: "unresolved", Evidence: ev})
				continue
			}
			q := "external"
			if strings.Contains(source, "${") || strings.Contains(source, "%{") || strings.ContainsAny(source, "\\\x00") {
				q = "unresolved"
			} else if source == "." || strings.HasPrefix(source, "./") || strings.HasPrefix(source, "../") {
				q = "local"
			}
			refs = append(refs, Reference{Kind: "module_source", Value: bounded(source), Qualification: q, Evidence: Evidence{Field: "source", Value: bounded(source), Line: line + sourceLine, Basis: "terraform-module-source"}})
		}
	}
	if len(evidence) == 0 {
		return nil, false, nil // Only data blocks found; nothing deployable.
	}
	// The file name encodes the module directory for later aggregation.
	// aggregateTerraformDefs in mapbuild/observers.go re-derives the final name
	// from the aggregated directory, so this per-file name is only used as a
	// fallback (e.g. when the observer runs outside mapbuild). Use "(root)" for
	// the repository root to avoid the misleading "main.tf" display name.
	dir := path.Dir(name)
	moduleName := path.Base(dir)
	if moduleName == "." || moduleName == "" {
		moduleName = "(root)"
	}
	d := Definition{
		Kind:       "infrastructure",
		Provider:   "terraform",
		Name:       bounded(moduleName),
		Coverage:   "qualified",
		Evidence:   evidence,
		References: refs,
	}
	return []Definition{d}, true, nil
}

var terraformSourceAttribute = regexp.MustCompile(`^\s*source\s*=`)
var terraformLiteralSource = regexp.MustCompile(`^\s*source\s*=\s*"([^"\r\n]+)"\s*(?://.*|#.*)?\s*$`)

// terraformModuleSource reads one direct body-level quoted source attribute.
// Comments and nested objects are skipped; duplicate or expression-valued
// attributes are unresolved. Heredocs and block comments are rejected by the
// caller because the small block-boundary lexer cannot safely delimit them.
func terraformModuleSource(body []byte) (string, int, bool) {
	depth := 0
	quoted, escaped := false, false
	count, line, sourceLine := 0, 0, 0
	source := ""
	for _, raw := range bytes.Split(body, []byte("\n")) {
		line++
		text := string(raw)
		if depth == 0 && terraformSourceAttribute.MatchString(text) {
			count++
			if m := terraformLiteralSource.FindStringSubmatch(text); m != nil {
				source, sourceLine = m[1], line-1
			} else {
				source = ""
			}
		}
		for i := 0; i < len(text); i++ {
			c := text[i]
			if quoted {
				if escaped {
					escaped = false
					continue
				}
				if c == '\\' {
					escaped = true
					continue
				}
				if c == '"' {
					quoted = false
				}
				continue
			}
			if c == '#' || (c == '/' && i+1 < len(text) && text[i+1] == '/') {
				break
			}
			switch c {
			case '"':
				quoted = true
			case '{':
				depth++
			case '}':
				depth--
			}
		}
	}
	return source, sourceLine, count == 1 && source != ""
}

var terraformAlias = regexp.MustCompile(`(?m)^\s*alias\s*=\s*"([A-Za-z0-9_-]+)"\s*(?:#.*)?$`)

func terraformBlockEnd(content []byte, open int) int {
	depth := 0
	quoted, escaped, comment := false, false, false
	for i := open; i < len(content); i++ {
		c := content[i]
		if comment {
			if c == '\n' {
				comment = false
			}
			continue
		}
		if quoted {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				quoted = false
			}
			continue
		}
		switch c {
		case '"':
			quoted = true
		case '#':
			comment = true
		case '/':
			if i+1 < len(content) && content[i+1] == '/' {
				comment = true
				i++
			}
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func parseJenkins(content []byte) ([]Definition, bool, error) {
	if !regexp.MustCompile(`(?m)^\s*pipeline\s*\{`).Match(content) {
		return nil, false, nil
	}
	if bytes.Count(content, []byte("{")) != bytes.Count(content, []byte("}")) {
		return nil, false, errors.New("malformed declarative Jenkins pipeline")
	}
	d := Definition{Kind: "workflow", Provider: "jenkins", Name: "pipeline", Coverage: "qualified", Evidence: []Evidence{{Field: "pipeline", Line: lineOf(content, "pipeline"), Basis: "declarative-pipeline-block"}}, References: []Reference{}}
	return []Definition{d}, true, nil
}

// mavenPOM holds the direct children of a Maven <project> that name its
// packaged artifact. encoding/xml matches direct children only, so values
// inside <parent>, <profiles>, plugin configuration or dependencies are never
// mistaken for the project's own coordinates.
type mavenPOM struct {
	XMLName    xml.Name `xml:"project"`
	ArtifactID string   `xml:"artifactId"`
	Version    string   `xml:"version"`
	Packaging  string   `xml:"packaging"`
	Parent     struct {
		ArtifactID string `xml:"artifactId"`
		Version    string `xml:"version"`
	} `xml:"parent"`
	Build struct {
		FinalName string `xml:"finalName"`
	} `xml:"build"`
	Properties struct {
		Entries []struct {
			XMLName xml.Name
			Value   string `xml:",chardata"`
		} `xml:",any"`
	} `xml:"properties"`
}

var mavenPropertyRef = regexp.MustCompile(`\$\{([^}]+)\}`)

// parsePomXML detects Maven WAR and EAR packaging declarations and emits a
// single archive deployable per pom.xml that declares one of those types. Other
// packaging types are library or aggregation artifacts, not deployable units.
//
// The artifact name follows Maven's convention: <build><finalName> when
// declared, otherwise ${artifactId}-${version}, with the version inherited
// from <parent> when the project omits it. Properties are substituted from the
// same file only; a name that still holds a ${...} expression (for example one
// defined in a parent POM or supplied on the command line) is qualified.
func parsePomXML(content []byte) ([]Definition, bool, error) {
	content, err := xmlencoding.Decode(content)
	if err != nil {
		return nil, false, nil
	}
	if bytes.IndexByte(content, 0) >= 0 {
		return nil, false, errors.New("pom.xml contains binary data")
	}
	var pom mavenPOM
	decoder := xml.NewDecoder(bytes.NewReader(content))
	decoder.Strict = true
	// Accept the same encodings as the Maven component parser, so a POM never
	// yields an archive without the component that builds it.
	decoder.CharsetReader = func(label string, input io.Reader) (io.Reader, error) {
		if strings.EqualFold(label, "utf-8") || strings.EqualFold(label, "utf-16") {
			return input, nil
		}
		return nil, errors.New("unsupported XML encoding")
	}
	if err := decoder.Decode(&pom); err != nil {
		// Not a parseable Maven project; the component observer reports
		// malformed manifests, so this observer stays silent.
		return nil, false, nil
	}
	packaging := strings.ToLower(strings.TrimSpace(pom.Packaging))
	if packaging != "war" && packaging != "ear" {
		return nil, false, nil
	}
	artifactID := strings.TrimSpace(pom.ArtifactID)
	if artifactID == "" {
		return nil, false, nil
	}
	version := strings.TrimSpace(pom.Version)
	versionField := "version"
	if version == "" {
		version = strings.TrimSpace(pom.Parent.Version)
		versionField = "parent.version"
	}
	props := map[string]string{}
	for _, entry := range pom.Properties.Entries {
		props[entry.XMLName.Local] = strings.TrimSpace(entry.Value)
	}
	for _, key := range []string{"project.artifactId", "pom.artifactId", "artifactId"} {
		props[key] = artifactID
	}
	if version != "" {
		for _, key := range []string{"project.version", "pom.version", "version"} {
			props[key] = version
		}
	}
	if parentVersion := strings.TrimSpace(pom.Parent.Version); parentVersion != "" {
		props["project.parent.version"] = parentVersion
	}
	// Screen values before concatenation. A prefix like "app-" would
	// otherwise hide a token at the beginning of a version or property.
	finalName := strings.TrimSpace(pom.Build.FinalName)
	base := finalName
	switch {
	case finalName != "":
		if versiontext.Withhold(finalName) {
			base = withheldText
		}
	case versiontext.Withhold(version):
		base = withheldText
	case version != "":
		base = artifactID + "-" + version
	default:
		base = artifactID
	}
	base = expandArchiveName(base, props)
	coverage := "complete"
	if base == withheldText || (finalName == "" && version == "") || strings.Contains(base, "${") {
		coverage = "qualified"
	}

	evidence := []Evidence{{Field: "packaging", Value: packaging, Line: lineOf(content, "<packaging>"), Basis: "maven-pom-field"}}
	evidence = append(evidence, Evidence{Field: "artifactId", Value: bounded(artifactID), Line: lineOf(content, "<artifactId>"+pom.ArtifactID), Basis: "maven-pom-field"})
	if finalName != "" {
		evidence = append(evidence, Evidence{Field: "finalName", Value: bounded(finalName), Line: lineOf(content, "<finalName>"), Basis: "maven-pom-field"})
	} else if version != "" {
		evidence = append(evidence, Evidence{Field: versionField, Value: bounded(version), Line: lineOf(content, "<version>"+version), Basis: "maven-pom-field"})
	}

	d := Definition{
		Kind:       "archive",
		Provider:   "maven",
		Name:       bounded(base + "." + packaging),
		Format:     packaging,
		Coverage:   coverage,
		Evidence:   evidence,
		References: []Reference{},
	}
	return []Definition{d}, true, nil
}

// Bound each expansion before copying a property. A short name can
// reference the same large value many times, including through other keys.
func expandArchiveName(value string, props map[string]string) string {
	if len(value) > DefaultStringBytes {
		return withheldText
	}
	for i := 0; i < 4 && strings.Contains(value, "${"); i++ {
		matches := mavenPropertyRef.FindAllStringSubmatchIndex(value, -1)
		if len(matches) == 0 {
			break
		}
		var out strings.Builder
		pos := 0
		for _, m := range matches {
			key := value[m[2]:m[3]]
			part, ok := props[key]
			if !ok {
				part = value[m[0]:m[1]]
			}
			if out.Len()+m[0]-pos+len(part) > DefaultStringBytes || versiontext.Withhold(part) {
				return withheldText
			}
			out.WriteString(value[pos:m[0]])
			out.WriteString(part)
			pos = m[1]
		}
		if out.Len()+len(value)-pos > DefaultStringBytes {
			return withheldText
		}
		out.WriteString(value[pos:])
		value = out.String()
	}
	return value
}

func parseYAML(name string, content []byte) ([]Definition, bool, error) {
	if bytes.IndexByte(content, 0) >= 0 {
		return nil, false, errors.New("YAML candidate contains binary data")
	}
	if tooDeep(content, 64) {
		return nil, false, errors.New("YAML nesting exceeds the supported depth")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.SetStrict(true)
	var defs []Definition
	recognized := false
	for document := 0; ; document++ {
		var doc map[interface{}]interface{}
		err := decoder.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if document >= 128 {
			// Keep what was parsed up to the limit and signal a named truncation.
			// The caller records a yaml_document_limit diagnostic and uses the
			// partial definitions rather than discarding everything.
			return disambiguateDocumentDefinitions(defs), recognized, &yamlDocLimitError{}
		}
		if err != nil {
			// Helm template files under templates/ are intentionally not rendered.
			// Individual template files are not deployables; the chart as a whole
			// (declared in Chart.yaml) is the deployable. Skip silently.
			if strings.Contains(name, "/templates/") && strings.Contains(string(content), "{{") {
				return nil, false, nil
			}
			return nil, false, fmt.Errorf("malformed or unsupported YAML: %w", err)
		}
		if doc == nil {
			continue
		}
		found, ok, parseErr := parseYAMLDocument(name, doc, content)
		if parseErr != nil {
			return nil, false, parseErr
		}
		if ok {
			recognized = true
			defs = append(defs, found...)
		}
	}
	return disambiguateDocumentDefinitions(defs), recognized, nil
}

func parseYAMLDocument(name string, doc map[interface{}]interface{}, content []byte) ([]Definition, bool, error) {
	base := strings.ToLower(path.Base(name))
	switch {
	case base == "compose.yml" || base == "compose.yaml" || base == "docker-compose.yml" || base == "docker-compose.yaml":
		return composeDefinitions(name, doc, content)
	case strings.HasPrefix(name, ".github/workflows/") && strings.Count(strings.TrimPrefix(name, ".github/workflows/"), "/") == 0:
		return githubDefinitions(doc, content)
	case base == ".gitlab-ci.yml" || base == ".gitlab-ci.yaml":
		return gitlabDefinitions(doc, content)
	case base == "chart.yaml":
		return helmChartDefinition(doc, content)
	case base == "serverless.yml" || base == "serverless.yaml":
		return serverlessDefinitions(doc, content)
	case base == "skaffold.yaml" || base == "skaffold.yml":
		return skaffoldDefinitions(doc, content)
	}
	api, _ := stringValue(doc, "apiVersion")
	kind, _ := stringValue(doc, "kind")
	if strings.HasPrefix(api, "tekton.dev/") {
		return resourceDefinition(doc, content, "workflow", "tekton", kind)
	}
	if api != "" && kind != "" {
		return resourceDefinition(doc, content, kubernetesDefinitionKind(kind), "kubernetes", kind)
	}
	if _, ok := lookup(doc, "Resources"); ok {
		return cloudFormationDefinitions(doc, content)
	}
	return nil, false, nil
}

func skaffoldDefinitions(doc map[interface{}]interface{}, content []byte) ([]Definition, bool, error) {
	build, ok := object(doc, "build")
	if !ok {
		return nil, false, nil
	}
	artifacts, ok := sequence(build, "artifacts")
	if !ok || len(artifacts) == 0 {
		return nil, false, nil
	}
	defs := []Definition{}
	for _, raw := range artifacts {
		artifact, ok := asObject(raw)
		if !ok {
			continue
		}
		image, imageOK := stringValue(artifact, "image")
		if !imageOK || blank(image) {
			continue
		}
		contextDir, contextOK := stringValue(artifact, "context")
		contextBasis := "skaffold-artifact"
		if !contextOK || contextDir == "" {
			contextDir = "."
			contextBasis = "skaffold-default-context"
		}
		imageLine := lineOf(content, "image: "+image)
		contextLine := lineOf(content, "context: "+contextDir)
		imageEvidence := Evidence{Field: "image", Value: bounded(image), Line: imageLine, Basis: "skaffold-artifact"}
		contextEvidence := Evidence{Field: "context", Value: bounded(contextDir), Line: contextLine, Basis: contextBasis}
		coverage := "complete"
		imageQualification := "declared"
		contextQualification := sourceQualification(contextDir)
		if dynamic(image) {
			coverage, imageQualification = "qualified", "unresolved"
		}
		if contextQualification != "local" {
			coverage = "qualified"
		}
		d := Definition{Kind: "container_build", Provider: "skaffold", Name: bounded(image), Coverage: coverage,
			Evidence: []Evidence{imageEvidence, contextEvidence}, References: []Reference{
				{Kind: "image", Value: bounded(image), Qualification: imageQualification, Evidence: imageEvidence},
				{Kind: "build_context", Value: bounded(contextDir), Qualification: contextQualification, Evidence: contextEvidence},
			}}
		if docker, ok := object(artifact, "docker"); ok {
			if dockerfile, ok := stringValue(docker, "dockerfile"); ok && dockerfile != "" {
				q := "local"
				if dynamic(dockerfile) || !safeRelative(dockerfile) {
					q, d.Coverage = "unresolved", "qualified"
				}
				d.References = append(d.References, Reference{Kind: "dockerfile", Value: bounded(dockerfile), Qualification: q, Evidence: Evidence{Field: "dockerfile", Value: bounded(dockerfile), Line: lineOf(content, "dockerfile: "+dockerfile), Basis: "skaffold-artifact"}})
			}
		}
		defs = append(defs, d)
	}
	return defs, len(defs) > 0, nil
}

func disambiguateDocumentDefinitions(defs []Definition) []Definition {
	seen := make(map[string]int, len(defs))
	for i := range defs {
		key := defs[i].Kind + "\x00" + defs[i].Provider + "\x00" + defs[i].Name
		seen[key]++
		if seen[key] > 1 {
			defs[i].Name = bounded(fmt.Sprintf("%s#document-%d", defs[i].Name, seen[key]))
		}
	}
	return defs
}

func composeDefinitions(filename string, doc map[interface{}]interface{}, content []byte) ([]Definition, bool, error) {
	services, ok := object(doc, "services")
	if !ok || len(services) == 0 {
		return nil, false, nil
	}
	defs := []Definition{}
	for _, name := range sortedKeys(services) {
		body, ok := asObject(services[name])
		if !ok || blank(name) {
			continue
		}
		d := Definition{Kind: "service", Provider: "compose", Name: bounded(name), Coverage: "complete", Evidence: []Evidence{{Field: "service", Value: bounded(name), Line: lineOf(content, name+":"), Basis: "compose-services-map"}}, References: []Reference{}}
		if build, exists := lookup(body, "build"); exists {
			if s, ok := build.(string); ok {
				d.References = append(d.References, composeRef(filename, "build_context", s, content))
			} else if b, ok := asObject(build); ok {
				if s, ok := stringValue(b, "context"); ok {
					d.References = append(d.References, composeRef(filename, "build_context", s, content))
				}
				if s, ok := stringValue(b, "dockerfile"); ok {
					d.References = append(d.References, composeRef(filename, "dockerfile", s, content))
				}
				if s, ok := stringValue(b, "target"); ok {
					d.References = append(d.References, composeRef(filename, "build_target", s, content))
				}
			}
		}
		if image, ok := stringValue(body, "image"); ok {
			q := "external"
			if dynamic(image) {
				q = "unresolved"
				d.Coverage = "qualified"
			}
			d.References = append(d.References, Reference{Kind: "image", Value: bounded(image), Qualification: q, Evidence: Evidence{Field: "image", Value: bounded(image), Line: lineOf(content, "image:"), Basis: "compose-field"}})
		}
		if deps, exists := lookup(body, "depends_on"); exists {
			for _, dep := range namesOf(deps) {
				d.References = append(d.References, Reference{Kind: "service_dependency", Value: bounded(dep), Qualification: "local", Evidence: Evidence{Field: "depends_on", Value: bounded(dep), Line: lineOf(content, "depends_on:"), Basis: "compose-field"}})
			}
		}
		defs = append(defs, d)
	}
	return defs, len(defs) > 0, nil
}

func githubDefinitions(doc map[interface{}]interface{}, content []byte) ([]Definition, bool, error) {
	jobs, ok := object(doc, "jobs")
	if !ok || len(jobs) == 0 {
		return nil, false, nil
	}
	workflowName, _ := stringValue(doc, "name")
	if blank(workflowName) {
		workflowName = path.Base("workflow")
	}
	d := Definition{Kind: "workflow", Provider: "github-actions", Name: bounded(workflowName), Coverage: "qualified", Evidence: []Evidence{{Field: "jobs", Value: fmt.Sprint(len(jobs)), Line: lineOf(content, "jobs:"), Basis: "github-workflow-map"}}, References: []Reference{}}
	if line := topLevelKeyLine(content, "on"); line > 0 {
		d.Evidence = append(d.Evidence, Evidence{Field: "triggers", Value: "declared", Line: line, Basis: "github-workflow-field"})
	}

	// Workflow-level defaults.run.working-directory (lowest non-implicit precedence).
	wfWDVal, wfWDPresent, wfWDDynamic := workflowDefaultsWorkdir(doc)
	if wfWDPresent {
		q := "local"
		if wfWDDynamic || !safeRelative(wfWDVal) {
			q = "unresolved"
		}
		d.Evidence = append(d.Evidence, Evidence{Field: "defaults.run.working-directory", Value: bounded(wfWDVal), Line: lineOf(content, "working-directory:"), Basis: "github-workflow-default"})
		if !wfWDDynamic {
			d.References = append(d.References, Reference{Kind: "working_directory", Value: bounded(wfWDVal), Qualification: q, Evidence: Evidence{Field: "defaults.run.working-directory", Value: bounded(wfWDVal), Line: lineOf(content, "working-directory:"), Basis: "github-workflow-default"}})
		}
	}

	for _, jobName := range sortedKeys(jobs) {
		job, ok := asObject(jobs[jobName])
		if !ok {
			continue
		}
		if uses, ok := stringValue(job, "uses"); ok {
			d.References = append(d.References, workflowRef("reusable_workflow", uses, content))
		}
		if perms, exists := lookup(job, "permissions"); exists {
			d.Evidence = append(d.Evidence, Evidence{Field: "job_permissions", Value: structuralType(perms), Line: lineOf(content, "permissions:"), Basis: "github-workflow-field"})
		}

		// Job `needs` references (#11): declare dependency edges between jobs.
		if needsVal, exists := lookup(job, "needs"); exists {
			for _, dep := range namesOf(needsVal) {
				d.References = append(d.References, Reference{Kind: "job_needs", Value: bounded(dep), Qualification: "local", Evidence: Evidence{Field: "needs", Value: bounded(dep), Line: lineOf(content, "needs:"), Basis: "github-job-dependency"}})
			}
		}

		// Job-level defaults.run.working-directory (#48).
		// Record this even when a workflow-level default also exists; the job
		// default takes precedence for this job and is a distinct declaration.
		jobWDVal, jobWDPresent, jobWDDynamic := jobDefaultsWorkdir(job)
		if jobWDPresent {
			q := "local"
			if jobWDDynamic || !safeRelative(jobWDVal) {
				q = "unresolved"
			}
			d.Evidence = append(d.Evidence, Evidence{Field: "job." + bounded(jobName) + ".defaults.run.working-directory", Value: bounded(jobWDVal), Line: lineOf(content, "working-directory:"), Basis: "github-job-default"})
			if !jobWDDynamic {
				ref := Reference{Kind: "working_directory", Value: bounded(jobWDVal), Qualification: q, Evidence: Evidence{Field: "defaults.run.working-directory", Value: bounded(jobWDVal), Line: lineOf(content, "working-directory:"), Basis: "github-job-default"}}
				ref = withCheckout(ref, jobWDVal, jobCheckouts(job))
				if ref.CheckoutUnknown && ref.Qualification == "local" {
					ref.Qualification = "unresolved"
				}
				d.References = append(d.References, ref)
			}
		}

		if steps, ok := sequence(job, "steps"); ok {
			var earlier []workflowCheckout
			for _, raw := range steps {
				step, ok := asObject(raw)
				if !ok {
					continue
				}
				if uses, ok := stringValue(step, "uses"); ok {
					d.References = append(d.References, workflowRef("action", uses, content))
					// docker/build-push-action consumes an explicit local context. Keep
					// this lexical: the action's default Git context and expressions
					// cannot be resolved from the selected repository inventory.
					if strings.HasPrefix(strings.ToLower(uses), "docker/build-push-action@") {
						if inputs, ok := object(step, "with"); ok {
							if context, ok := stringValue(inputs, "context"); ok {
								ref := withCheckout(Reference{Kind: "build_context", Value: bounded(context), Qualification: sourceQualification(context), Evidence: Evidence{Field: "with.context", Value: bounded(context), Line: lineOf(content, "context:"), Basis: "github-build-push-action"}}, context, earlier)
								if ref.CheckoutUnknown && ref.Qualification == "local" {
									ref.Qualification = "unresolved"
								} else if ref.CheckoutNamed && ref.Qualification == "local" {
									ref.Qualification = "external"
								}
								d.References = append(d.References, ref)
							}
						}
					}
				}
				// Record checkout path declarations (#48): actions/checkout with an explicit
				// path: input establishes a checkout-relative coordinate for subsequent steps.
				// A checkout that names a repository is outside the scanned tree.
				if checkPath, namedRepository, hasPath := checkoutPath(step); hasPath {
					q := "local"
					if !safeRelative(checkPath) {
						q = "unresolved"
					} else if namedRepository {
						q = "external"
					}
					d.References = append(d.References, Reference{Kind: "checkout_path", Value: bounded(checkPath), Qualification: q, Evidence: Evidence{Field: "with.path", Value: bounded(checkPath), Line: lineOf(content, "path:"), Basis: "github-checkout-path"}})
				}
				// Step-level working-directory with full precedence chain (#48).
				stepWDVal, stepWDPresent := "", false
				stepWDDynamic := false
				if wd, present := stringValue(step, "working-directory"); present {
					stepWDVal, stepWDPresent, stepWDDynamic = wd, true, dynamic(wd)
				}
				prec := resolveWorkdir(
					stepWDPresent, stepWDDynamic, stepWDVal,
					jobWDPresent, jobWDDynamic, jobWDVal,
					wfWDPresent, wfWDDynamic, wfWDVal,
				)
				// Only emit a working_directory reference at step level when the step
				// itself carries an explicit declaration (higher-precedence levels are
				// recorded once at the job/workflow scope above).
				if stepWDPresent {
					q := "local"
					if prec.expressionBlocked || !safeRelative(prec.dir) {
						q = "unresolved"
					}
					val := bounded(prec.dir)
					if prec.expressionBlocked {
						val = "unresolved"
					}
					ref := Reference{Kind: "working_directory", Value: val, Qualification: q, Evidence: Evidence{Field: "working-directory", Value: val, Line: lineOf(content, "working-directory:"), Basis: "github-step-field"}}
					ref = withCheckout(ref, prec.dir, earlier)
					if ref.CheckoutUnknown && ref.Qualification == "local" {
						ref.Qualification = "unresolved"
					}
					d.References = append(d.References, ref)
				}
				if context, found := checkoutContext(step); found {
					earlier = append(earlier, context)
				}
			}
		}
	}
	if _, exists := lookup(doc, "permissions"); exists {
		d.Evidence = append(d.Evidence, Evidence{Field: "workflow_permissions", Line: lineOf(content, "permissions:"), Basis: "github-workflow-field"})
	}
	if bytes.Contains(content, []byte("${{")) {
		d.References = append(d.References, Reference{Kind: "expression", Value: "unresolved", Qualification: "unresolved", Evidence: Evidence{Field: "expression", Line: lineOf(content, "${{"), Basis: "unexpanded-expression"}})
	}
	return []Definition{d}, true, nil
}

func gitlabDefinitions(doc map[interface{}]interface{}, content []byte) ([]Definition, bool, error) {
	reserved := map[string]bool{"stages": true, "variables": true, "include": true, "workflow": true, "default": true, "image": true, "services": true, "before_script": true, "after_script": true, "cache": true}
	d := Definition{Kind: "workflow", Provider: "gitlab-ci", Name: "pipeline", Coverage: "qualified", Evidence: []Evidence{}, References: []Reference{}}
	for _, key := range sortedKeys(doc) {
		if reserved[key] || strings.HasPrefix(key, ".") {
			continue
		}
		if job, ok := asObject(doc[key]); ok {
			if _, script := lookup(job, "script"); script {
				d.Evidence = append(d.Evidence, Evidence{Field: "job", Value: bounded(key), Line: lineOf(content, key+":"), Basis: "gitlab-job-map"})
			}
		}
	}
	if include, ok := lookup(doc, "include"); ok {
		for _, v := range namesOf(include) {
			q := "external"
			if strings.HasPrefix(v, "local:") || strings.HasPrefix(v, ".") {
				q = "local"
			}
			if dynamic(v) {
				q = "unresolved"
			}
			d.References = append(d.References, Reference{Kind: "include", Value: bounded(v), Qualification: q, Evidence: Evidence{Field: "include", Value: bounded(v), Line: lineOf(content, "include:"), Basis: "gitlab-field"}})
		}
	}
	if len(d.Evidence) == 0 && len(d.References) == 0 {
		return nil, false, nil
	}
	return []Definition{d}, true, nil
}

func helmChartDefinition(doc map[interface{}]interface{}, content []byte) ([]Definition, bool, error) {
	api, a := stringValue(doc, "apiVersion")
	name, n := stringValue(doc, "name")
	if !a || !n || blank(name) {
		return nil, false, nil
	}
	// Helm chart type: absent or "application" → infrastructure (entry point);
	// "library" → library (excluded from entry points).
	chartType, _ := stringValue(doc, "type")
	kind := "infrastructure"
	if chartType == "library" {
		kind = "library"
	}
	d := Definition{Kind: kind, Provider: "helm", Name: bounded(name), Coverage: "qualified",
		Evidence: []Evidence{
			{Field: "apiVersion", Value: bounded(api), Line: lineOf(content, "apiVersion:"), Basis: "helm-chart-field"},
			{Field: "name", Value: bounded(name), Line: lineOf(content, "name:"), Basis: "helm-chart-field"},
		},
		References: []Reference{},
	}
	if chartType != "" {
		d.Evidence = append(d.Evidence, Evidence{Field: "type", Value: bounded(chartType), Line: lineOf(content, "type:"), Basis: "helm-chart-field"})
	}
	if v, ok := stringValue(doc, "version"); ok && v != "" {
		d.Evidence = append(d.Evidence, Evidence{Field: "version", Value: bounded(v), Line: lineOf(content, "version:"), Basis: "helm-chart-field"})
	}
	if v, ok := stringValue(doc, "appVersion"); ok && v != "" {
		d.Evidence = append(d.Evidence, Evidence{Field: "appVersion", Value: bounded(v), Line: lineOf(content, "appVersion:"), Basis: "helm-chart-field"})
	}
	for _, dep := range namesOfKey(doc, "dependencies") {
		d.References = append(d.References, Reference{Kind: "chart_dependency", Value: bounded(dep), Qualification: "external", Evidence: Evidence{Field: "dependencies", Value: bounded(dep), Line: lineOf(content, "dependencies:"), Basis: "helm-chart-field"}})
	}
	return []Definition{d}, true, nil
}

// parseHelmValuesRefs extracts image references from a Helm values.yaml. It
// looks for the canonical Helm image pattern:
//
//	image:
//	  repository: myrepo/myimage
//	  tag: "1.2.3"
//
// Only the first level of YAML keys is inspected; nested sub-chart image
// sections are skipped. The extracted reference uses "repository:tag" as the
// image name (e.g. "myrepo/myimage:1.2.3"). When tag is absent or a template
// placeholder ("latest" or a string containing "{{"), only the repository is
// recorded. Screen these references here because collection attaches
// them to the chart after the ordinary definition pass.
func parseHelmValuesRefs(content []byte) []Reference {
	if bytes.IndexByte(content, 0) >= 0 {
		return nil
	}
	if tooDeep(content, 64) {
		return nil
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	var doc map[interface{}]interface{}
	if err := decoder.Decode(&doc); err != nil || doc == nil {
		return nil
	}
	var refs []Reference
	for _, k := range sortedKeys(doc) {
		sub, ok := asObject(doc[k])
		if !ok {
			continue
		}
		repo, hasRepo := stringValue(sub, "repository")
		if !hasRepo || repo == "" || strings.Contains(repo, "{{") {
			continue
		}
		tag, _ := stringValue(sub, "tag")
		repo, safe := cleanImageRepository(repo)
		image, state := repo, "external"
		if tag != "" && tag != "latest" && !strings.Contains(tag, "{{") && !dockerDigest.MatchString(repo) {
			if !dockerTag.MatchString(strings.TrimSuffix(tag, dockerDigest.FindString(tag))) || versiontext.Credential(tag) {
				safe = false
			} else {
				image += ":" + tag
			}
		}
		if !safe || len(image) > DefaultStringBytes {
			image, state = withheldText, withheldState
		}
		refs = append(refs, Reference{
			Kind:          "image",
			Value:         image,
			Qualification: state,
			Evidence: Evidence{
				Field: "image.repository",
				Value: bounded(repo),
				Line:  lineOf(content, "repository:"),
				Basis: "helm-values-field",
			},
		})
	}
	return refs
}

func serverlessDefinitions(doc map[interface{}]interface{}, content []byte) ([]Definition, bool, error) {
	service, ok := stringValue(doc, "service")
	if !ok || blank(service) {
		return nil, false, nil
	}
	d := Definition{Kind: "service", Provider: "serverless-framework", Name: bounded(service), Coverage: "qualified", Evidence: []Evidence{{Field: "service", Value: bounded(service), Line: lineOf(content, "service:"), Basis: "serverless-field"}}, References: []Reference{}}
	if p, ok := object(doc, "provider"); ok {
		if n, ok := stringValue(p, "name"); ok {
			d.References = append(d.References, Reference{Kind: "cloud_provider", Value: bounded(n), Qualification: "external", Evidence: Evidence{Field: "provider.name", Value: bounded(n), Line: lineOf(content, "provider:"), Basis: "serverless-field"}})
		}
	}
	if f, ok := object(doc, "functions"); ok {
		for _, n := range sortedKeys(f) {
			d.Evidence = append(d.Evidence, Evidence{Field: "function", Value: bounded(n), Line: lineOf(content, n+":"), Basis: "serverless-functions-map"})
		}
	}
	if resources, ok := object(doc, "Resources"); ok {
		for _, resourceName := range sortedKeys(resources) {
			resource, ok := asObject(resources[resourceName])
			if !ok {
				continue
			}
			typ, _ := stringValue(resource, "Type")
			if typ != "AWS::Serverless::Function" {
				continue
			}
			props, ok := object(resource, "Properties")
			if !ok {
				continue
			}
			if code, ok := lookup(props, "CodeUri"); ok {
				if codePath, ok := code.(string); ok && codePath != "" {
					ref := localBuildRef("CodeUri", codePath, content, "sam-function-code-uri")
					ref.Kind = "code_uri"
					d.References = append(d.References, ref)
				}
			}
		}
	}
	if dynamic(service) {
		d.Coverage = "qualified"
	}
	return []Definition{d}, true, nil
}

func resourceDefinition(doc map[interface{}]interface{}, content []byte, kind, provider, fallback string) ([]Definition, bool, error) {
	name := fallback
	namespace := ""
	if meta, ok := object(doc, "metadata"); ok {
		if n, ok := stringValue(meta, "name"); ok {
			name = n
		}
		if ns, ok := stringValue(meta, "namespace"); ok && ns != "" {
			namespace = ns
		}
	}
	if blank(name) {
		return nil, false, nil
	}
	d := Definition{
		Kind: kind, Provider: provider, Name: bounded(name), Coverage: "qualified",
		Evidence:   []Evidence{{Field: "kind", Value: bounded(fallback), Line: lineOf(content, "kind:"), Basis: provider + "-field"}},
		References: []Reference{},
	}
	if provider == "kubernetes" || provider == "tekton" {
		d.K8sKind = bounded(fallback)
		d.Namespace = bounded(namespace)
	}
	if provider == "tekton" || (provider == "kubernetes" && kind == "workload") {
		if spec, ok := object(doc, "spec"); ok {
			for _, image := range kubernetesImages(spec, 0) {
				q := "external"
				if dynamic(image) {
					q = "unresolved"
				}
				d.References = append(d.References, Reference{Kind: "image", Value: bounded(image), Qualification: q, Evidence: Evidence{Field: "image", Value: bounded(image), Line: lineOf(content, "image:"), Basis: "kubernetes-container-field"}})
			}
		}
	}
	if provider == "kubernetes" && fallback == "CronJob" {
		if spec, ok := object(doc, "spec"); ok {
			if schedule, ok := stringValue(spec, "schedule"); ok {
				if dynamic(schedule) {
					d.References = append(d.References, Reference{Kind: "cron_schedule", Qualification: "unresolved", Evidence: Evidence{Field: "schedule", Basis: "kubernetes-cronjob-field"}})
				} else if validCronSchedule(schedule) {
					d.References = append(d.References, Reference{Kind: "cron_schedule", Value: bounded(schedule), Qualification: "declared", Evidence: Evidence{Field: "schedule", Value: bounded(schedule), Basis: "kubernetes-cronjob-field"}})
				}
			}
			if raw, found := spec["suspend"]; found {
				if value, valid := cronBoolean(raw); valid {
					d.References = append(d.References, Reference{Kind: "cron_suspend", Value: value, Qualification: "declared", Evidence: Evidence{Field: "suspend", Value: value, Basis: "kubernetes-cronjob-field"}})
				} else if templatedScalar(raw) {
					d.References = append(d.References, Reference{Kind: "cron_suspend", Qualification: "unresolved", Evidence: Evidence{Field: "suspend", Basis: "kubernetes-cronjob-field"}})
				}
			}
			if raw, found := spec["timeZone"]; found {
				if _, valid := raw.(string); valid {
					qualification := "withheld_value"
					if templatedScalar(raw) {
						qualification = "unresolved"
					}
					d.References = append(d.References, Reference{Kind: "cron_timezone", Qualification: qualification, Evidence: Evidence{Field: "timeZone", Basis: "kubernetes-cronjob-field"}})
				}
			}
		}
	}
	return []Definition{d}, true, nil
}

// kubernetesDefinitionKind separates known runtime workloads and Services
// from known infrastructure resources. Unrecognized API kinds remain visible
// as qualified generic resources instead of being assigned a guessed role.
func kubernetesDefinitionKind(resourceKind string) string {
	switch resourceKind {
	case "Pod", "ReplicationController", "ReplicaSet", "Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob":
		return "workload"
	case "Service":
		return "service"
	case "ServiceAccount", "ConfigMap", "Secret", "Namespace", "PersistentVolume", "PersistentVolumeClaim", "StorageClass", "Role", "RoleBinding", "ClusterRole", "ClusterRoleBinding", "NetworkPolicy":
		return "infrastructure"
	default:
		return "resource"
	}
}

func kubernetesImages(value interface{}, depth int) []string {
	if depth > 64 {
		return nil
	}
	out := []string{}
	switch node := value.(type) {
	case map[interface{}]interface{}:
		for key, child := range node {
			if key == "containers" || key == "initContainers" {
				if items, ok := child.([]interface{}); ok {
					for _, item := range items {
						if container, ok := asObject(item); ok {
							if image, ok := stringValue(container, "image"); ok {
								out = append(out, image)
							}
						}
					}
				}
			}
			out = append(out, kubernetesImages(child, depth+1)...)
		}
	case []interface{}:
		for _, child := range node {
			out = append(out, kubernetesImages(child, depth+1)...)
		}
	}
	return out
}

func localBuildRef(kind, value string, content []byte, basis string) Reference {
	return Reference{Kind: kind, Value: bounded(value), Qualification: sourceQualification(value), Evidence: Evidence{Field: kind, Value: bounded(value), Line: lineOf(content, kind+":"), Basis: basis}}
}
func cloudFormationDefinitions(doc map[interface{}]interface{}, content []byte) ([]Definition, bool, error) {
	resources, ok := object(doc, "Resources")
	if !ok {
		return nil, false, nil
	}
	defs := []Definition{}
	for _, n := range sortedKeys(resources) {
		r, ok := asObject(resources[n])
		if !ok || blank(n) {
			continue
		}
		typ, _ := stringValue(r, "Type")
		if typ == "" {
			continue
		}
		cfKind := "infrastructure"
		switch typ {
		case "AWS::Serverless::Function", "AWS::Lambda::Function":
			cfKind = "function"
		case "AWS::ECS::TaskDefinition", "AWS::Batch::JobDefinition", "AWS::AppRunner::Service":
			cfKind = "container_task"
		}
		d := Definition{Kind: cfKind, Provider: "cloudformation", Name: bounded(n), Coverage: "qualified", Evidence: []Evidence{{Field: "Type", Value: bounded(typ), Line: lineOf(content, "Type:"), Basis: "cloudformation-resource"}}, References: []Reference{}}
		if typ == "AWS::Serverless::Function" {
			if props, ok := object(r, "Properties"); ok {
				if code, ok := lookup(props, "CodeUri"); ok {
					if codePath, ok := code.(string); ok && codePath != "" {
						d.References = append(d.References, localBuildRef("CodeUri", codePath, content, "sam-function-code-uri"))
						d.References[len(d.References)-1].Kind = "code_uri"
					}
				}
			}
		}
		defs = append(defs, d)
	}
	return defs, len(defs) > 0, nil
}

func workflowRef(kind, value string, content []byte) Reference {
	q := "external"
	if strings.HasPrefix(value, "./") {
		q = "local"
	}
	if dynamic(value) {
		q = "unresolved"
	}
	return Reference{Kind: kind, Value: bounded(value), Qualification: q, Evidence: Evidence{Field: "uses", Value: bounded(value), Line: lineOf(content, "uses:"), Basis: "github-workflow-field"}}
}
func composeRef(filename, kind, value string, content []byte) Reference {
	q := "local"
	if kind == "build_context" && remoteSource.MatchString(value) && !dynamic(value) {
		q = "external"
	} else if dynamic(value) || !safeComposePath(filename, kind, value) {
		q = "unresolved"
	}
	return Reference{Kind: kind, Value: bounded(value), Qualification: q, Evidence: Evidence{Field: kind, Value: bounded(value), Line: lineOf(content, strings.ReplaceAll(kind, "_", "-")+":"), Basis: "compose-build-field"}}
}

// sourceQualification separates a directory in the scan from a remote source.
func sourceQualification(value string) string {
	switch {
	case dynamic(value):
		return "unresolved"
	case remoteSource.MatchString(value):
		return "external"
	case !safeRelative(value):
		return "unresolved"
	}
	return "local"
}

func safeComposePath(filename, kind, value string) bool {
	if kind == "build_target" {
		return value != "" && !dynamic(value)
	}
	if value == "" || strings.Contains(value, "\\") || strings.HasPrefix(value, "/") || regexp.MustCompile(`^[A-Za-z]:`).MatchString(value) {
		return false
	}
	// Build context is relative to the Compose file. Dockerfile is relative to
	// the build context, whose value is unavailable here, so only reject an
	// obvious root escape.
	resolved := path.Clean(path.Join(path.Dir(filename), value))
	return resolved != ".." && !strings.HasPrefix(resolved, "../")
}
func dynamic(s string) bool {
	return strings.Contains(s, "${") || strings.Contains(s, "{{") || strings.Contains(s, "$[")
}

// expandDockerVars substitutes statically known ARG and ENV values. Unknown
// variables are left as written.
func expandDockerVars(s string, vars map[string]string) string {
	return dockerVarRef.ReplaceAllStringFunc(s, func(ref string) string {
		m := dockerVarRef.FindStringSubmatch(ref)
		name := m[1]
		if name == "" {
			name = m[2]
		}
		if value, ok := vars[name]; ok {
			return value
		}
		return ref
	})
}

// dockerEnvPairs reads ENV key=value pairs, or the legacy "ENV key value" form.
func dockerEnvPairs(body string) map[string]string {
	out := map[string]string{}
	body = strings.TrimSpace(body)
	fields := dockerSplitWords(body)
	if len(fields) == 0 {
		return out
	}
	if !strings.Contains(fields[0], "=") {
		if name := fields[0]; len(fields) > 1 {
			out[name] = dockerUnquote(strings.TrimSpace(strings.TrimPrefix(body, name)))
		}
		return out
	}
	for _, field := range fields {
		name, value, ok := strings.Cut(field, "=")
		if ok && name != "" {
			out[name] = dockerUnquote(value)
		}
	}
	return out
}

// dockerSplitWords splits on whitespace outside single or double quotes.
func dockerSplitWords(s string) []string {
	var words []string
	var current strings.Builder
	quote := rune(0)
	for _, r := range s {
		switch {
		case quote != 0:
			current.WriteRune(r)
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
			current.WriteRune(r)
		case r == ' ' || r == '\t':
			if current.Len() > 0 {
				words = append(words, current.String())
				current.Reset()
			}
		default:
			current.WriteRune(r)
		}
	}
	if current.Len() > 0 {
		words = append(words, current.String())
	}
	return words
}

func dockerUnquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

// dockerOpaqueCopy records a COPY whose sources could not all be read. It is a
// private barrier: the copy may have written anywhere under its destination,
// and an unknown destination may have written anywhere at all.
func dockerOpaqueCopy(line int, stage, target string) Reference {
	return Reference{Kind: "copy_opaque", Qualification: "local", Evidence: Evidence{Field: "COPY", Line: line, Basis: "dockerfile-instruction"}, Stage: stage, TargetPath: bounded(target)}
}

// resolveDockerDestination resolves a static Dockerfile destination against
// the stage's known WORKDIR. A relative path cannot be resolved when the base
// image's inherited WORKDIR is unknown.
func resolveDockerDestination(workdir string, workdirKnown bool, destination string) (string, bool) {
	if destination == "" || dynamic(destination) || strings.Contains(destination, "$") || strings.ContainsAny(destination, "[]{}\"'\\") {
		return "", false
	}
	if path.IsAbs(destination) {
		return dockerDestinationPath(destination), true
	}
	if !workdirKnown {
		return "", false
	}
	resolved := path.Join(workdir, destination)
	if strings.HasSuffix(destination, "/") {
		resolved += "/"
	}
	return dockerDestinationPath(resolved), true
}

func dockerDestinationPath(destination string) string {
	clean := path.Clean(destination)
	if clean != "/" && strings.HasSuffix(destination, "/") {
		return clean + "/"
	}
	return clean
}

func safeRelative(s string) bool {
	return s != "" && !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "\\") && !strings.Contains(s, "\\") && !strings.HasPrefix(path.Clean(s), "../") && !regexp.MustCompile(`^[A-Za-z]:`).MatchString(s)
}

// blank reports whether a name has no visible character. Tools that require a
// name reject such a definition, so it deploys nothing.
func blank(name string) bool {
	return strings.IndexFunc(name, func(r rune) bool { return unicode.IsGraphic(r) && !unicode.IsSpace(r) }) < 0
}

func bounded(s string) string {
	if len(s) > DefaultStringBytes {
		// A truncated credential can lose the @ that marks its end.
		if strings.Contains(s, "@") {
			return withheldText
		}
		return s[:DefaultStringBytes]
	}
	return s
}
func lineOf(content []byte, needle string) int {
	i := bytes.Index(content, []byte(needle))
	if i < 0 {
		return 0
	}
	return 1 + bytes.Count(content[:i], []byte("\n"))
}

var cronFieldPattern = regexp.MustCompile(`^[0-9*/?,\-]+$`)

// validCronSchedule checks only the bounded five-field Kubernetes syntax. It
// does not prove that a controller accepts or runs the schedule.
func validCronSchedule(value string) bool {
	if value == "@yearly" || value == "@annually" || value == "@monthly" || value == "@weekly" || value == "@daily" || value == "@midnight" || value == "@hourly" {
		return true
	}
	fields := strings.Fields(value)
	if len(fields) != 5 {
		return false
	}
	ranges := [][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	for i, field := range fields {
		if !cronFieldPattern.MatchString(field) {
			return false
		}
		for _, part := range strings.Split(field, ",") {
			base := strings.Split(part, "/")[0]
			if strings.Count(part, "/") > 1 {
				return false
			}
			if base == "*" || base == "?" {
				continue
			}
			rangeParts := strings.Split(base, "-")
			if len(rangeParts) > 2 {
				return false
			}
			for _, n := range rangeParts {
				if n == "" {
					return false
				}
				parsed, err := strconv.Atoi(n)
				if err != nil || parsed < ranges[i][0] || parsed > ranges[i][1] {
					return false
				}
			}
		}
	}
	return true
}

func cronBoolean(value any) (string, bool) {
	v, ok := value.(bool)
	if !ok {
		return "", false
	}
	return strconv.FormatBool(v), true
}

func templatedScalar(value any) bool {
	v, ok := value.(string)
	return ok && dynamic(v)
}

func tooDeep(content []byte, maxDepth int) bool {
	for _, line := range strings.Split(string(content), "\n") {
		spaces := len(line) - len(strings.TrimLeft(line, " "))
		if spaces/2 > maxDepth {
			return true
		}
	}
	return false
}

func topLevelKeyLine(content []byte, key string) int {
	for i, raw := range bytes.Split(content, []byte("\n")) {
		line := string(raw)
		if strings.HasPrefix(line, key+":") {
			return i + 1
		}
	}
	return 0
}
func lookup(m map[interface{}]interface{}, key string) (interface{}, bool) {
	v, ok := m[key]
	return v, ok
}
func object(m map[interface{}]interface{}, key string) (map[interface{}]interface{}, bool) {
	v, ok := lookup(m, key)
	if !ok {
		return nil, false
	}
	return asObject(v)
}
func asObject(v interface{}) (map[interface{}]interface{}, bool) {
	m, ok := v.(map[interface{}]interface{})
	return m, ok
}
func stringValue(m map[interface{}]interface{}, key string) (string, bool) {
	v, ok := lookup(m, key)
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}
func sequence(m map[interface{}]interface{}, key string) ([]interface{}, bool) {
	v, ok := lookup(m, key)
	if !ok {
		return nil, false
	}
	s, ok := v.([]interface{})
	return s, ok
}
func sortedKeys(m map[interface{}]interface{}) []string {
	out := []string{}
	for k := range m {
		if s, ok := k.(string); ok {
			out = append(out, s)
		}
	}
	slicesSort(out)
	return out
}
func slicesSort(v []string) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j] < v[j-1]; j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}
func namesOf(v interface{}) []string {
	out := []string{}
	switch x := v.(type) {
	case string:
		out = append(out, x)
	case []interface{}:
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			} else if m, ok := asObject(e); ok {
				for _, k := range sortedKeys(m) {
					out = append(out, k+":"+fmt.Sprint(m[k]))
				}
			}
		}
	case map[interface{}]interface{}:
		out = append(out, sortedKeys(x)...)
	}
	slicesSort(out)
	return out
}
func namesOfKey(m map[interface{}]interface{}, key string) []string {
	v, ok := lookup(m, key)
	if !ok {
		return nil
	}
	return namesOf(v)
}
func structuralType(v interface{}) string {
	switch v.(type) {
	case string:
		return "scalar"
	case map[interface{}]interface{}:
		return "map"
	default:
		return "declared"
	}
}
