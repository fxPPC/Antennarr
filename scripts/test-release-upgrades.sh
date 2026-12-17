#!/usr/bin/env bash
# Run from a checkout with release tags. All servers use disposable data.
set -euo pipefail
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
candidate="$scratch/candidate"
go build -trimpath -o "$candidate" ./cmd/antennarr

case "$(cat RELEASE_LINE)" in
  1.2) schema=11 ;;
  1.3) schema=12 ;;
  *) echo "Define the upgrade tests for this release line" >&2; exit 1 ;;
esac

build_baseline() {
  echo "Checking $1 against the candidate"
  # The last 1.2 beta needs two checks against the same binary.
  baseline="$scratch/$1.bin"
  if [[ -x "$baseline" ]]; then return; fi
  mkdir "$scratch/$1"
  git archive "refs/tags/$1" | tar -x -C "$scratch/$1"
  go -C "$scratch/$1" build -trimpath -o "$baseline" ./cmd/antennarr
}

stable_tags() {
  git tag --list "v$1.*" --sort=version:refname | grep -E '^v[0-9]+\.[0-9]+\.(0|[1-9][0-9]*)$'
}

# A shallow checkout without tags must fail, not silently pass the matrix.
stable_tags 1.1 > "$scratch/tags"
while read -r tag; do
  build_baseline "$tag"
  python3 scripts/alpha12/upgrade.py --schema "$schema" "$baseline" "$candidate"
done < "$scratch/tags"

for tag in v1.2.0-alpha.4 v1.2.0-beta.1 v1.2.0-beta.2 v1.2.0-beta.3; do
  build_baseline "$tag"
  python3 scripts/alpha12/upgrade.py --previous-alpha-source "$scratch/$tag" "$baseline" "$candidate"
done

# Beta 3 also introduced schema 11. Reuse the binary we just exercised.
echo v1.2.0-beta.3 > "$scratch/tags"
stable_tags 1.2 >> "$scratch/tags"
while read -r tag; do
  build_baseline "$tag"
  if [[ $schema == 12 ]]; then
    python3 scripts/alpha13-upgrade.py --baseline-version "$tag" "$baseline" "$candidate" "$scratch/$tag"
  else
    python3 scripts/test-patch-compatibility.py "$baseline" "$candidate"
  fi
done < "$scratch/tags"

if [[ $schema == 12 ]]; then
  stable_tags 1.3 > "$scratch/tags"
  while read -r tag; do
    build_baseline "$tag"
    python3 scripts/test-patch-compatibility.py "$baseline" "$candidate"
  done < "$scratch/tags"
fi
