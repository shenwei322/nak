# new-api 对接契约

> 日期：2026-10-24
> 状态：现行

## 背景

`new-api`（AI API 网关）把 nak 当作一组 mihomo 同形的代理来用：按请求的目标地区选出口端口，把 SOCKS5 拨到该端口。两边各自演进，靠本契约对齐；`contract_check.py` 是契约的机器守卫。

## 网关做什么

1. **发现端口**：启动/定期 `GET /configs`，从 `listeners[]` 读 `Region` → `Port`/`Address` 映射。**不解析组名**——端口从端点读回（ADR-002）。
2. **路由请求**：按请求目标地区把出口拨到 `127.0.0.1:<region port>`，协议 SOCKS5、无认证、仅 CONNECT。
3. **观测健康**（可选）：`GET /proxies` 读每 region 的 `now`/`alive` 展示到控制台。

## nak 承诺的形状

| 项 | 承诺 |
|---|---|
| `/proxies` 组名 | `region-<LABEL>-<PORT>`，前缀与后缀缺失时自动补齐；`DIRECT` 恒在 |
| `/proxies` 字段 | `all`（成员名列表）、`now`（选中节点）、`alive`（bool）、`type`（region 实际选择算法：`url-test`/`select`/`fallback`/`load-balance`） |
| `/configs.listeners[]` | `{Region, Port, Address}` — 端口权威来源 |
| SOCKS 入站 | 无认证（方法协商回 `0x00`）、仅 CONNECT（`BIND`/`UDP ASSOCIATE` 回 `0x07`） |
| 空闲回收 | 转发连接 90s 无流量被关（网关侧连接池需容忍） |
| 故障转移 | 内核内部完成；网关看到的要么是成功转发、要么是整条失败（重试由网关决定） |

## 演进规则

1. **加字段可以，改语义/删字段必须过契约测试**——`contract_check.py` 断言 new-api 解析的精确形状，红着就不能合；
2. 组名后缀的端口与 listener 端口冲突时**listener 赢**（ADR-002），网关永远以 `/configs` 为准；
3. 内核的故障转移掩盖了「哪个节点失败」：网关需要节点级归因时用 `GET /nodes`（admin 启用时），不要从连接错误反推；
4. 写端点变更（nodes/select/members）不属于网关消费面，属于控制台；改这些不影响本契约，但见 控制端点列表。

## 已知边界

- `/configs` 不再返回 `mode` 与 `tcp-concurrent`：内核既没有规则引擎也没有并发拨号，此前返回 mihomo 的同形字段会让人以为开关生效。网关侧只读 `listeners`，不受影响；
- `/proxies` 里没有节点级延迟：要单点延迟用 `GET /proxies/{name}/delay`（控制台用，非网关消费面）。

## 修订记录
| 日期 | 版本 | 修改内容 | 修改人 |
|---|---|---|---|
| 2026-10-24 | v1.0 | 初版创建 | AI Agent |
| 2026-10-24 | v1.1 | `/proxies.type` 改为实际选择算法；`/configs` 移除 `mode`/`tcp-concurrent` | AI Agent |
