#!/bin/sh
set -eu

deps=$(go list -deps .)
forbidden=$(printf '%s\n' "$deps" | grep -E '^(net/(http|rpc|smtp)|crypto/tls|golang\.org/x/crypto/ssh|github\.com/(war-and-code/dircue/v2/internal/third_party/go-git|go-git/go-git/v5)/plumbing/transport)(/|$)' || true)
if [ -n "$forbidden" ]; then
	printf 'forbidden network dependencies are linked into dircue:\n%s\n' "$forbidden" >&2
	exit 1
fi
