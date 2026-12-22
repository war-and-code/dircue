# Scoped resolution inputs

Run from the selected repository root, keeping all paths relative to it.

```sh
dircue map scope --subtree src/service .
dircue map scope --solution Client.slnx .
dircue map scope --base release-1 --head HEAD .
```

The Go entry point is `dircuemap.Scope`. The output kind is `map_scope`, with its own exported schema. A complete selection describes associations with observed resolution inputs only. It cannot show absence outside the selection, account for unmodeled build logic or identify every behavioral effect of a source edit. No matched project or a missing solution yields partial coverage.

Selection follows a bounded repository scan. Directory mode skips the whole-tree digest. Subtrees and solution members retain shared manifests and applicable enclosing settings, even when those live outside the selection. A Git range builds each committed inventory, then compares tree entries by object ID and mode, without reading working files or invoking Git. Both sides retain any matching unit ID from either side, including removals. A rename appears as two paths. A changed solution selects the associated members. Ordinary source edits appear in changed paths even if no resolution input changed.

Use a self-contained checkout for Git scope. Each range side is limited by the inventory entry budget and 32 MiB of path names. Exceeding a comparison limit fails the request. The command avoids hashing unchanged working files but does not skip analysis of unchanged committed inputs.
