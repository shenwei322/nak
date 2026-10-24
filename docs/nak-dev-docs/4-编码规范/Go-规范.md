# Go 编码规范

适用于 `github.com/shenwei322/nak` 全部包。

## 代码风格

- `gofmt` 默认格式；提交前 `go vet ./...` 干净；
- 包注释说明**这个包为什么存在、不做什么**（对照 `main.go`、`region` 的包注释），而不是复述包里有什么；
- 函数注释只在**代码本身表达不了的约束**上花笔墨：不变量、次序要求、失败时的语义（如 `Acquire` 失败时为何在内部回退计数）。不复述下一行代码干什么。

## 错误处理

- 包装用 `%w`，错误文案带上下文（`fmt.Errorf("listen %s: %w", addr, err)`）；
- **启动期 fail-fast**：配置错误、引用不存在的成员、不安全组合（公网绑定无 secret）、bind 失败——一律返回 error 让进程非 0 退出，绝不「警告后继续」；
- **运行期 log-and-continue**：单连接失败、健康检查失败、listener 级错误——记日志不退出，转发的可用性高于进程的洁癖；
- 哨兵错误与 `errors.Is` 配合（如 `net.ErrClosed`、`http.ErrServerClosed` 判定优雅关闭路径）。

## 并发

- 计数器与标量状态用 `atomic`（`inFlight`/`active`/`lastCheck`）；会被热改的集合用 `RWMutex`（region 成员表）；
- 共享可变状态先写清谁拥有写权：成员表写者只有 `Initialize` 与 admin 动作，sweep 读取前快照，避免结果切片与循环长度不一致；
- goroutine 的生命周期必须绑定 `ctx` 或拥有明确的 Close 路径，不接受「泄漏几个也没事」。

## 日志

- `log/slog` 结构化输出，键值对带上下文（`"region", label`）；
- 级别语义：`Debug` = 周期性正常事件（健康 sweep、空闲跳过）；`Warn` = 需要人看的异常（节点失败、region 无可用成员）与运维动作（节点增删）；`Info` = 启动里程碑；
- 日志是给深夜排障的人看的，写「发生了什么」不写「我做了什么」。

## 依赖纪律

- 新依赖必须对照 内存足迹 的数字评估；能用 stdlib 就不引包；
- 密码学、QUIC、VMess 这类实现复杂度不在本仓库承担范围的，用维护中的库（sing、quic-go），**不自研**；
- 解析 YAML 用 `yaml.v3` 并保留 `yaml.Node` 路径——菜单回写依赖树形态（ADR-007），换解析库先过 ADR。

## 测试

- 单元测试与被测文件同名成对，共享夹具进 `helpers_test.go`；
- 修复缺陷的顺序：先让测试失败，再修（VERIFICATION LOG 的验收方式：回退修复则测试必须红）；
- 三个分层各有归属：
  - `go test ./...` — 单元 + 离线端到端（不起真实监听的部分）；
  - `python e2e_check.py` / `admin_e2e.py` — 对构建出的二进制打真实流量；
  - `python contract_check.py` — /proxies 契约对 new-api 的形状；
- 依赖真实订阅凭据的测试（`proxy/realprofile_test.go` 读 `testdata/prod-sub.yaml`）在文件缺失时**跳过**，绝不提交凭据文件。

## 平台

- 路径拼接用 `filepath.Join`，不硬编码分隔符；部署路径常量（`/opt/nak/sub.yaml`）集中在一处并注释为什么；
- 二进制行为随 `-f` 与无参分流（ADR-005），新增 CLI 入口前先考虑是否真的需要第三种模式。

## 修订记录
| 日期 | 版本 | 修改内容 | 修改人 |
|---|---|---|---|
| 2026-10-24 | v1.0 | 初版创建 | AI Agent |
