#!/usr/bin/env bash
# Run from a checkout with release tags. All servers use disposable data.
set -euo pipefail
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
candidate="$scratch/candidate"
baseline="$scratch/baseline"

# A new series has no stable tags until its first release. Ignore previews
# without hiding errors from git or accepting a checkout missing older tags.
stable_tags() {
  git tag --list "v$1.*" --sort=version:refname | awk '/^v[0-9]+\.[0-9]+\.(0|[1-9][0-9]*)$/'
}

build_baseline() {
  echo "Checking $1 against the candidate"
  mkdir "$scratch/$1"
  git archive "refs/tags/$1" | tar -x -C "$scratch/$1"
  go -C "$scratch/$1" build -trimpath -o "$baseline" ./cmd/antennarr
}

test "$(cat RELEASE_LINE)" = 1.4
stable_tags 1.3 > "$scratch/patches"
grep -Fxq v1.3.3 "$scratch/patches" || { echo 'Fetch the stable 1.3 tags' >&2; exit 1; }
stable_tags 1.4 >> "$scratch/patches"
previous=$(stable_tags 1.2 | tail -n 1)
test -n "$previous" || { echo 'Fetch the stable 1.2 tags' >&2; exit 1; }
go build -trimpath -o "$candidate" ./cmd/antennarr

while read -r tag; do
  build_baseline "$tag"
  python3 scripts/test-patch-compatibility.py --check-logo "$baseline" "$candidate"
done < "$scratch/patches"

build_baseline "$previous"
python3 scripts/alpha13-upgrade.py --baseline-version "$previous" "$baseline" "$candidate" "$scratch/$previous"
