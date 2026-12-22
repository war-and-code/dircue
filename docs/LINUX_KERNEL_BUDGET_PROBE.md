# Operator-run Linux kernel budget probe

This opt-in harness characterizes one binary and one pinned Linux kernel checkout under a Docker cgroup v2 memory limit. It runs balanced and low-memory maps sequentially, each in a separate read-only, network-disabled container. It does not invoke a compiler, build the image, modify the checkout, or download anything. Use a local image containing Python 3 and a Linux dircue binary matching that image's architecture. The Docker daemon must provide cgroup v2 memory accounting and accept the requested CPU and memory flags. Docker itself creates the cgroups; review the command before running it on a shared host.

The default commit is `fe2ec83746e501645709761605c2464a44fd2929`, matching `tests/atlas/corpus.json`. The checkout must be the repository root with a local `.git` directory and no alternate object store. The harness verifies HEAD and its tree with Git, hashes the binary, records the local image ID, pins map selection to that tree, and rejects output if the command failed, output is malformed, tree identity differs, cgroup `memory.max` differs, RSS is unavailable, or reported OOM event counters increase. It requires readable, well-formed `memory.events` with both `oom` and `oom_kill` counters before and after the run. It also checks `oom_group_kill` if present in both readings; a missing required counter, an `oom_group_kill` key present in only one reading, a duplicate or malformed counter, or a changed OOM counter rejects the receipt. The container user must be able to read the checkout and binary. Choose an image by immutable digest when reproducibility matters.

```sh
python3 scripts/resource_kernel_probe.py \
  --binary /absolute/path/to/dircue-linux \
  --checkout /absolute/path/to/linux \
  --image existing-local-image:tag \
  --memory 512m --go-memory 256MiB --cpus 1 \
  --output kernel-budget-receipt.json --dry-run
# After reviewing the printed commands, rerun without --dry-run.
```

Each receipt records the commit, tree, binary digest, image ID, requested limits, elapsed time, process peak RSS, cgroup `memory.peak` when available, OOM counters and map status/hash for each preset. Process RSS comes from Linux `getrusage` for the one child, in bytes. Cgroup peak includes the Python supervisor and charged cache, so it is not the child's RSS. A killed container may leave no probe receipt; such a run is rejected, not interpreted as a memory result. Output is capped by a 128 MiB tmpfs and only reports up to 64 MiB are parsed. The harness compares peak RSS numerically but does not claim map equality: low-memory has coverage-affecting limits and its status must be read separately.

No Linux kernel measurement has been run as part of adding this harness. The local tests use a temporary Git fixture and simulated cgroup files only. They establish dry-run, identity and receipt behavior, not an RSS target, delegated-cgroup support, or a general memory guarantee. Repeat measurements on an otherwise idle host before drawing conclusions.
