# Composer resolution inputs

The Composer adapter inventories `composer.json`, its adjacent `composer.lock` when present, and literal local `path` repository manifests. Paths are resolved within the selected source, and each path relationship retains its declaring manifest. This is a bounded source inventory; it does not run Composer, resolve packages, interpret lock contents, evaluate scripts or plugins, or establish that a restore succeeded. Each manifest remains its own unit, and a referenced path manifest is an input rather than an inferred workspace member.

Computed, wildcard, absolute, escaping or missing paths and invalid repository forms qualify coverage as partial. Script and plugin declarations likewise leave coverage partial. Global Composer configuration, environment variables, remote repositories and installed plugin effects are external or unevaluated. The adapter uses the `composer-local-inputs-v1` rules within the multi-ecosystem v2 report rule set.
