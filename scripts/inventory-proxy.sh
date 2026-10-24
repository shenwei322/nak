#!/bin/bash
# Inventory every other proxy kernel before removing it, so the deletion covers the
# unit, the binary, the config, and any leftovers rather than only the obvious path.
set -u

echo "== systemd 单元（含禁用）=="
systemctl list-unit-files 2>/dev/null | grep -Ei 'mihomo|clash|sing-box|v2ray|xray|trojan|hysteria' || echo "  无"

echo "== 运行状态 =="
for u in mihomo clash sing-box v2ray xray; do
  state=$(systemctl is-active "$u" 2>/dev/null)
  enabled=$(systemctl is-enabled "$u" 2>/dev/null)
  if [ "$state" != "inactive" ] || [ "$enabled" != "not-found" ]; then
    echo "  $u: active=$state enabled=$enabled"
  fi
done

echo "== 目录 =="
for d in /opt/mihomo /etc/mihomo /root/.config/mihomo /usr/local/bin/mihomo /opt/clash /etc/clash; do
  [ -e "$d" ] && du -sh "$d" 2>/dev/null
done

echo "== 进程 =="
ps aux | grep -Ei '[m]ihomo|[c]lash|[s]ing-box|[v]2ray|[x]ray' || echo "  无"

echo "== 占用端口 =="
ss -lntp 2>/dev/null | grep -E ':(7890|7891|7892|9090|9091)\b' || echo "  无"

echo "== nak 与 mihomo 是否有共享配置 =="
grep -rl 'mihomo' /opt/nak/ /etc/systemd/system/nak.service 2>/dev/null || echo "  无引用"
