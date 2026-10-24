# systemd 服务说明

> 日期：2026-10-24
> 状态：现行（与仓库根部 `nak.service` 对齐）

## 概览

```ini
ExecStart=/opt/nak/nak -f /opt/nak/sub.yaml
WorkingDirectory=/opt/nak
Environment=GODEBUG=madvdontneed=1
Environment=GOMEMLIMIT=48MiB
MemoryHigh=64M / MemoryMax=128M
Restart=always, RestartSec=5, StartLimitBurst=5 / StartLimitIntervalSec=120
+ 一组安全加固（NoNewPrivileges / ProtectSystem=strict / …）
```

## 内存三件套（为什么是这三个数字）

内核只转发 TCP，内存行为可预测，三道墙各管一段：

| 配置 | 值 | 管什么 |
|---|---|---|
| `GODEBUG=madvdontneed=1` | — | 让运行时把释放的页立刻还给 OS（默认 MADV_FREE 会让 RSS 停在峰值虚高） |
| `GOMEMLIMIT=48MiB` | 软上限 | GC 逼近限额时更卖力；48 MiB 高于实测 160 连接峰值 39.8 MiB，给突发留量、不给失控留量 |
| `MemoryHigh=64M` / `MemoryMax=128M` | cgroup 硬墙 | 1.6 GB 主机上失控的 profile 应当被限流/杀死，而不是拖死整机（把「机器不可达」降级为「内核重启」） |

unit 文件内注释与 2-架构设计/内存足迹 保持同一套数字口径。

## 重启策略

`Restart=always` + 5s 间隔 + 120s 窗口内最多 5 次。理由：健康检查与故障转移都是自愈型的，进程崩溃后重启即可恢复；但配置坏了会连续退出，StartLimit 兜住防止重启风暴。

## 安全加固

内核无状态、无写盘需求（除 override），所以整组加固全开：

- `ProtectSystem=strict`（整个文件系统只读）+ `ProtectHome` + `NoNewPrivileges`；
- `MemoryDenyWriteExecute` + `SystemCallArchitectures=native` + `RestrictAddressFamilies=AF_INET AF_INET6`（只有 TCP）；
- `RestrictNamespaces` / `LockPersonality` / `ProtectKernelTunables|Modules|ControlGroups`。

**已知冲突**：`ProtectSystem=strict` 使 `/opt/nak` 只读，override 文件（缺省 `sub.yaml.override.yaml`）写不进去，控制台写端点在该部署下会失败。修复方向是补 `ReadWritePaths=/opt/nak`。详见 构建部署/已知问题 与 TODO。

## 常用运维

```sh
systemctl status nak                     # 状态
journalctl -u nak -f                     # 跟日志（启动里程碑 / Warn）
systemctl show nak -p MemoryCurrent      # 实际 RSS
ss -tlnp | grep nak                      # region 监听齐全性
systemctl restart nak                    # 菜单改完 profile 后生效（菜单会提示）
```

日志预期形态：启动时 `proxies loaded count=N`、每 region 一行 `region listener ready`、controller 启用时有 `controller listening`；运行期 `Warn` 只应出现「节点失败」「region 无可用成员」与运维动作，出现其他 Warn 值得看一眼。

## 修订记录
| 日期 | 版本 | 修改内容 | 修改人 |
|---|---|---|---|
| 2026-10-24 | v1.0 | 初版创建 | AI Agent |
