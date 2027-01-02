#!/usr/bin/env python3
"""Refresh the package manager identifiers that other projects track.

Run by hand with `make ecosystems-refresh`. The script reads only file names
through the GitHub CLI. It keeps every existing mapping and adds new
identifiers with an empty one, so the offline test fails until somebody maps or
excludes them. No code or file pattern is copied from any project.
"""

import json
import os
import pathlib
import subprocess
import tempfile

TARGET = pathlib.Path(__file__).parent.parent / "internal/ecosystems/testdata/upstream.json"

_GITHUB_PREFIX = "https://github.com/"


def identifiers(source, paths):
    prefix, depth, suffix = source["prefix"], source["depth"], source["suffix"]
    found = set()
    for path in paths:
        if not path.startswith(prefix):
            continue
        parts = path[len(prefix):].split("/")
        if suffix and len(parts) == depth and path.endswith(suffix):
            found.add("/".join(parts).removesuffix(suffix))
        elif not suffix and len(parts) > depth:
            found.add("/".join(parts[:depth]))
    return found


def api(path):
    out = subprocess.run(
        ["gh", "api", path],
        check=True,
        capture_output=True,
        text=True,
        timeout=60,
    ).stdout
    return json.loads(out)


def main():
    data = json.loads(TARGET.read_text(encoding="utf-8"))
    for source in data["sources"]:
        repo_url = source["repository"]
        if not repo_url.startswith(_GITHUB_PREFIX):
            raise SystemExit(f"{source['name']}: repository is not a GitHub URL: {repo_url}")
        name = repo_url[len(_GITHUB_PREFIX):]
        revision = api(f"repos/{name}/commits/HEAD")["sha"]
        tree = api(f"repos/{name}/git/trees/{revision}?recursive=1")
        if tree["truncated"]:
            raise SystemExit(f"{name}: the file list is truncated")
        found = identifiers(source, [entry["path"] for entry in tree["tree"]])
        if not found:
            raise SystemExit(f"{name}: no identifiers found")
        old = source["identifiers"]
        for gone in sorted(old.keys() - found):
            print(f"{source['name']}: removed {gone}")
        for new in sorted(found - old.keys()):
            print(f"{source['name']}: map or exclude {new}")
        source["revision"] = revision
        source["identifiers"] = {key: old.get(key, "") for key in sorted(found)}
    content = json.dumps(data, indent=2) + "\n"
    tmp_fd, tmp_path = tempfile.mkstemp(dir=TARGET.parent, suffix=".tmp")
    try:
        with os.fdopen(tmp_fd, "w", encoding="utf-8") as f:
            f.write(content)
        os.replace(tmp_path, TARGET)
    except Exception:
        try:
            os.unlink(tmp_path)
        except OSError:
            pass
        raise


if __name__ == "__main__":
    main()
