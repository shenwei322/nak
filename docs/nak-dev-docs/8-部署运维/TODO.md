# 待办清单

> **本文件是 nak 文档体系内待办的唯一事实源**，避免 Qomicex 教训里的双份维护分叉
> （参见其 `8-部署运维/TODO.md` 为什么收敛成指针）。
>
> 一条待办只在**今天仍然成立**时留在这里。做完的移进「已闭环」，写明用什么证明它做完了；
> 直接被事实推翻的（比如「等有真实服务端再做」，而那个库自己就提供服务端）也进「已闭环」，
> 并写清推翻它的证据——否则下一轮会照着一条已经不成立的前提继续规划。

## 活跃待办

1. **VMess 的完整往返仍未验**（P3，已从 P2 降级）。这一格本轮动了：
   `proxy/vmess_server_test.go` 现在用 Xray 自己的 `encoding.ServerSession` 解我们客户端写的
   请求头与 body 流——认证、目标地址（`example.com:443`）、四种 cipher（auto / aes-128-gcm /
   chacha20-poly1305 / none）都验过，错误 uuid 会被拒。矩阵的验证列因此从「单元」升到
   **「真对端（解码层）」**，一个新增的中间档。

   仍未做到的两件事，都说清楚而不是含糊过去：
   - **完整 xray inbound 起不来**。`StartInstance` 的 inbound 管理器在这个测试二进制里绑不上
     任何端口（试过 19100–19139、19310–19349 两段，全部 `bind: Only one usage of each socket
     address`），而同进程里 `internet.ListenSystem` 绑同一个端口正常，`netstat` 也显示该段没有
     监听。`inbound.Handler` 不导出实际绑定端口，没法再往里定位。这条路需要先在 xray 那边找到
     原因，不是靠改测试能绕的
   - **body 的完整往返没做**。sing-vmess 的客户端 `DialConn` 发完 body 不等响应头，而服务端要
     先写 AEAD 响应头；两边次序对不上，`net.Pipe` 会死锁，真 TCP 上则连接被对端中止。现在的测试
     只验证 `DecodeRequestBody` 接受该流，不验证字节流走通

   剩下的出路没变：找一个公开 VMess 端点（凭据不适合进 CI），或先解决上面的 inbound 绑定问题。
   在那之前，矩阵里「真对端（解码层）」是对当前证据最准确的描述。


2. **CI 从未在 GitHub runner 上跑过**（P2）。workflow 有 15 个步骤、覆盖三种构建标签组合，
   但仓库是私有的，本地没有 `gh`、没有 `GITHUB_TOKEN`，无法读取运行结果。
   静态层面已审计（路径分隔符、`shell=True`、可执行名、端口分段、超时预算），
   但**静态通过不等于 runner 上会通过**。要闭环需要一个有 `actions:read` 的 token，
   或把仓库临时设为公开跑一次。

3. **`v1.0.0` 没有对应的 GitHub Release**（P3）。tag 已推到远端并指向 `7caefc7`，
   但没有 Release 页面与产物附件。同样卡在缺少 API 权限。

## 已闭环

| 条目 | 结论 | 证据 |
|---|---|---|
| unit 与 override 的读写冲突（P1） | 已修 | `913e8ac`；`nak.service` 有 `ReadWritePaths=/opt/nak`，`unit_check.py` 核对覆盖 |
| `/configs.listeners` 的键大小写（P3） | **永久保留，不是待办** | `Endpoint` 无 json tag，大写键是 new-api 已解析的契约；改动要连 `contract_check.py`、`new-api对接契约.md` 与 new-api 一起改 |
| 内存明细对齐（P1） | 已重采，数字已被后续轮次刷新 | 当前 9.16 / 14.71 MB、开发机 11.6/13.1 空闲与 14.3/15.9 并发，见 `内存足迹.md` |
| ADR-010 的 B5（xhttp / 原生 QUIC） | **已完成** | `proxy/xhttp.go` 驱动 Xray 自己的 `ListenXH`；`proxy/quic.go` 驱动 sing-box 的 `v2rayquic`。full 14.71 MB |
| ADR-010 的 B6（AnyTLS / Hysteria2） | **已完成** | `proxy/anytls.go` 用 `session.NewClient`，测试驱动 anytls 库的 `NewServerSession`；`proxy/hysteria2.go` 驱动 `apernet/hysteria` 的 `hysserver.NewServer`，另有错密码用例 |
| 「AnyTLS 留待有真实服务端时再做」（原第 6 条） | **前提不成立，已推翻** | 该库自己就导出 `proxy/session.NewServerSession`，测试一直在用它。`go.mod` 的 `replace anytls => github.com/anytls/anytls-go v0.0.13` 是引入方式，不是障碍 |
| quota 可观测（P2） | 已完成 | `/traffic` 返回 `listeners` 数组，每项 `port`/`used`/`limit`；无配额时 `limit` 为 0，控制器未接监听器信息时该键整个不出现 |
| 部署机口径的 RSS 只有 lite（P2） | **两条构建都测了** | 在部署机上用 profile 副本 + 端口移到 287xx 测，生产服务未动（同一 PID，测完 uptime 连续）。lite 12.4 / 13.4 MB，full 17.3 / 18.1 MB，32 并发真实中继 32/32 完成、各 64 KB。**首次测到的是假数字**：该主机连不上公网，直连基线 `000 0`，32 个并发全部拨号失败——改成 `DIRECT` + 本机 origin 才是真转发。两组数字都记进 `内存足迹.md` 并标明不可互比 |
| VMess 协议内 UDP（原 ADR-010 B3 的唯一缺口） | **已完成** | `proxy/vmess_udp.go` 用 `Client.DialPacketConn`，destination 绑进请求头（每目标一条隧道，`UDPDialerTo`）。验证：Xray 的 `ServerSession.DecodeRequestHeader` 读出 `RequestCommandUDP` 与 `udp:` 前缀的目标；反转「改成 DialConn」测试变红。**同时挖出并修掉一个既有缺陷**：`vless_udp.go` 多写了一个空 datagram，注释称「库会丢弃首次写的 payload」，实际 `PacketConn.Write` 照常写出 payload，而 `DialPacketConn` 已自行 `Write(nil)`，于是每条 vless 隧道前面都多一个零长包。由 `TestVLESSExchangeSendsTheHeaderDatagramThenThePayload` 按 datagram 序列断言暴露；回退修复则该测试红 |

## 修订记录

| 日期 | 变化 |
|---|---|
| 2026-10-25 | 重写：原第 4、6 条已被事实推翻（B5/B6 全部完成，AnyTLS 已实现且库自带服务端），第 3 条的数字被后续两轮刷新。活跃项收敛到 4 条，其余进「已闭环」并附证据 |
| 2026-10-25 | 部署机口径采集完成（lite + full），该条移入已闭环；活跃项收敛到 3 条 |
