# Package namespace evidence

`--namespace` accepts repeatable, caller-supplied rules. The same expressions are available through `dircuemap.Options.NamespacePatterns`. Matching uses selected source declarations and does not establish registry access, credentials, feed policy, or package availability.

| Family | Examples | Matching |
| --- | --- | --- |
| Maven | `maven:org.example`, `maven:org.example.*` | Exact group or descendant group |
| Gradle | `gradle:org.example`, `gradle:org.example.*` | Exact group or descendant group in literal dependencies and version catalogs |
| NuGet | `nuget:Example.Core`, `nuget:Example.*` | Case-insensitive exact ID or dot-delimited descendants |
| npm, pnpm, Yarn, Bun | `npm:lodash`, `npm:@example/*` | Exact package or packages within a scope |
| Python | `pypi:example_pkg`, `pypi:example_pkg.*` | PEP 503 normalized exact distribution or hyphen-delimited descendants |
| Go | `go:github.com/org/module`, `go:github.com/org/*` | Exact path or slash-delimited descendants in Go requirements, remote replacement targets and tools |
| Cargo | `cargo:example-core`, `cargo:example-*`, `cargo:example.*` | Exact crate or descendants, treating underscores and hyphens as equivalent separators |

A wildcard excludes the bare prefix. Rules are bounded, sorted, deduplicated, and identified by stable hashes. The digest and IDs for existing Maven rules retain their original format. Evidence identifies the input manifest containing each observed declaration, including shared inputs. A `partial` status means declarations or membership could not be completely inspected; an `unsupported` status means no rule applies to that ecosystem. A missing match is not proof that no such dependency exists when coverage is partial. Cargo membership follows the selected workspace inventory and retains uncertainty for unresolved members.

## How to read a match

- NuGet records literal IDs for `PackageReference`, `PackageVersion`, `GlobalPackageReference` and `PackageDownload`. Element and attribute casing does not affect matching. Legacy `packages.config` and `packages.<project>.config` entries are package references. Removals, exclusions and updates leave coverage partial.
- npm, pnpm, Yarn and Bun retain literal names for unresolved workspace and URL dependencies. Coverage stays partial and the URL is omitted. An explicit alias key cannot establish the target package name.
- Python inspects literal Poetry dependency keys, including development groups, and follows selected requirements includes through `.txt` and `.in` files. Matches identify the declaring file. Constraint-only paths do not supply dependencies. Dynamic dependency metadata, unsupported tool tables, `setup.py` and `setup.cfg` leave coverage partial.
- Go remote replacements match the new module path. The coordinate retains both sides. A `tool` match names a package path, which can differ from the containing module path.
- Quote wildcard arguments in a shell. Both `--namespace 'cargo:acme-*'` and `--namespace 'cargo:acme.*'` match `acme-lib` and `acme_lib` and exclude `acme`. Rule IDs reflect the literal pattern. Cargo matches the declared package name of a renamed dependency. Separator normalization is a namespace matching convention. The evidence retains the original spelling and makes no claim that a private registry resolves both spellings to the same package.

Shared input bytes must match their recorded digest. If declaration diagnostics exceed their reporting limit, affected manifests cannot be identified reliably, so namespace coverage is partial.
