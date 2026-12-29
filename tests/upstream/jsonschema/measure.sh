#!/bin/sh
# Microprobe: init trace only, no schema compilation requested by main.
set -eu
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/dircue-schema-audit.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM
cd "$here"
go build -o "$work/blank" ./cmd/blank
go build -o "$work/upstream" ./cmd/upstream
go build -o "$work/maintained" ./cmd/maintained
printf '%s\n' 'Blank binary initialization:'
GODEBUG=inittrace=1 "$work/blank" 2>&1
printf '%s\n' 'Maintained v5 binary initialization:'
GODEBUG=inittrace=1 "$work/maintained" 2>&1
printf '%s\n' 'Upstream v6 binary initialization:'
GODEBUG=inittrace=1 "$work/upstream" 2>&1
