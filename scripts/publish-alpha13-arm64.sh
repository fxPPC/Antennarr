#!/usr/bin/env bash
# Publish the exact archive tested by the approved build. A rerun may
# finish verification after a registry push, but may never replace a tag.
set -euo pipefail

test "$GITHUB_REF" = refs/heads/1.3
test "$VERSION" = "$(bash scripts/alpha13-version.sh)"
test "$IMAGE" = antennarr/antennarr
test "$(uname -m)" = aarch64
test "$(git ls-remote --exit-code origin refs/heads/1.3 | cut -f1)" = "$GITHUB_SHA"
archive="$RUNNER_TEMP/alpha-candidate/candidate-arm64.tar"
evidence="$RUNNER_TEMP/alpha-evidence"
test "$(cat "$evidence/revision.txt")" = "$GITHUB_SHA"
digest=$(python3 scripts/candidate-digest.py "$archive")
test "$digest" = "$(cat "$evidence/arm64-digest.txt")"
report="$evidence/vulnerabilities-arm64.json"
jq -e '(.ignoredMatches // [] | length) == 0' "$report" >/dev/null
python3 scripts/check-image-vulnerabilities.py --require-clean --release-version "$VERSION" < "$report"

tags=$(git ls-remote --tags origin "refs/tags/$VERSION" "refs/tags/$VERSION^{}")
if [[ -n $tags ]]; then
  # For annotated tags, use the peeled commit rather than the tag object.
  tagged_commit=$(awk 'END { print $1 }' <<< "$tags")
  test "$tagged_commit" = "$GITHUB_SHA"
fi

authfile="$HOME/.docker/config.json"
target="docker://$IMAGE:$VERSION"
manifest="$RUNNER_TEMP/alpha-registry-manifest.json"
if skopeo inspect --authfile "$authfile" --raw "$target" > "$manifest" 2> "$manifest.err"; then
  test "$digest" = "sha256:$(sha256sum "$manifest" | cut -d' ' -f1)"
else
  if ! grep -Eiq 'manifest unknown|manifest_unknown|name unknown' "$manifest.err"; then
    cat "$manifest.err" >&2
    exit 1
  fi
  skopeo copy --authfile "$authfile" --preserve-digests "oci-archive:$archive" "$target"
  skopeo inspect --authfile "$authfile" --raw "$target" > "$manifest"
fi
test "$digest" = "sha256:$(sha256sum "$manifest" | cut -d' ' -f1)"
jq -e '.schemaVersion == 2 and (.mediaType == "application/vnd.oci.image.manifest.v1+json" or .mediaType == "application/vnd.docker.distribution.manifest.v2+json") and (has("manifests") | not)' "$manifest" >/dev/null
docker pull --platform linux/arm64 "$IMAGE@$digest"
test "$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$IMAGE@$digest")" = linux/arm64
test "$(docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.revision"}}' "$IMAGE@$digest")" = "$GITHUB_SHA"
test "$(docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.version"}}' "$IMAGE@$digest")" = "$VERSION"
ANTENNARR_TEST_IMAGE="$IMAGE@$digest" python3 packaging/test-permissions.py
printf '%s@%s\n' "$IMAGE" "$digest" > "$evidence/IMAGE-DIGEST.txt"
printf 'digest=%s\n' "$digest" >> "$GITHUB_OUTPUT"
printf '### Published and smoke-tested Linux ARM64 image\n\n`%s@%s`\n' "$IMAGE" "$digest" >> "$GITHUB_STEP_SUMMARY"
