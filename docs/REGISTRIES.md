# Package-source declarations

Added in 0.4.0.

Read selected NuGet, npm, Maven, Gradle, Python and Cargo configuration explicitly:

```sh
dircue analyze registries --discovery --json /checkout
dircue analyze all --projects --registries --json /checkout
```

The first command combines file metadata with package-source declarations. It does not classify languages or parse project manifests. The second adds these declarations to the ordinary aggregate report and project inventory. Neither command executes package managers, expands variables, contacts registries, or searches for configuration outside the selected source, such as user or system configuration directories.

## What the evidence means

The module selects case-insensitive `NuGet.Config` basenames and exact `.npmrc`, `settings.xml`, `pom.xml`, Gradle settings/build scripts, `pip.conf`, `requirements.txt`, `requirements-*.txt`, `.cargo/config`, and `.cargo/config.toml` paths from selected regular files, including vendor and data paths. Selection identifies candidates; it does not establish that a package manager would load each file. Git mode reads the selected committed tree. Directory mode observes live files and does not establish a snapshot. The Maven and Cargo adapters never search outside the selected repository for global, user, or system settings.

NuGet observations cover supported package-source additions, clear operations, disabled-source declarations, and package-source mappings. Source order and the difference between an absent disabled value and `false` are retained. Remove-shaped XML is recorded with unsupported semantics, rather than treated as an effective removal. Nested NuGet configurations may identify ancestor configuration candidates; the module does not evaluate their merged result.

npm observations cover ordinary top-level `registry` and `@scope:registry` assignments. Supported comments and string escapes are handled explicitly. Arrays, sectioned registry declarations, quoted keys, and ambiguous syntax are qualified as unsupported. Nested `.npmrc` files remain separate project configuration candidates; no parent-directory inheritance is inferred.

Maven `pom.xml` observations cover project and profile `repositories` and `pluginRepositories`; profile IDs are qualified when possible, and both kinds remain distinct. Repository names, layouts and release or snapshot policies do not affect endpoint extraction. Dircue does not evaluate these policies. The POM reader accepts the empty, 4.0.0 and 4.1.0 POM namespaces. Parent and profile activation are not resolved, and wrapper distributions, extensions and configuration arguments are not reported as dependency repositories. Maven `settings.xml` observations cover the `id`, `mirrorOf`, and `url` fields of mirror declarations; profile IDs; repository and plugin-repository IDs and URLs under profiles; and active-profile IDs. Only empty-namespace settings and the Maven settings namespace versions 1.0.0, 1.1.0, and 1.2.0 are accepted. A profile's repositories retain its qualified profile ID as a scope when it passes the identifier allowlist. Profile activation, active-profile matching, mirrors, settings precedence, and effective repository sets are not evaluated; every Maven declaration reports `applicability=unresolved`. Credentials, proxies, local repository paths, properties, and other settings are ignored and counted as omissions. The Maven reader accepts UTF-8, BOM-marked UTF-16, ISO-8859-1 and US-ASCII. XML directives, foreign namespaces within registry declarations, malformed documents and exceeded XML bounds discard that file's facts. Unrelated POM plugin attributes, task namespaces and profile build sections are ignored. Repeated recognized fields add an omission even when a repeated value is nested or too large to retain; duplicate profile IDs remain unresolved rather than assigning their repositories to the first ID.

Gradle observes literal `url` assignments inside `maven { ... }` blocks within `repositories` in Groovy or Kotlin settings and build scripts. Supported wrappers include `uri("...")`; named settings and buildscript context is retained. The lexer recognizes division, including a Groovy method ending in `return cpus / 2`, and nested Kotlin block comments. Ambiguous Groovy slashy strings can leave coverage partial. Computed URLs, interpolation, unsupported repository forms, unusual quoting, and malformed scripts remain partial; scripts are not executed.

Python observes `--index-url`, `-i`, and `--extra-index-url` in selected requirements files and `index-url` / `extra-index-url` in the `global`, `install`, `download` and `wheel` sections of `pip.conf`. Option names are case-insensitive. Both `=` and `:` delimiters are supported. An indented `extra-index-url` list may supply one URL per line. Duplicate options, malformed values and ambiguous continuations qualify coverage. Literal `-r`, `--requirement`, `-c`, and `--constraint` references are followed only through the selected regular-file inventory, relative to the including file and confined to the scan root. Include targets can be extensionless or end in `.txt`, `.in`, `.pip` or `.req` (case insensitive). Other suffixes produce `unsupported_pip_include_target`. Cycles and unavailable, dynamic or over-budget includes make coverage partial. Incomplete counts propagate to includers. The `find-links` (including `-f`) and `no-index` options produce `unsupported_pip_source_option` and an incomplete count in requirements files and pip configuration. A reference to `pip.conf` or a different supported configuration format cannot turn it into a requirements file. At most 4096 selected file readers are retained, with 128 include edges, depth 16 and 512 Python configurations by default; no global/user configuration or environment expansion is used.

