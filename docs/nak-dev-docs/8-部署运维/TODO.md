# 待办清单

> **本文件是 nak 文档体系内待办的唯一事实源**，避免 Qomicex 教训里的双份维护分叉
> （参见其 `8-部署运维/TODO.md` 为什么收敛成指针）。
>
> 一条待办只在**今天仍然成立**时留在这里。做完的移进「已闭环」，写明用什么证明它做完了；
> 直接被事实推翻的（比如「等有真实服务端再做」，而那个库自己就提供服务端）也进「已闭环」，
> 并写清推翻它的证据——否则下一轮会照着一条已经不成立的前提继续规划。

## 活跃待办

1. **VMess 仍然没有一次成功握手**（P2）。这是矩阵「验证」列里唯一一个「单元」级的出站协议，
   也是 full 构建里唯一没有第三方对端证明能通的协议。

   卡点具体：`metacubex/sing-vmess` 只导出低层 reader/writer，不导出服务端；`sing-trojan`
   仓库不存在；自己写一个服务端只能验证自洽，与「自建制」同级，证明力还不如现在。

   三条出路，按代价排序：
   - 找一个公开的 VMess 测试端点（需要能长期访问的凭据，不适合放进 CI）
   - 用 Xray-core 起一个 VMess 入站。xray-core 确实在测试依赖里，但目前只为 xhttp 引入了
     `transport/internet/splithttp`（`proxy/xhttp_test.go` 驱动它的 `ListenXH`），
     没有引入任何服务端 fixture 包。要走这条路得先确认哪个包能起 VMess 服务端，
     再照 xhttp 的手法接进来
   - 保持「单元」标注不动，在矩阵里说明这是刻意的诚实标注

   当前选第三条。要动它先确认前两条里有可行的。

2. **部署机口径的 RSS 仍未采**（P2）。`内存足迹.md` 里 19.6 / 29.7 MB 来自部署机
   `/proc/<pid>/status` 的 `VmRSS`，但那台机器跑的是 **lite**（`nak.service` 的
   `ExecStart=/opt/nak/nak`）。full 的部署机口径没有数字，矩阵里已按「未测」标注。
   要补这一格，得在目标主机上装 full 再跑 `scripts/measure-live.sh`。

3. **CI 从未在 GitHub runner 上跑过**（P2）。workflow 有 14 个步骤、覆盖三种构建标签组合，
   但仓库是私有的，本地没有 `gh`、没有 `GITHUB_TOKEN`，无法读取运行结果。
   静态层面已审计（路径分隔符、`shell=True`、可执行名、端口分段、超时预算），
   但**静态通过不等于 runner 上会通过**。要闭环需要一个有 `actions:read` 的 token，
   或把仓库临时设为公开跑一次。

4. **`v1.0.0` 没有对应的 GitHub Release**（P3）。tag 已推到远端并指向 `7caefc7`，
   但没有 Release 页面与产物附件。同样卡在缺少 API 权限。

## 已闭环

| 条目 | 结论 | 证据 |
|---|---|---|
| unit 与 override 的读写冲突（P1） | 已修 | `913e8ac`；`nak.service` 有 `ReadWritePaths=/opt/nak`，`unit_check.py` 核对覆盖 |
| `/configs.listeners` 的键大小写（P3） | **永久保留，不是待办** | `Endpoint` 无 json tag，大写键是 new-api 已解析的契约；改动要连 `contract_check.py`、`new-api对接契约.md` 与 new-api 一起改 |
| 内存明细对齐（P1） | 已重采，数字已被后续轮次刷新 | 当前 9.16 / 14.66 MB、开发机 11.6/13.1 空闲与 14.3/15.9 并发，见 `内存足迹.md` |
| ADR-010 的 B5（xhttp / 原生 QUIC） | **已完成** | `proxy/xhttp.go` 驱动 Xray 自己的 `ListenXH`；`proxy/quic.go` 驱动 sing-box 的 `v2rayquic`。full 14.66 MB |
| ADR-010 的 B6（AnyTLS / Hysteria2） | **已完成** | `proxy/anytls.go` 用 `session.NewClient`，测试驱动 anytls 库的 `NewServerSession`；`proxy/hysteria2.go` 驱动 `apernet/hysteria` 的 `hysserver.NewServer`，另有错密码用例 |
| 「AnyTLS 留待有真实服务端时再做」（原第 6 条） | **前提不成立，已推翻** | 该库自己就导出 `proxy/session.NewServerSession`，测试一直在用它。`go.mod` 的 `replace anytls => github.com/anytls/anytls-go v0.0.13` 是引入方式，不是障碍 |
| quota 可观测（P2） | 已完成 | `/traffic` 返回 `listeners` 数组，每项 `port`/`used`/`limit`；无配额时 `limit` 为 0，控制器未接监听器信息时该键整个不出现 |

## 修订记录

| 日期 | 变化 |
|---|---|
| 2026-10-25 | 重写：原第 4、6 条已被事实推翻（B5/B6 全部完成，AnyTLS 已实现且库自带服务端），第 3 条的数字被后续两轮刷新。活跃项收敛到 4 条，其余进「已闭环」并附证据 |
