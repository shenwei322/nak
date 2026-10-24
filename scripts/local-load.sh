#!/bin/bash
# Reproduce the memory question without depending on an upstream network.
#
# The earlier attempt used real HTTPS through the proxy, which stalls when the
# upstream is slow and makes the measurement unreliable. A SOCKS handshake to a
# port that refuses still exercises accept, the goroutine, the dial, and the error
# path — the allocations that decide steady-state RSS — and finishes immediately.

set -u
PID=$(systemctl show nak -p MainPID --value)
BASE=$(grep VmRSS /proc/$PID/status | tr -s ' ' | cut -d' ' -f2)
echo "基线 RSS: $((BASE / 1024)) MB"

round() {
  local count="$1"
  for i in $(seq 1 "$count"); do
    (
      exec 3<>/dev/tcp/127.0.0.1/7901 2>/dev/null || exit 0
      printf '\x05\x01\x00' >&3
      head -c 2 <&3 >/dev/null 2>&1
      printf '\x05\x01\x00\x01\x7f\x00\x00\x01\x00\x01' >&3
      head -c 4 <&3 >/dev/null 2>&1
      exec 3<&-
    ) &
  done
  wait
}

for r in 1 2 3; do
  round 50
  sleep 2
  NOW=$(grep VmRSS /proc/$PID/status | tr -s ' ' | cut -d' ' -f2)
  echo "第 $r 轮（累计 $((r * 50)) 握手）后: $((NOW / 1024)) MB"
done

echo "静置 15 秒（等空闲超时回收）..."
sleep 15
END=$(grep VmRSS /proc/$PID/status | tr -s ' ' | cut -d' ' -f2)
echo "静置后: $((END / 1024)) MB"
echo "相对基线: $(( (END - BASE) / 1024 )) MB"
