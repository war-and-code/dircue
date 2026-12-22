# Ecosystem budgets

The original shared declaration and lockfile limits remain the defaults. To isolate pools, set `declarations.documents` or `declarations.input_bytes` with `map --set`; the other pool uses its historical default per family. `dircuemap.Options` exposes `DeclarationMaxDocuments` and `DeclarationMaxInputBytes`. The `analyze` modes that use declarations accept `--declarations-per-ecosystem` and `--declaration-input-bytes`.

Registry configuration selection already uses per-ecosystem pools. Configure its count with `map --set registries.max_configurations`, `dircuemap.Options.RegistryMaxConfigurations`, or `analyze registries --registry-configurations-per-ecosystem`. Reports attribute configuration omissions by ecosystem and budget.

For lockfile analysis, `--lockfiles-per-ecosystem`, `--lockfile-bytes`, and `--lockfile-input-bytes` enable independent npm and NuGet pools. Unset values use the historical limits per ecosystem. Input bytes include the selected NuGet project and import files required for static association. Report limits identify isolated pools; budget omissions record the ecosystem and exhausted bound. These options affect coverage, not dependency resolution. All analysis remains offline.
