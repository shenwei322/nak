#!/bin/bash
# Build the proxy kernel for the target host.
#
# The binary is built statically so it runs on the server without matching a
# glibc version, and with -trimpath so the build is reproducible.
set -eu

cd "$(dirname "$0")"

OUTPUT="${1:-nak}"
TARGET_OS="${TARGET_OS:-linux}"
TARGET_ARCH="${TARGET_ARCH:-amd64}"

echo "building $OUTPUT for $TARGET_OS/$TARGET_ARCH"

CGO_ENABLED=0 GOOS="$TARGET_OS" GOARCH="$TARGET_ARCH" \
  go build -trimpath -ldflags "-s -w" -o "$OUTPUT" .

echo "built: $OUTPUT"
ls -lh "$OUTPUT" | awk '{print "size:", $5}'
