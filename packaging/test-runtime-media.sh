#!/bin/sh
# Run synthetic media and scanner checks with the final image's own FFmpeg.
# Go/fixture generation stay on the runner; the disposable container has no network.
set -eu
image=${ANTENNARR_TEST_IMAGE:?Set ANTENNARR_TEST_IMAGE}
fixtures=${ANTENNARR_TEST_FIXTURES:?Set ANTENNARR_TEST_FIXTURES}
tests=$(mktemp -d)
trap 'rm -rf "$tests"' EXIT HUP INT TERM
chmod 755 "$tests"
for package in media engine roster stream tuner; do
  CGO_ENABLED=0 GOOS=linux go test -c -o "$tests/$package.test" "./internal/$package"
done
docker run --rm --network none --user 10001:10001 --read-only --tmpfs /tmp \
  -v "$tests:/tests:ro" -v "$fixtures:/fixtures:ro" \
  -e ANTENNARR_TEST_FIXTURES=/fixtures -e ANTENNARR_TEST_THUMBNAIL_CPU="${ANTENNARR_TEST_THUMBNAIL_CPU:-0}" \
  --entrypoint /bin/sh "$image" \
  -c 'set -eu
    # apk audit reports modified or missing files on stdout with exit status zero.
    changed=$(apk audit --system /var/lib/db/sbom /usr/lib/ossl-modules-3 /usr/lib/ossl-modules-4)
    if [ -n "$changed" ]; then
      printf "Runtime files differ from the APK inventory:\n%s\n" "$changed" >&2
      exit 1
    fi
    for test in /tests/*.test; do "$test" -test.v -test.timeout=10m; done'
