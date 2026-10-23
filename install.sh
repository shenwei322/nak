#!/bin/bash
# Build and install the proxy kernel on this host.
#
# Replaces a general-purpose kernel with one that only forwards TCP through
# per-region SOCKS listeners. Safe to re-run.
set -eu

INSTALL_DIR="${INSTALL_DIR:-/opt/nak}"
CONFIG_SRC="${1:-}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

echo "=== 1. build ==="
cd "$SCRIPT_DIR"
TARGET_ARCH="$(uname -m)"
case "$TARGET_ARCH" in
  x86_64) TARGET_ARCH=amd64 ;;
  aarch64|arm64) TARGET_ARCH=arm64 ;;
esac
TARGET_OS=linux ./build.sh nak "$TARGET_OS" 2>/dev/null || TARGET_OS=linux TARGET_ARCH="$TARGET_ARCH" ./build.sh nak

echo
echo "=== 2. install to $INSTALL_DIR ==="
install -d "$INSTALL_DIR"
install -m 0755 nak "$INSTALL_DIR/nak"

# Keep the existing subscription profile: it already holds the nodes. Only copy a
# new one when the caller supplies it.
if [ -n "$CONFIG_SRC" ]; then
  install -m 0644 "$CONFIG_SRC" "$INSTALL_DIR/sub.yaml"
  echo "config: $INSTALL_DIR/sub.yaml (from $CONFIG_SRC)"
elif [ -f "$INSTALL_DIR/sub.yaml" ]; then
  echo "config: keeping existing $INSTALL_DIR/sub.yaml"
else
  echo "error: no profile at $INSTALL_DIR/sub.yaml; pass one as the first argument" >&2
  exit 1
fi

echo
echo "=== 3. systemd unit ==="
install -m 0644 nak.service /etc/systemd/system/nak.service
systemctl daemon-reload

echo
echo "=== 4. stop the general-purpose kernel and start this one ==="
# Both cannot hold the same ports. mihomo is disabled rather than just stopped so
# a reboot does not bring it back alongside this kernel.
if systemctl list-unit-files mihomo.service >/dev/null 2>&1; then
  systemctl disable --now mihomo 2>/dev/null || true
  echo "mihomo: disabled and stopped"
fi
systemctl enable --now nak
sleep 5

echo
echo "=== 5. verify ==="
systemctl is-active nak
echo "--- memory ---"
systemctl show nak -p MemoryCurrent -p MemoryHigh -p MemoryMax
echo "--- listeners ---"
ss -tln 2>/dev/null | grep -cE ':79[0-9][0-9]' || echo 0
echo "--- recent log ---"
journalctl -u nak -n 12 --no-pager || true

echo
echo "done."
echo "rollback: systemctl disable --now nak && systemctl enable --now mihomo"
