# Package namespace evidence

`--namespace` accepts repeatable, caller-supplied rules. The same expressions are available through `dircuemap.Options.NamespacePatterns`. Matching uses selected source declarations and does not establish registry access, credentials, feed policy, or package availability.

| Family | Examples | Matching |
| --- | --- | --- |
| Maven | `maven:org.example`, `maven:org.example.*` | Exact group or descendant group |
| Gradle | `gradle:org.example`, `gradle:org.example.*` | Exact group or descendant group in literal dependencies and version catalogs |
| NuGet | `nuget:Example.Core`, `nuget:Example.*` | Case-insensitive exact ID or dot-delimited descendants |
| npm, pnpm, Yarn | `npm:lodash`, `npm:@example/*` | Exact package or packages within a scope |
| Python | `pypi:example_pkg`, `pypi:example_pkg.*` | PEP 503 normalized exact distribution or hyphen-delimited descendants |
| Go | `go:github.com/org/module`, `go:github.com/org/*` | Exact module path or slash-delimited descendants |
| Cargo | `cargo:example-core`, `cargo:example.*` | Exact crate or hyphen-delimited descendants |

A wildcard excludes the bare prefix. Rules are bounded, sorted, deduplicated, and identified by stable hashes. The digest and IDs for existing Maven rules retain their original format. Evidence identifies the input manifest containing each observed declaration, including shared inputs. A `partial` status means declarations or membership could not be completely inspected; an `unsupported` status means no rule applies to that ecosystem. A missing match is not proof that no such dependency exists when coverage is partial. Cargo candidates currently have partial workspace coverage.

Matches describe literal declarations, not the result of dependency resolution. npm aliases and unsupported workspace specifications are partial; Cargo renamed dependencies use the declared package name. NuGet matches record the literal ID and distinguish `package-reference` from `package-version` in project and shared XML. Legacy `packages.config` and project-specific `packages.<project>.config` entries are package references. Item removals, exclusions and updates leave coverage partial. Shared input bytes must match their recorded digest. Python `setup.cfg` dependency options are not currently extracted; their presence does not establish complete dependency coverage.

If declaration diagnostics exceed their reporting limit, affected manifests cannot be identified reliably, so namespace coverage is partial.
