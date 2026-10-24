#!/bin/bash
# Report one line per region: whether the relay actually carries a request.
set -u
for p in 7901 7902 7903 7904 7905; do
  code=$(timeout 12 curl -s -o /dev/null -w '%{http_code}' \
    --socks5-hostname 127.0.0.1:$p https://openrouter.ai/api/v1/models 2>/dev/null)
  echo "  $p -> HTTP ${code:-timeout}"
done
