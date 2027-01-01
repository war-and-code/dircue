# Publishing the release wheels to PyPI

PyPI publication is a separate, manual step after a GitHub Release is public. The
`publish-pypi.yml` workflow downloads that release's seven wheels and publishes
those exact files. It never rebuilds the Go executable or uploads a source
distribution. No workflow runs on a schedule or automatically on a tag push.
The wheel packager points relative README links and images at the matching
GitHub tag so that the PyPI description remains navigable.

[1.0.1](https://pypi.org/project/dircue/1.0.1/) was the first successful PyPI
publication. Its [workflow run](https://github.com/war-and-code/dircue/actions/runs/36602597368)
verified the upload and installed the package with the same lockfile on all
five native platforms. The pending publisher becomes a normal publisher
after its first successful upload; future versions reuse that configuration.

## One-time setup

The initial setup below is already complete for dircue. To review or replace
its publisher, use the existing PyPI project's **Publishing** settings.

1. Create a PyPI account with two-factor authentication. Confirm that the
   `dircue` project name is available. An absent project page does not reserve
   the name.
2. Check the repository's `pypi` GitHub environment before dispatch. It is
   configured to allow only `main` and to require `gingeleski` to approve
   deployment. Keep those protections in place: an environment name in YAML
   alone does not establish an approval rule.
3. In PyPI account **Publishing** settings, create a pending Trusted Publisher:
   owner `war-and-code`, repository `dircue`, workflow
   `publish-pypi.yml`, environment `pypi`, project `dircue`. The values must
   match exactly. A pending publisher does not claim the name until the first
   successful upload. No PyPI API token or GitHub secret is needed.

The PyPI account owner must do the PyPI setup. A repository maintainer can
prepare the GitHub environment. Keep the approval rule and branch restriction
in place for subsequent releases.

The 1.0.0 wheels embed a README that says no PyPI package exists. The verifier
rejects that stale description; those wheels were not uploaded to PyPI.
Version 1.0.1 uses durable README wording.

## Before each publication

- Review the published GitHub Release and its release-candidate receipt.
  Alpha, beta and RC tags require a GitHub prerelease. A final tag requires
  a regular release. Both follow the same verification and approval steps.
- Confirm the version has not already been published to PyPI. PyPI files cannot
  be replaced with different bytes under the same filename.
- Confirm the seven wheel tags cover the intended hosts: macOS 12+ on Intel
  and Apple Silicon, Windows x64, and Linux x64/ARM64 on glibc or musl.
  Python 3.10+ is needed to run the wheel launcher. There is no source
  distribution fallback for an unsupported platform.

From the repository's Actions page, dispatch **Publish verified wheels to
PyPI** from `main` and enter the new GitHub Release version without `v`.
Replace `<new-version>` below with that version, for example `2.0.0-rc.1`
for the tag `v2.0.0-rc.1`.

```sh
gh workflow run publish-pypi.yml --repo war-and-code/dircue --ref main \
  -f version='<new-version>'
```

The read-only verification job rejects a missing release, a draft, or a mismatch
between the tag and the prerelease flag. The tag must be annotated and point
to the release-candidate commit in `main` history. Verification rejects missing
or extra wheels, altered wheel contents or `RECORD`, and wheel binaries that
differ from the release's core checksums. It checks each downloaded wheel and
the manifest against the release workflow's GitHub attestation, bound to
the tag commit, and verifies the
Sigstore signature on `SHA256SUMS`. A Linux wheel is installed and executed
before publication.

The separate `publish` job waits for approval in the `pypi` environment. It
receives only the verified files, rechecks their hashes, and obtains a
short-lived PyPI credential through Trusted Publishing. Only this job has
`id-token: write`; it has no checkout or repository write permission. After
publication, the workflow waits for both public PyPI catalogs to expose all seven verified wheel filenames and SHA-256 hashes. It then creates a universal `uv.lock` and verifies that the lock contains the same complete wheel inventory. Catalog requests and lock attempts have finite timeouts and a retry budget; a partial lock is never uploaded for the host checks. Fresh installations using that same lockfile run on Linux x64/ARM64, both Mac architectures, and Windows x64.

For v2, verification compares all seven wheels with the tagged Python package, including `py.typed`, and rejects runtime dependencies, missing executable permissions and conflicting platform tags. The candidate workflow also installs a native wheel in a fresh environment on each release host and exercises the [Python API](PYTHON_API.md).

For a [prerelease](DISTRIBUTION.md#try-a-prerelease), the workflow uses the Python version (for example, `2.0.0rc1`) for wheel names and metadata, package pins, both PyPI catalogs and `uv.lock`. Each host checks `dircue --version` and the imported package’s `dircue.version()` against the original workflow input (`2.0.0-rc.1`). The same binary version must appear in fresh `uvx` runs. Isolated Python keeps local source files off the import path.

Each post-publication host checks a fresh `uvx` install with a bounded deadline and saves attempt receipts. A wrapped, pinned resolver message can indicate delayed propagation. A partial tag list, even a single platform, qualifies only when it is a strict subset of the signed inventory and omits the verified compatible wheel. Unknown compatibility, unexpected output or a hash mismatch stops the check. Each retry checks both catalogs again and uses a fresh cache. Publication itself is never retried by this check.

Investigate any post-publication failure before changing source or versions. The 1.2.0 upload succeeded while the index was still propagating; its first smoke-test lock contained five wheels. Regenerating the lock after all seven appeared made every host check pass. For an index or transient transport failure, rerun the `lock-smoke` job and its dependent install jobs, leaving the completed `publish` job untouched. For a defective wheel, prepare a new patch release or the next candidate. Published wheel files cannot be replaced.

## Confirm use from a separate project

After PyPI publication, pin the version in the project that invokes dircue.
For an RC, substitute its published Python pin (for example, `dircue==2.0.0rc1`)
for the final version in this example.

```sh
uv add 'dircue==2.0.0'
uv sync --locked
uv run dircue --version
```

Put the requirement in `[project].dependencies` when deployment environments
also need the executable. A development-only dependency group is omitted by
`uv sync --no-dev`. The lockfile should be committed and tested on each
supported operating system before relying on it in deployment.

For future versions, confirm a fresh download from PyPI before updating the
installation docs to claim availability. The matching
[GitHub Release wheels](DISTRIBUTION.md#use-a-wheel-from-github) also remain
available for direct installation.
