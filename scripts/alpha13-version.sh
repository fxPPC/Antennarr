#!/usr/bin/env bash
# Use the version embedded in the source tree for both build and publication.
set -euo pipefail

test "$(cat RELEASE_LINE)" = 1.3
version=$(sed -n 's/^ARG VERSION=//p' Dockerfile)
if [[ ! $version =~ ^v1\.3\.0-alpha\.[1-9][0-9]*$ ]]; then
  printf '%s\n' 'Expected a versioned 1.3 alpha in Dockerfile.' >&2
  exit 1
fi
printf '%s\n' "$version"
