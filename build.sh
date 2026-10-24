#!/bin/bash
# Build the proxy kernel for the target host.
#
# Two distributions share this script (ADR-010):
#   ./build.sh            lite, the narrow kernel: ADR-001 scope, ~9.2 MB
#   TAGS=full ./build.sh  full, lite plus REALITY, h2/grpc, Shadowsocks, ~11.0 MB
#
# The binary is static and built with -trimpath so it runs on the server without
# matching a glibc version and the build is reproducible.
set -eu

cd "$(dirname "$0")"

TARGET_OS="${TARGET_OS:-linux}"
TARGET_ARCH="${TARGET_ARCH:-amd64}"
TAGS="${TAGS:-}"

if [ -n "$TAGS" ]; then
  DEFAULT_OUTPUT="bin/nak-full"
else
  DEFAULT_OUTPUT="bin/nak"
fi
OUTPUT="${1:-$DEFAULT_OUTPUT}"
mkdir -p "$(dirname "$OUTPUT")"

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
