# Golden corpus remaining disagreements

Four labeled relationships are still missing in 1.12.2. All four count against recall in the [results](../../docs/GOLDEN.md).

| Repository | Missing relationship | Why the map omits it |
|---|---|---|
| loki | `cmd/loki/Dockerfile` builds the root Go component | The Makefile assembles the build command through variables including `$(OCI_BUILD)`. The observer does not expand recipes to infer a root build context. |
| loki | `cmd/logcli/Dockerfile` builds the root Go component | The same variable-driven build rules leave the context unverified for this second image. |
| ruff | `Dockerfile` builds the root Cargo component | The final stage copies `/ruff` from a build stage that uses `target/$(cat rust_target.txt)/release/ruff`. The map cannot trace that dynamic path to a unique owner among the root manifests. |
| spring-petclinic | The `petclinic` Kubernetes Deployment uses PostgreSQL | The Deployment selects a profile through its environment. The map associates capabilities with components and does not resolve workload-specific profiles. |

Earlier label corrections are recorded in `golden_expectations.json` under `corrections`.
