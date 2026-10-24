#!/bin/bash
# Measure what mihomo costs on this host, so the comparison is measured rather
# than remembered. mihomo is installed but disabled; this starts it, samples it,
# and stops it again, leaving the host as it was.

set -u

echo "== 二进制 =="
ls -l /opt/mihomo/mihomo | awk '{printf "  %.1f MB\n", $5/1048576}'

if systemctl is-active --quiet mihomo; then
  echo "mihomo 已在运行，跳过启动"
  STARTED=0
else
  systemctl start mihomo
  STARTED=1
  sleep 6
fi

PID=$(systemctl show mihomo -p MainPID --value)
if [ -z "$PID" ] || [ "$PID" = "0" ]; then
  echo "无法获取 mihomo 进程号"
  exit 1
fi

echo "== 空闲 =="
grep -E '^(VmRSS|Threads)' /proc/$PID/status | awk '{printf "  %-10s %s\n", $1, $2/1024 " MB"}'
awk '/^VmRSS/{printf "  RSS        %.1f MB\n", $2/1024}' /proc/$PID/status
awk '/^Threads/{printf "  线程       %s\n", $2}' /proc/$PID/status
awk '/^VmHWM/{printf "  峰值       %.1f MB\n", $2/1024}' /proc/$PID/status

echo "== 压力：20 个并发探测 =="
for i in $(seq 1 20); do
  timeout 8 curl -s -o /dev/null --socks5 127.0.0.1:7901 https://www.gstatic.com/generate_204 &
done
sleep 4
awk '/^VmRSS/{printf "  RSS        %.1f MB\n", $2/1024}' /proc/$PID/status
awk '/^Threads/{printf "  线程       %s\n", $2}' /proc/$PID/status
awk '/^VmHWM/{printf "  峰值       %.1f MB\n", $2/1024}' /proc/$PID/status
wait 2>/dev/null

if [ "$STARTED" = "1" ]; then
  systemctl stop mihomo
  echo "== 已恢复：mihomo 停止 =="
  systemctl is-active mihomo || true
fi
