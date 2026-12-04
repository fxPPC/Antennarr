#!/usr/bin/env bash
# The registry step has already pulled and exercised this digest on ARM64.
set -euo pipefail

test "$GITHUB_REF" = refs/heads/1.3
test "$VERSION" = "$(bash scripts/alpha13-version.sh)"
test "$IMAGE" = antennarr/antennarr
[[ $DIGEST =~ ^sha256:[0-9a-f]{64}$ ]]
evidence="$RUNNER_TEMP/alpha-evidence"
test "$IMAGE@$DIGEST" = "$(cat "$evidence/IMAGE-DIGEST.txt")"
notes="$RUNNER_TEMP/alpha-release-notes.md"
reviewed_findings=$(jq -r '[.matches[].vulnerability | "\(.id) (\(.severity))"] | join(", ")' "$evidence/vulnerabilities-arm64.json")
scan_note='The vulnerability report is attached.'
if [[ -n $reviewed_findings ]]; then
  scan_note="The vulnerability report is attached and lists the reviewed findings for this release ($reviewed_findings)."
fi
cat > "$notes" <<NOTES
## Antennarr $VERSION

This is a Linux ARM64 Docker prerelease. It adds the redesigned web interface, URL import jobs and history, a separate retirement rule for consecutive full-account checks, and live stills captured from the existing output. Autofeed settings is a placeholder for the future bundled module.

## Install

Published image: \`$IMAGE:$VERSION\`

Verified digest: \`$IMAGE@$DIGEST\`

\`\`\`shell
docker pull --platform linux/arm64 $IMAGE@$DIGEST
docker run -d --name antennarr-alpha --restart unless-stopped \\
  -p 127.0.0.1:39192-39198:39192-39198/tcp \\
  -e ANTENNARR_PORT_RANGE=39192-39198 \\
  -v antennarr-alpha:/data \\
  $IMAGE@$DIGEST
\`\`\`

Open Antennarr at http://127.0.0.1:39192. For a tuner client on another machine, publish the required ports on your server's private LAN address.

## Upgrade and roll back

Download a full backup from the current installation before upgrading. Keep the original stable image reference, appdata location, and port mappings. Stop the stable container, then start the alpha with those mappings and a copy of the original data. Avoid running both containers against the same data directory.

To roll back, stop the alpha and start the previous image against its original appdata or a fresh directory. Restore the pre-upgrade backup through its web interface if needed. Keep the original port mappings so tuner clients keep the same addresses.

## Verification

The [native Linux ARM64 workflow]($GITHUB_SERVER_URL/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID) records the source, browser, media, upgrade/rollback, and runtime scan checks. The image was pulled by digest and smoke-tested on ARM64 before publication. $scan_note
NOTES

info="$RUNNER_TEMP/alpha-release.json"
issue_assets=("$evidence/IMAGE-DIGEST.txt" "$evidence/vulnerabilities-arm64.json"
              "$evidence/sbom-arm64.spdx.json" "$evidence/upgrade-arm64.txt" "$evidence/jellyfin-arm64.json"
              "$evidence/runtime-media-arm64.txt")
for asset in "${issue_assets[@]}"; do test -s "$asset"; done

if gh release view "$VERSION" --json isDraft,isPrerelease,targetCommitish,url > "$info"; then
  jq -e --arg commit "$GITHUB_SHA" '.isPrerelease and .targetCommitish == $commit' "$info" >/dev/null
  if jq -e '.isDraft' "$info" >/dev/null; then
    gh release upload "$VERSION" --clobber "${issue_assets[@]}"
  else
    # An already-published immutable release is complete only when its receipt matches.
    gh release download "$VERSION" --pattern IMAGE-DIGEST.txt --output "$RUNNER_TEMP/previous-digest.txt" --clobber
    cmp "$RUNNER_TEMP/previous-digest.txt" "$evidence/IMAGE-DIGEST.txt"
    jq -r .url "$info"
    exit 0
  fi
else
  gh release create "$VERSION" --target "$GITHUB_SHA" --draft --prerelease --latest=false --title "Antennarr $VERSION" \
    --notes-file "$notes" "${issue_assets[@]}"
fi
gh release edit "$VERSION" --draft=false --latest=false
gh release view "$VERSION" --json url,isDraft,isPrerelease --jq 'select(.isDraft == false and .isPrerelease) | .url'
