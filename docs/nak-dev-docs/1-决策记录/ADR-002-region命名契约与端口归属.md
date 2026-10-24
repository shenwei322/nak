# ADR-002：region 命名契约 `region-<LABEL>-<PORT>` 与端口归属

| 属性 | 内容 |
|---|---|
| 状态 | 已采纳 |
| 日期 | 2026-10-23 |
| 决策者 | AI Agent |
| 关联 | 提交 3fadc7e；`region/region.go` 的 `parseRegionGroup`；`control/server.go` 的 `handleProxies` |

## 背景

网关需要把「目标国家」映射到「本机端口」：发往美国的请求拨 `127.0.0.1:<US端口>`。这意味着内核与网关之间必须有一份稳定的「region → 端口」映射。最容易漂移的做法是两边各自约定一张端口表；其次是网关解析组名取端口——但组名是字符串，真正的绑定端口是 listener 的声明，两者可能不一致。

## 决策

契约落在 Clash profile 自己的组名上：名为 `region-<LABEL>-<PORT>` 的 proxy-group 构成一个 region，`LABEL` 是 region 名，`PORT` 是网关可读的映射提示。两条归属规则：

1. **listener 自身声明的端口永远赢**。组名里的端口只是给人看、给网关读的提示，绝不能反向覆盖真正的 bind 端口；组名不带端口时回退用 listener 端口，而不是相反。改组名搬不走监听。
2. **网关从控制端点读回端口，不解析名字**。`GET /configs` 的 `listeners` 数组携带 `region / port / address`，`GET /proxies` 返回的组名也保证规范化为 `region-` 前缀 + `-<port>` 后缀（缺失则补齐，已有的不重复）。名字与端口在两个端点上都自洽，两侧永不漂移。

一个不含 `region-` 前缀的组仍然构成 region（取组名作 label），以兼容手写 profile；直连单个节点的 listener 不构成 region，跳过并告警，不虚构语义。

## 备选方案

### 方案 维护一张固定的端口分配表（US=7901，JP=7902…）
- 优点：实现最简单
- 缺点：表是第二事实源，订阅 profile 换端口后必然漂移；加 region 要改两处
- 为何不选：凡是能从 profile 本身推导的东西都不该另立事实源

### 方案 网关解析组名取端口
- 优点：一个端点（/proxies）就够
- 缺点：组名与实际绑定端口是两个东西，靠命名规范维系一致性，靠约定而非机制
- 为何不选：README 里写明「The gateway reads the port back from the control endpoint rather than parsing the name」——用读回代替解析

### 方案 内核额外提供 region→port 的专用端点
- 优点：payload 语义更直白
- 缺点：`/configs` 的 `listeners` 已携带全部信息，再加端点是重复 surface
- 为何不选：`/proxies`、`/configs` 与 mihomo 同形，网关复用现有解析器

## 影响
- region/region.go（`parseRegionGroup`、`Initialize` 的端口归属逻辑、`Endpoint`）
- control/server.go（`handleProxies` 的组名规范化、`handleConfigs` 的 listeners）
- menu/edit.go（改 listener 端口时联动重命名组名，保证名字与绑定一致，见 ADR-007）
- README.md（Region contract 一节）

## 修订记录
| 日期 | 版本 | 修改内容 | 修改人 |
|---|---|---|---|
| 2026-10-24 | v1.0 | 初版创建（决策补记） | AI Agent |