Cargo `.cargo/config` and `.cargo/config.toml` observations cover the `index` field in `[registries.<name>]`, the `default` field in `[registry]`, and `[source.<name>]` declarations. Source fields `registry`, `git`, `directory`, `local-registry`, and `replace-with` are retained only as qualified names, sanitized origins, or status-only path references. A `sparse+https://` or `sparse+http://` index is reduced to its validated HTTP origin. A bare path in a URL field is invalid; only path-valued fields such as `directory` and `local-registry` produce local-path classifications. Local paths and unresolved values never retain their input. `replace-with` records the declared source name but does not follow or validate replacement chains. Config precedence, credentials, registry access, and effective source selection are not evaluated; each Cargo declaration reports `applicability=unresolved`. Unsupported Cargo fields are omitted with fixed reason counts. A nonempty or malformed top-level `include` declaration makes coverage partial with `unsupported_cargo_include`; included files are never opened, and their paths are not retained. An empty include list does not omit any configuration.

These are declarations, not proof that a build used or contacted a source. User/system configuration, environment values, command-line options, project context, and package-manager versions can change the effective configuration. The module does not decide whether a registry is approved, private, public, commercial, or necessary for a successful build.

## Output disclosure

For supported HTTP(S) URLs, output contains only a validated origin: `scheme://host[:port]`. Userinfo, the entire URL path, query, and fragment are discarded. Local and UNC feed paths are classified without retaining their values. Uncertain authorities and unresolved variable references produce statuses without copying the original value or variable name.

Authentication, proxy, certificate, and arbitrary configuration values are not reported. Output contains no raw configuration excerpts, configuration-content hashes, or parser error messages. Malformed XML discards that configuration's declarations; diagnostics use fixed codes.

Qualified feed names, package scopes, package patterns, origins, and selected file paths can still reveal internal infrastructure or organizational names. Syntax checks do not establish that an arbitrary identifier is nonsensitive. Treat the report accordingly before sharing it outside its intended audience.

## Coverage and bounds

The scanner reuses its existing inventory. The pip include inventory retains up to 4,096 selected file readers in lexical path order, and complete bounded files are read sequentially. An unrequested module creates no registry collector or reads. Regex matching for supported values is initialized only when configuration is inspected.

| Bound | Maximum |
| --- | ---: |
| Admitted configuration files | 512 per ecosystem by default (`--registry-configurations-per-ecosystem`, maximum 4,096) |
| Complete file bytes | 256 KiB |
| Retained declarations per file | 256 |
| Retained declarations per ecosystem | 1,024 |
| XML depth | 32 |
| XML tokens | 32,768 |
| TOML depth | 32 |
| TOML tokens | 32,768 |
| npm line bytes | 8 KiB |
| Captured Maven field bytes | 8 KiB |

A positive `--max-file-bytes` can lower the complete-file limit. Each ecosystem has independent configuration and declaration budgets. Maven reserves priority for root `settings.xml`, then root `pom.xml`, nested settings and remaining POMs. Within each group, shallower paths come first, with lexical ties. Other ecosystems use lexical order. Worker arrival order does not affect selection. Declaration order follows each configuration, with explicit counts for omitted entries. XML DTDs, custom entities, unsupported namespaces, duplicate attributes, malformed encodings, and exceeded parser bounds cannot produce unqualified successful declarations. Cargo TOML is parsed with a bounded generic decoder after a bounded structural preflight; duplicate keys and malformed TOML discard that file's facts.

`scope.supported_configurations` identifies the NuGet, npm, Maven, Gradle, Python and Cargo selection rules even when no candidates were found. Other package managers are outside this module's current scope. Coverage distinguishes candidate, admitted, read, and parsed files. Check `declaration_count_complete` before using a configuration's observed count as a total. A parser limit may prevent counting the unseen remainder. A tree limit makes enumeration incomplete; an empty successful inventory is different from skipped enumeration. Cancellation fails the command without returning a success-shaped partial report. Read failures also fail by default; `--on-error continue` instead records the unreadable configuration with a per-file `file_read_error` omission and marks the report partial, keeping the remaining configurations. The caller's underlying I/O error text is never disclosed through this report in either mode.

The optional `registries` object records its rule version and source consistency, and reports `complete`, `partial`, or `skipped` coverage. Complete refers to the supported declaration inspection, not a complete or effective feed set. Adding adapters advances the registry rule version and adds supported-configuration labels; existing NuGet and npm declaration facts keep their meanings. Existing invocations retain their prior output schemas and the Linguist-compatible language interface.

## Uncovered configuration

The parser covers the selected inputs and limited syntax described above. It does not cover Yarn configuration, environment or command-line overrides, or other package sources. An empty result does not rule out registry declarations in those inputs. `enumeration_complete` describes the selected inventory under this supported scope; it does not establish registry coverage for every ecosystem.

The supported XML and TOML subsets follow the [Maven Settings Reference](https://maven.apache.org/settings.html), [Cargo Configuration Reference](https://doc.rust-lang.org/cargo/reference/config.html), [Cargo Registries Reference](https://doc.rust-lang.org/cargo/reference/registries.html), and [Cargo Source Replacement Reference](https://doc.rust-lang.org/cargo/reference/source-replacement.html). These references describe package-manager behavior; dircue reports selected declarations only and does not implement that behavior.
