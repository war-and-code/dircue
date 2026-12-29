# Scoped resolution inputs

Choose the repository root as the path argument. Supply one selector relative to it, using forward slashes.

```sh
dircue map scope --subtree src/service .
dircue map scope --solution Client.slnx .
dircue map scope --base release-1 --head HEAD .
dircue map scope --source directory --subtree . --preset thorough --set resolution.work=200000 .
```

The Go entry point is `dircuemap.Scope`. The command writes a `map_scope` JSON document. Export its offline schema with `dircue capabilities --schema map-scope --json`.

## Selecting evidence

- `--subtree` selects units whose root or member manifests are in the directory. It also retains observed membership and coverage for solution files inside the directory. Members outside the subtree remain visible in `solution_groups` without expanding the unit selection. Use `.` for all units and groups. A project file path does not select a directory.
- `--solution` selects the observed members of a Visual Studio `.sln`, `.slnx` or `.slnf`. Check `solution_groups` for missing members, mixed projects and filter qualifications.
- `--base` and `--head` compare local commits. Each side includes its commit and tree IDs. `changed_paths` lists additions, deletions, content and mode changes in lexical order. A rename appears as two paths. Source edits appear even when no resolution input changed.

Each selected unit keeps its shared and enclosing inputs. Examples include MSBuild props, NuGet configuration, Maven parents, Gradle catalogs and npm configuration. Git ranges also follow context paths such as Maven settings, which are observed separately from the unit fingerprint. A changed solution selects the associated members. The comparison retains matching unit IDs and members on both sides, including when workspaces split or merge. It compares all normalized unit evidence, including indirect changes such as a second Maven BOM making a previously unique local import ambiguous. This also works when partial units lack fingerprint digests.

For Gradle, changing a file under an observed `buildSrc/` selects the owning unit even when the convention code has no build script. A change inside an observed `includeBuild` target selects the included build and its direct and transitive consumers. An independent nested Gradle build starts a new ownership boundary. This conservative path check can select non-code edits too. It follows observed relationships only and never evaluates convention code. If a literal composite target has no recognized input, a nonempty range reports `gradle_composite_uninspected` because ownership cannot be established.

## Interpreting coverage

`status` describes observed input associations for this selection. A complete result cannot establish absence elsewhere or model the effects of arbitrary build logic. A range with no matching input may return two empty unit lists and complete coverage. A subtree or solution without a matching unit produces partial coverage.

Check `after.reason_codes` and, for ranges, `before.reason_codes`. Reasons distinguish incomplete discovery, unassigned manifests, missing solutions, incomplete groups or units, scan limits, read failures and automatic Git fallback. `inventory_complete` describes discovery across the repository before projection. Each unit carries its own coverage and fingerprint status.

## Sources and cost

At a self-contained Git checkout root the default source selects committed HEAD. Scoped Git scans require metadata inside the selected root even with `--source git`. To inspect local edits, pass `--source directory`. Subtree and solution selectors also accept a single explicit Git revision or tree. Ranges require a self-contained checkout or bare store. Git scope never searches parent directories, invokes Git or reads working files for comparison. Ancestor input collection stops at the selected repository root.

Each scan inventories metadata and inspects bounded candidate inputs across the repository so shared settings and remote workspace members remain visible. It skips language classification, format analysis, graph construction and the directory content digest. A range compares entries during those same two scans. It still inspects unchanged committed input candidates.

Use `--preset`, `--set`, `--workers`, `--max-file-bytes`, `--cpu-limit`, `--memory-limit` and either `--budget-files` or `--tree-size` to control resources. See `dircue map settings --json` for ranges and units. Directory digest, intent and attachment settings do not apply. The language cache is unused. Each range side must stay below the inventory entry limit and within 32 MiB of path names. Hitting the entry limit or exceeding the path budget fails the comparison to avoid silently omitting changes.
