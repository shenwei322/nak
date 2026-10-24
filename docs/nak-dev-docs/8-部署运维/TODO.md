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

4. **ADR-010 的剩余批次**（P2）—— B1 / B1b / B2 / B3 / B4 / B6 / B7 / B8 已完成，
   批次表见 `1-决策记录/ADR-010-双轨发行与scope扩展.md`。剩余两项都卡在没有可验证的对端：
   B5（xhttp / 原生 QUIC 传输）需要一个能验证拆分语义的服务端；B6 的 Hysteria2 需要真实服务端。
   每批合入前测 full 体积，超过 40 MB 就停下评估；当前 12.53 MB。

5. **quota 已能观测**（P2，已完成记录）—— `/traffic` 返回 `listeners` 数组，每项 `port` / `used` /
   `limit`。lister 没有配额时 `limit` 为 0；控制器没接上监听器信息时该键整个不出现而不是给 null。

6. **AnyTLS 未做：库的 module path 与仓库路径不一致**（P2）——
   `go get github.com/anytls/anytls-go@v0.0.13` 报 `module declares its path as: anytls`，
   而 `anytls` 不是合法模块路径（首段要有小数点）。可以用 `replace` 绕过，但一个连自己模块路径
   都没对齐的库，其握手实现的可信度要打折。自己按 `docs/protocol.md` 实现则没有可验证的对方。
   留待有真实 AnyTLS 服务端时再做。

7. **VMess 仍然没有一次成功握手**（P2）。Trojan 已补：`proxy/trojan_handshake_test.go` 起一个
   按规范解析请求头的 TLS 服务端，跑通 hash、地址编码与中继，错密码会断流。VMess 没补的原因是没有
   可用的第三方服务端——`sing-vmess` 只导出低层 reader/writer，`sing-trojan` 仓库不存在，
   自己写一个只能验证自洽。矩阵的「验证」列把 VMess 标成「单元」就是为了让这一点可见。

