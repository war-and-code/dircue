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

A wildcard excludes the bare prefix. Rules are bounded, sorted, deduplicated, and identified by stable hashes. The digest and IDs for existing Maven rules retain their original format. Evidence identifies the input manifest containing each observed declaration, including shared inputs. A `partial` status means declarations or membership could not be completely inspected; an `unsupported` status means no rule applies to that ecosystem. A missing match is not proof that no such dependency exists when coverage is partial. Cargo membership follows the selected workspace inventory and retains uncertainty for unresolved members.
