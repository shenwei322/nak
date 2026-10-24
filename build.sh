#!/bin/bash
# Build the proxy kernel for the target host.
#
# The binary is built statically so it runs on the server without matching a
# glibc version, and with -trimpath so the build is reproducible.
#
# Two feature sets exist because uTLS (REALITY, ClientHello fingerprints) and the
# h2/grpc transports cost about 1.8 MB together, which is more than the size
# budget allows. The default build stays at 9.2 MB; TAGS=full adds those features
# and lands at 11.0 MB.
set -eu

cd "$(dirname "$0")"

OUTPUT="${1:-nak}"
TARGET_OS="${TARGET_OS:-linux}"
TARGET_ARCH="${TARGET_ARCH:-amd64}"
TAGS="${TAGS:-}"

TAG_FLAG=""
if [ -n "$TAGS" ]; then
  TAG_FLAG="-tags $TAGS"
fi

echo "building $OUTPUT for $TARGET_OS/$TARGET_ARCH (tags: ${TAGS:-none})"

# shellcheck disable=SC2086
CGO_ENABLED=0 GOOS="$TARGET_OS" GOARCH="$TARGET_ARCH" \
  go build -trimpath $TAG_FLAG -ldflags "-s -w" -o "$OUTPUT" .

echo "built: $OUTPUT"
ls -lh "$OUTPUT" | awk '{print "size:", $5}'
