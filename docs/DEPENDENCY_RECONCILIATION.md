# Direct declaration and package evidence comparisons (version 1)

`dircue map --resolution-units --attach syft-json=report.json` (or
`cyclonedx-json=report.json`) adds `dependency_reconciliation` when the map has
Maven resolution units and a supported attached package report. Without both,
the optional section is absent. Rule set `maven-direct-package-comparison-v1`
compares retained Maven direct declarations independently for every member and
report. It does not run Maven, resolve inherited versions, activate profiles, or
infer transitive completeness. Packages without direct declarations may be
transitive; they are not unexpected or failing packages.

A comparison saves the resolution unit ID, member manifest, component and tool
node IDs, the declaration's value/state/condition and source evidence, parsed
Maven group, artifact, version, type, classifier, scope and optionality, matching package node
IDs, report binding/scope/coverage and stable reason codes. The package and tool
nodes retain the imported provider evidence. The output contains no pass/fail
verdict. Managed dependencies, BOM imports, parents and plugins have `not_direct`
state and never become missing direct packages.

The states mean:

- `supported_match`: a uniquely attributed member occurrence has the same
  Maven ecosystem, group, artifact, exact version and type, with verified
  source binding. The version and qualifiers come from a Maven package URL;
  the package's separate version field must agree. A missing type defaults to
  `jar`. A literal classifier must agree on both sides. For example,
  `pkg:maven/org.example/lib@1?type=jar&classifier=tests` matches a declaration
  of the tests artifact. Distinct type and classifier pairs compare independently.
  Repeated or malformed identity qualifiers, conflicting versions of the same
  variant and duplicate occurrences remain indeterminate. Repository URLs and
  other nonidentity qualifiers are discarded during import. A missing classified artifact
  stays indeterminate because scope alone cannot establish variant coverage.
- `missing_from_report`: no member occurrence matches a comparable direct
  declaration, and caller-supplied coverage explicitly attests this member,
  scope and complete report inventory against a verified source snapshot.
  This describes that report, not the installed or effective dependency graph.
- `scope_excluded`: an explicit runtime report excludes a test, provided or
  system dependency. An excluded declaration is not missing.
- `indeterminate`: identity, member attribution, scope, binding or coverage is
  insufficient. Reasons identify the missing evidence.
- `not_direct`: the declaration describes management, imports, inheritance or
  build plugins, rather than a direct runtime/package declaration.

The [versioned example](examples/dependency-reconciliation-v1.json) includes
member evidence, reason codes and coverage for an A-only report.
The [executable example](../tests/reconciliation/test_cli_example.py) creates two
independent Maven roots sharing a parent, a remote BOM reference and two small
package reports. It checks source selection, scoped results, incomplete reports,
a README edit and a parent edit. Run it offline with Git and an existing CLI:

```sh
DIRCUE_CANDIDATE=/absolute/path/to/dircue python3 -m unittest discover -s tests/reconciliation -v
```

Omit `DIRCUE_CANDIDATE` to build the CLI from this checkout with Go.

For multi-ecosystem offline reconciliation against v2 snapshots, see [RECONCILE.md](RECONCILE.md), the [CycloneDX SBOM pipeline guide](guides/CYCLONEDX_SBOM_PIPELINE.md) and the [incremental SBOM harmonization guide](guides/INCREMENTAL_SBOM_HARMONIZATION.md).

A report covering only `a/pom.xml` cannot establish presence or absence for
`b/pom.xml`, even when both declare `org.example:lib:1.0` and belong to the same
reactor. An occurrence attributed to A never satisfies B. A single package with separate,
unambiguous paths in A and B can support both matches. A path with competing
owners cannot. A concrete path outside all known components stays in the
map without affecting any member. For example, a second copy of the same JAR
under `third_party/` outside every project leaves a match in `a/pom.xml` intact,
whether the report lists two packages or two locations on one package. If a
component covers the repository root, that directory can have an owner.

An unusable identity with reliable locations blocks absence only in affected
members. Unknown or withheld locations can affect the whole
report. Packages with explicit non-Maven coordinates and CycloneDX operating
systems, applications, containers, files, devices and firmware without package
URLs do not by themselves prevent a Maven absence observation. Duplicate coordinates remain separate
provider occurrences. Different attachments are compared separately.

Binding is not inferred from an SBOM serial number, tool name, absolute source
path or embedded metadata claiming a tree. The provider importer accepts explicit
report-digest-bound source identity and coverage assertions through
`--attach-identity` and `--attach-coverage`; those remain caller assertions about
the report's provenance and scope. Default native Syft and CycloneDX attachments
have unknown scope and partial report coverage, so they cannot establish absence.
A positive declaration/package observation does not prove transitive completeness.

Runtime reports include Maven compile/runtime scopes. Optional dependencies,
profile conditions, unresolved scopes/types/versions and version ranges are
conservative indeterminate comparisons. Managed versions are not substituted.
An exact literal match is not Maven version selection or artifact verification.

The output is bounded to 20,000 comparison rows and 8 MiB of row JSON, with a
400,000 operation budget and bounded declaration fields. Hitting a limit sets
`truncated: true`, partial coverage and `comparison_limit`; omitted comparisons
carry no result. Previously saved rows describe only their own evidence.
