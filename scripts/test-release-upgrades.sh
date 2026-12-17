#!/usr/bin/env bash
# Run from a checkout with release tags. All servers use disposable data.
set -euo pipefail
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
candidate="$scratch/candidate"
baseline="$scratch/baseline"

# Only canonical stable releases count. Fail if the checkout lacks either series.
stable_tags() {
  git tag --list "v$1.*" --sort=version:refname | grep -E '^v[0-9]+\.[0-9]+\.(0|[1-9][0-9]*)$'
}

build_baseline() {
  echo "Checking $1 against the candidate"
  mkdir "$scratch/$1"
  git archive "refs/tags/$1" | tar -x -C "$scratch/$1"
  go -C "$scratch/$1" build -trimpath -o "$baseline" ./cmd/antennarr
}

test "$(cat RELEASE_LINE)" = 1.3
stable_tags 1.3 > "$scratch/patches"
previous=$(stable_tags 1.2 | tail -n 1)
go build -trimpath -o "$candidate" ./cmd/antennarr

while read -r tag; do
  build_baseline "$tag"
  python3 scripts/test-patch-compatibility.py "$baseline" "$candidate"
done < "$scratch/patches"

build_baseline "$previous"
python3 scripts/alpha13-upgrade.py --baseline-version "$previous" "$baseline" "$candidate" "$scratch/$previous"
