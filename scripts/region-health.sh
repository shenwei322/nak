#!/bin/bash
# Report per-region health from the controller, one region per line, so a failing
# region is visible without dumping the whole payload.
set -u
curl -s http://127.0.0.1:9091/proxies 2>/dev/null | python3 -c '
import json, sys
data = json.load(sys.stdin)["proxies"]
for name, info in sorted(data.items()):
    if not name.startswith("region-"):
        continue
    alive = info.get("alive")
    now = info.get("now") or "(无可用节点)"
    members = len(info.get("all") or [])
    print(f"  {name:20s} alive={str(alive):5s} members={members:2d}  now={now}")
' 2>&1
