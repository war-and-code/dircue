# Optional forest details

Use `dircue map --forest --forest-details --json /drive` to inventory **nested** repositories and loose files. Use `--summary` for a compact view. The input directory is the container, so pass a repository's parent directory to include that repository as a root.

## Archive members

The optional `archives` array lists regular members separately from the on-disk file counts. The original archive file still belongs to its filesystem population. Supported filenames include ZIP, JAR, WAR, EAR, AAR, APK, wheel, NuGet package, tar, tar.gz and tar.bz2. ZIP and tar listings skip root directory entries named `.` or `./` and strip one leading `./` from member names. Interior `.` segments and repeated prefixes remain invalid. No member is extracted. Archive names with absolute paths, drive prefixes, traversal, control characters or backslashes stop the listing with partial coverage.

- `language` and `role` are filename hints from the bundled language catalog. Ambiguous language guesses are omitted. The archive reader does not inspect member content.
- `layout_hint` identifies possible OCI images from `oci-layout` plus `index.json`, or Docker archives from `manifest.json` plus layer or blob names. It does not verify manifests, inspect nested layers or reconstruct a filesystem.
- `complete` describes a bounded member-name listing. It does not verify checksums, encryption, file contents or archive integrity. ZIP64, spanning, xz, zstd and 7z are unsupported. Unsupported formats stay partial.

Fixed limits bound parser work and output size across the forest. The archive walk inspects up to 100,000 filesystem entries and returns at most 256 archives. It excludes VCS metadata, bare repositories, opaque bundles and summarized trees. Each archive has a 16 MiB input cap, a 4,096 entry cap and a 16 MiB expanded size cap. ZIP directories are limited to 2 MiB. The 100 to 1 expansion limit applies to the archive as a whole. For ZIP, the sum of declared regular member sizes may reach 64 KiB even when it exceeds that ratio. For tar, the limit applies to the expanded stream, including headers. Across archives the caps are 64 MiB input, 64 MiB expanded, 16,384 returned members and 4 MiB of member names. Individual names are limited to 2,048 bytes. An expansion, byte or member limit produces `partial` with `bomb_limit`. See the `archives` coverage question for incomplete traversal or listing, including the archive count cap.

## Opaque storage and additional repositories

`opaque_bundles` includes macOS applications, frameworks and asset catalogs with an Info.plist marker, plus photo and music libraries. A metadata-only walk sums regular-file lengths. Symlinks, special entries, read errors and limits make that sum partial. Byte counts exclude directory metadata and describe logical sizes, which can exceed allocated disk space. Single-file hints include virtual disks (`.vmdk`, `.vhd`, `.vhdx`, `.qcow2`) and Core Data stores (`.storedata`). SQLite candidates (`.sqlite`, `.sqlite3`, `.db`, `.db3`) require the SQLite header. Databases are never queried.

Opaque paths are excluded from residual content, dirty worktree reads and archive listing. Their presence leaves the whole-directory digest unknown. A Git root's committed-tree map remains a separate view. Set `--set content.summarize_trees=off` to include environment and build-output directories in ordinary discovery instead of summarizing them.

Mercurial `.hg` directories and SVN `.svn` directories containing `entries` or `wc.db` yield roots with unknown identity and `vcs_not_git`. Git worktree markers take precedence. Only static HTTP, HTTPS and SSH `default` and `default-push` paths in the local Mercurial hgrc are inspected. User information, query strings and fragments are stripped. No includes, Mercurial revisions or SVN database fields are evaluated.

## Working trees and staging

`working_tree_files` counts observed regular files outside nested roots, metadata, opaque paths and summarized trees. `working_tree_only_files` counts observed regular paths absent from the selected committed tree. These storage counts include ignored files. A complete comparison emits `working_tree_only_files` even when the count is zero. If the filesystem count is incomplete or the committed-tree inventory is unavailable or exceeds 10,000 paths, the second count is omitted with `worktree_counts_incomplete`.

For Git worktrees and submodules, `dirty` records two separate comparisons.

- `modified` and `deleted` compare regular worktree files to the Git index. `untracked` counts regular files outside the index after applying bounded local ignore patterns. Up to 20 sorted paths accompany each count.
- `staged` compares index entries to the same Git tree selected for the root map. It reports added, modified and deleted entries, including mode changes. Renames appear as additions and deletions. If either input is incomplete or ambiguous, `staged` is omitted.

These observations always have partial coverage. Check `reasons` before interpreting a zero. Global ignore configuration, clean filters, executable-bit changes in the worktree, symlinks, submodule contents, conflict stages and sparse indexes can affect Git's results. Local `.gitignore` and `info/exclude` handling is approximate, with 128 KiB of input, 256 patterns and 1,024 bytes per pattern. Worktree content comparisons stream up to 8 MiB per file and 64 MiB per root. The index must use version 2 or 3 and fit in 8 MiB. The index and untracked traversal each allow 10,000 entries. Smaller inventory and content settings further limit these comparisons. Only relative Git directory pointers of at most 4,096 bytes that stay inside the forest are followed. An unreadable or invalid `commondir` leaves identity unknown with `commondir_invalid`. A valid Git store in the worktree cannot substitute for the missing shared store.

## Coverage and limits

Discovery recognizes up to 1,000 repositories and 4,096 opaque nodes. Discovery, each opaque or environment summary and each worktree count have separate one-million-entry walks. A directory wider than a walk's remaining allowance is omitted as a unit to avoid filesystem-order-dependent samples. Incomplete root enumeration suppresses residual and optional content reads so unseen roots cannot be misclassified as loose files. In that case the residual map reports unknown coverage with `discovery_incomplete`. The forest omits `residual_totals` when discovery prevents the scan or when the inventory budget skips it. Always check coverage before interpreting an empty or absent population.

Commit metadata reads verify the selected object ID and limit the advertised and streamed commit size to 1 MiB. Missing objects and unsupported metadata leave identity unknown. Packed-object decoding, ordinary map scans and live filesystem changes remain separate resource and consistency considerations. The limits are per operation, with no hard process memory guarantee. No VCS command, inspected program or archive member is executed.
