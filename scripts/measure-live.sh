#!/bin/bash
# Read what the running service actually costs, and what it costs while working.
# Uses the live service rather than a second copy so the numbers describe reality.

set -u
PID=$(systemctl show nak -p MainPID --value)
echo "PID=$PID"

echo "== 二进制 =="
ls -l /opt/nak/nak | awk '{printf "  %.2f MB\n", $5/1048576}'

echo "== 空载（已运行 $(ps -o etime= -p "$PID" | tr -d ' ')）=="
awk '/^VmRSS/{printf "  RSS     %.1f MB\n", $2/1024}' /proc/$PID/status
awk '/^Threads/{printf "  线程    %s\n", $2}' /proc/$PID/status
awk '/^VmHWM/{printf "  峰值    %.1f MB\n", $2/1024}' /proc/$PID/status

echo "== 压测：40 个并发 SOCKS 连接，走真实上游 =="
for i in $(seq 1 40); do
  timeout 12 curl -s -o /dev/null --socks5-hostname 127.0.0.1:7901 \
    https://openrouter.ai/api/v1/models >/dev/null 2>&1 &
done
sleep 6
awk '/^VmRSS/{printf "  RSS     %.1f MB\n", $2/1024}' /proc/$PID/status
awk '/^Threads/{printf "  线程    %s\n", $2}' /proc/$PID/status
awk '/^VmHWM/{printf "  峰值    %.1f MB\n", $2/1024}' /proc/$PID/status
wait 2>/dev/null

echo "== 收尾后 =="
sleep 4
awk '/^VmRSS/{printf "  RSS     %.1f MB\n", $2/1024}' /proc/$PID/status
awk '/^VmHWM/{printf "  峰值    %.1f MB\n", $2/1024}' /proc/$PID/status

echo "== 与 mihomo 对比 =="
printf "  mihomo 二进制 59.10 MB / 空载 RSS 94.6 MB / 8 线程\n"
