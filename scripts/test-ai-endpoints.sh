#!/bin/bash
# Test each region against the destinations that actually matter: the AI APIs a
# mainland network cannot reach directly. A reachability check against a generic
# host proves the relay carries bytes; it does not prove the relay reaches the
# endpoints the gateway needs.
#
# Any HTTP status above 000 means the TLS session completed and the upstream
# answered. 401 or 404 is a success here: the API is refusing an unauthenticated
# request, which is exactly what a working relay should deliver.

set -u

TARGETS="api.openai.com api.anthropic.com generativelanguage.googleapis.com api.x.ai openrouter.ai api.mistral.ai"
REGIONS="7901:US 7902:JP 7903:HK 7904:SG 7905:GB"

printf '%-4s %-6s' "" ""
for t in $TARGETS; do
  printf '%-14s' "$(echo "$t" | cut -d. -f2 | cut -c1-12)"
done
echo

for pair in $REGIONS; do
  port=${pair%%:*}
  label=${pair##*:}
  printf '%-4s %-6s' "$port" "$label"
  for target in $TARGETS; do
    code=$(timeout 9 curl -s -o /dev/null -w '%{http_code}' \
      --socks5-hostname 127.0.0.1:"$port" "https://$target/" 2>/dev/null)
    [ -z "$code" ] && code="---"
    printf '%-14s' "$code"
  done
  echo
done

echo
echo "图例: 200/401/403/404 = 已到达（TLS 完成且有响应）  000/--- = 未到达"
