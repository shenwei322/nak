# ADR-008：内存足迹测量方法与 RSS 归还策略

| 属性 | 内容 |
|---|---|
| 状态 | 已采纳 |
| 日期 | 2026-10-24 |
| 决策者 | AI Agent |
| 关联 | 提交 326efba；`nak.service`；README「Measured footprint」 |

## 背景

ADR-001 把内存数字定为验收标准，于是「多轻才算轻」必须可测量、可复现，而不是宣传语。两个坑要先填：其一，文档口径（「占用很低」）不可信，同一台机器、同一读法下的对比才可信；其二，Go 运行时默认把已释放的堆留在进程里慢慢还——RSS 会在负载后长期虚高，被误读为连接泄漏。

## 决策

**测量纪律**：

- 数字一律取自 `/proc/<pid>/status`（VmRSS 等），同一台 1.6 GB 主机（同时跑 Postgres/Redis/网关/nginx）上对 nak 与 mihomo 各测一份；
- 负载口径明确：40 并发中继一轮的增量、四轮 160 连接的累计，都记录在案；
- 结论要连同「读法」一起写进 README，后来的测量者不必猜。

**基线数字**（2026-10-24）：

| | nak | mihomo | 比值 |
| --- | --- | --- | --- |
| 二进制（linux/amd64） | 8.82 MB | 59.10 MB | 1/6.7 |
| 空闲 RSS | 19.6 MB | 94.6 MB | 1/4.8 |
| 空闲线程 | 8 | 8 | 持平 |
| 40 并发中继 | 29.7 MB（+10.1） | — | — |

负载下的关键观察：四轮 40 连接把 RSS 从 29.7 MB 推到 39.8 MB，而打开句柄数持平在 14——增长是收集器的工作集，不是连接泄漏。

**RSS 归还**：systemd 单元里设 `GOMEMLIMIT` 软上限（让 GC 在逼近限额时更卖力）与 `GODEBUG=madvdontneed=1`（促使运行时用 madvise 把空页还给 OS）。缺了这两项，Go 会把释放的堆攥在手里，流量高峰过后 RSS 读数居高不下，监控里像泄漏。

**治理规则**：任何加宽 scope 的功能（新协议、新入站、规则能力）合入前对照这组数字重测一次；如果代价是「用户该用 mihomo」级别，功能就不该进这个内核。

## 备选方案

### 方案 周期调用 debug.FreeOSMemory 强制归还
- 优点：不依赖 GODEBUG，行为完全主动
- 缺点：停止世界的 STW 与全量清扫落在流量路径上，引入延迟抖动
- 为何不选：用运行时旋钮达到同样目的，不付停顿代价

### 方案 不设 GOMEMLIMIT，信任 GC 默认
- 优点：零配置
- 缺点：GOGC 按堆比例触发，小堆上 RSS 只涨不还
- 为何不选：README 明说「A soft GOMEMLIMIT … keep that working set from being a permanent reservation」

### 方案 用 heap profile（pprof）代替 RSS 口径
- 优点：能定位到分配点
- 缺点：pprof 量的是 Go 堆，不含二进制、栈与运行时结构；验收对象是「这台机器还剩多少内存」
- 为何不选：RSS 才是 OOM killer 看的东西；pprof 留给排查具体泄漏时用

## 影响
- nak.service（`Environment=GOMEMLIMIT=…`、`Environment=GODEBUG=madvdontneed=1`）
- README.md（Measured footprint 全节）
- scripts/measure-local.py、scripts/measure-live.sh、scripts/measure-mihomo.sh（测量工具，保证复现）

## 修订记录
| 日期 | 版本 | 修改内容 | 修改人 |
|---|---|---|---|
| 2026-10-24 | v1.0 | 初版创建（决策补记） | AI Agent |
