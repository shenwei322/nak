# 待办清单

> **本文件是 nak 文档体系内待办的唯一事实源**，避免 Qomicex 教训里的双份维护分叉
> （参见其 `8-部署运维/TODO.md` 为什么收敛成指针）。

## 活跃待办

1. ~~**修复 unit 与 override 的读写冲突**（P1）~~ —— **已修**（`913e8ac`）。
   `nak.service` 增加 `ReadWritePaths=/opt/nak`；`unit_check.py` 核对 profile 目录是否被这些
   路径覆盖，回退修复则检查失败；写盘失败的错误信息现在会点名 `ReadWritePaths`。
   原描述保留如下，作为这条记录的历史：
   `nak.service` 的 `ProtectSystem=strict` 使 `/opt/nak` 只读，override 文件写不进去，
   控制台写端点在部署形态下失败。补 `ReadWritePaths=/opt/nak`（或把 `override-path`
   指向 unit 可写路径），并补一条 e2e 断言「POST /nodes 后重启，节点仍在」。
   背景：8-部署运维/构建部署 · 已知问题。

2. ~~**`/configs.listeners` 的 JSON 键首字母大小写**（P3）~~ —— **永久保留，不是待办**。
`Endpoint` 结构体没有 json tag，所以键是 `Region`/`Port`/`Address`，与 `/proxies` 的小写不一致。
**这个不一致本身就是契约**：new-api 已按大写解析。改名不会让代码更整齐，只会让网关读不到端口，
而端口是这个内核对外唯一的接口。同类的不一致在没有下游依赖时仍按「与 `/proxies` 对齐」处理；
这一条有下游依赖，所以锁死。改它必须同时改 `contract_check.py`、`new-api对接契约.md` 和 new-api 本身。
原描述保留如下：
   `Endpoint` 结构体导出字段（`Region`/`Port`/`Address`）没有 json tag，响应键为
   首字母大写，与 `/proxies` 的小写风格不一致。new-api 已按现状解析，改动属于
   契约变更，须连 `contract_check.py` 一起改（见 3-API规范/new-api对接契约）。

3. ~~**内存明细对齐 ADR-009 与 RSS**（P1）~~ —— **已重采**（`8fce899`）。
二进制 9.21 / 12.53 MB；本机 WorkingSet 空闲 11.9 / 12.8 MB，一千条连接后 14.4 / 15.2 MB，
goroutine 12 → 12。数字已写进内存足迹与 README。原描述保留如下：
   体积已定稿：linux/amd64 交叉编译产物实测默认 9.20 MB、`-tags full` 12.13 MB。
   RSS 已在本机 WSL2 Linux 6.18 复采（基线 8.14 / 默认 8.99 / full 9.48 MB 空闲），
   但部署机口径（1.6 GB 主机、真实上游流量）仍未重采。合入部署前按
   `2-架构设计/内存足迹.md` 的口径跑 `scripts/measure-live.sh`，把数字写回该文档与
   README 的 footprint 表。

4. **ADR-010 的 B2–B8 批次**（P2）
   B1（Shadowsocks 经典 AEAD）已完成。剩余顺序与判据见
   `1-决策记录/ADR-010-双轨发行与scope扩展.md` 的分批路线表：B1b 需要先评估 BLAKE3
   依赖体积，B2 规则引擎与 B3 UDP 中继是补齐数据面的下一批。每批合入前测 full 体积，
   超过 40 MB 就停下评估。

## 已归档

- **`tolerance` 的去留**（2026-10-24）：已在 `region.sweep` 实现容差（当前节点在最快者
  + tolerance 内则保持），同时消费 `lazy` 并补上 `select`/`fallback`/`load-balance`
  三种组类型。见 ADR-009。
- 菜单六缺陷见 `1-决策记录/VERIFICATION_LOG-菜单六缺陷探测修复.md`。

## 维护规则

- 一条待办 = 可执行的一个动作 + 验收方式；
- 完成后移入「已归档」并链到闭环记录，不直接删除；
- 新增长期取舍类决定（tolerance 类）先开 ADR 草案再挂待办。
