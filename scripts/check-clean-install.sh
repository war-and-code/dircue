#!/bin/sh
set -eu

repo=$(git rev-parse --show-toplevel)
tmp=$(mktemp -d)
# The module cache is read-only, so make it writable before removing it.
trap 'chmod -R u+w "$tmp" 2>/dev/null; rm -rf "$tmp"' EXIT INT TERM
mkdir -p "$tmp/source" "$tmp/gopath" "$tmp/gomodcache" "$tmp/bin"
git -C "$repo" archive HEAD | tar -x -C "$tmp/source"
go run "$tmp/source/scripts/modulezip/main.go" "$tmp/source" "$tmp/proxy"

module=github.com/war-and-code/dircue/v2
export GOWORK=off GOPROXY="file://$tmp/proxy,https://proxy.golang.org" GONOSUMDB="$module"
export GOPATH="$tmp/gopath" GOMODCACHE="$tmp/gomodcache" GOBIN="$tmp/bin"

while read -r version; do
	go install "$module@$version" "$module/cmd/dirq@$version"
	for name in dircue dirq; do
		test "$("$GOBIN/$name" --version)" = "$name ${version#v}"
	done
	"$GOBIN/dircue" capabilities --schema snapshot > "$tmp/schema.json"
	"$GOBIN/dirq" capabilities --schema snapshot | cmp - "$tmp/schema.json"
done < "$tmp/proxy/$module/@v/list"
