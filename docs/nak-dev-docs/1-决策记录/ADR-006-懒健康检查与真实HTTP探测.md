# ADR-006：懒健康检查与真实 HTTP 探测

| 属性 | 内容 |
|---|---|
| 状态 | 已采纳 |
| 日期 | 2026-10-23（懒检查）/ 2026-10-24（探测目标细化） |
| 决策者 | AI Agent |
| 关联 | 提交 3fadc7e、96f9f4a；`region/region.go` 的 `checkLoop` / `sweep` / `measure`；`scripts/test-ai-endpoints.sh` |

## 背景

健康检查有两个互相拉扯的成本：查得勤，34 个节点的周期探测在内存受限主机上是一份稳定的后台负载；查得懒，故障转移就慢，region 会在坏节点上挂到下一轮。另一个陷阱是探测本身的强度：裸 TCP 握手证明不了什么——端口开着但凭据错误、或上游拒绝流量的节点，握手照样成功。

## 决策

**懒轮询（lazy polling）**：

- 每个 region 一个检查循环，节奏取该组 `interval`（秒），缺省 10 分钟；
- region 只在**带流量时**轮询：`inFlight == 0` 且已检查过至少一次的 region 跳过本轮——空闲 region 成本为零，这正是窄内核能在小机器上活的理由之一；
- 例外：启动后的首轮 sweep 必跑，保证第一个连接到来前就有一个可用节点。

**真探测（measure through the node）**：

- 探测不是握手，是一条真请求：向 region 的目标 URL（组内 `url`，缺省 `http://www.gstatic.com/generate_204`）发 `HEAD` 请求，**穿透待测节点**；
- 成功判据是读到任何 `HTTP/1.x` 状态行——4xx 也算成功，因为「API 拒绝了未认证请求」恰恰证明 TLS 会话完成、上游应答了；链路不通只会表现为超时或连接错误；
- 全体成员并发测量，最快者当选；拨号失败的节点进入 60 秒冷却（`failureCooldown`），期间不会被 Acquire 选中。

**按目的地验收（2026-10-24 增补）**：内核内建探测只证明「节点能带字节」，不证明「节点能到达 AI API」。`scripts/test-ai-endpoints.sh` 对每个 region 逐个测 OpenAI、Anthropic、Gemini、xAI、OpenRouter、Mistral 并汇成一张表；判据与内核一致——HTTP 401/404 记为可达（TLS 完成、上游应答），只有 000（连不上）记为不可达。「活着但没用」的 region 由此显形。

## 备选方案

### 方案 固定间隔全量轮询（mihomo 的默认行为）
- 优点：实现最简单，状态永远新鲜
- 缺点：34 节点 × 短周期是持续的 CPU/内存/流量开销，空闲 region 也在烧
- 为何不选：内存受限主机上，为不存在的流量付检查成本违背设计目标

### 方案 裸 TCP 握手作健康判据
- 优点：快、无请求构造
- 缺点：凭据错误、被上游 RST 的节点全部「健康」，故障转移形同虚设
- 为何不选：measure 的注释直说「Only a real request proves the node can carry data」

### 方案 要求探测返回 200
- 优点：语义更严格
- 缺点：目标页返回 204/30x 都是好链路，卡 200 会错杀可用节点
- 为何不选：健康检查要回答的是「链路通不通」，不是「目标页状态码是什么」

## 影响
- region/region.go（`checkLoop` 的跳过逻辑、`sweep` 并发测量与选点、`measure` 的 HEAD 探测、`failureCooldown`）
- config/config.go（`HealthCheckInterval` 缺省 10 分钟、组级 `interval` 覆盖）
- scripts/test-ai-endpoints.sh（按目的地验收）
- scripts/region-health.sh、scripts/check-regions.sh（诊断脚本族）

## 修订记录
| 日期 | 版本 | 修改内容 | 修改人 |
|---|---|---|---|
| 2026-10-24 | v1.0 | 初版创建（决策补记） | AI Agent |
