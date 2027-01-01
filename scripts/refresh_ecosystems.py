#!/usr/bin/env python3
"""Refresh the package manager identifiers that other projects track.

Run by hand with `make ecosystems-refresh`. The script reads only file names
through the GitHub CLI. It keeps every existing mapping and adds new
identifiers with an empty one, so the offline test fails until somebody maps or
excludes them. No code or file pattern is copied from any project.
"""

import json
import pathlib
import subprocess

TARGET = pathlib.Path(__file__).parent.parent / "internal/ecosystems/testdata/upstream.json"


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
    out = subprocess.run(["gh", "api", path], check=True, capture_output=True, text=True).stdout
    return json.loads(out)


def main():
    data = json.loads(TARGET.read_text())
    for source in data["sources"]:
        name = source["repository"].removeprefix("https://github.com/")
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
    TARGET.write_text(json.dumps(data, indent=2) + "\n")


if __name__ == "__main__":
    main()
