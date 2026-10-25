# AGENTS.md

本文件是 AI 代理在本仓库工作的**唯一入口**。所有 AI 工具（Cursor、Claude Code、Copilot、opencode 等）必须遵守本文件及下列文件：

- [`rules/AI_CONSTITUTION.md`](rules/AI_CONSTITUTION.md) — AI 宪法（硬规则）
- [`AI_POLICY.md`](AI_POLICY.md) — AI 使用政策（披露、责任）
- [`CONTRIBUTING.md`](CONTRIBUTING.md) — 贡献指南（提交信息、注释、PR）

冲突时优先级：`AI_CONSTITUTION.md` > `AI_POLICY.md` > `CONTRIBUTING.md` > 本文件。

---

## 0. 核心规则

1. **你必须理解你的代码。** 无法解释的改动不要提交。
2. **默认最小改动。** 不顺手重构、不格式化无关文件、不改公共 API。
3. **Scope 是硬边界。** lite 构建里 TUN、DNS 拦截、UDP 中继、规则引擎、geo 数据库、进程匹配按设计不存在；加宽 scope 必须先开 ADR 并同机重测内存，不是顺手加上。full 构建能承载哪些能力由 ADR-010 的批次表决定，不是由「差不多能做」决定。
4. **注释默认不写。** 只解释代码本身表达不了的约束。
5. **提交信息只写工程事实**：标题、根因、方案、验证、风险、refs。
6. **不得声称运行过未运行的命令。** 测试结果必须来自真实执行。
7. **AI 使用必须披露**（见 PR 模板）。
8. 禁止生成 emoji、夸赞、免责声明、AI 对话残留、自我评价。

禁止出现在提交信息 / 注释中：`修法一/修法二`、`方案一/方案二`、`CodeRabbit`、`评审过程`、`worktree`、`AI 对话`、`本 PR 不再`。

---

## 1. 项目概览

nak — Narrow AI Kernel。窄代理内核：每个出口 region 一个独立 SOCKS5 监听，AI API 网关靠选端口选国家。设计目标就是内存数字（见 §5），不是形容词。

| 包 | 职责 |
|---|---|
| `main.go` | 入口：`-f` = serve（systemd 用），无参数 = 交互菜单（ADR-005） |
| `config/` | Clash 兼容 profile 的**子集**解析；未读的键不解析 |
| `proxy/` | 每协议一个拨号器：vless / tuic / trojan / socks5 / http；ws 传输；QUIC |
| `region/` | region 分组、懒健康检查、故障转移、Acquire/Release |
| `socks/` | 入站：SOCKS5 CONNECT（两种构建）；full 另有 UDP ASSOCIATE、HTTP CONNECT 与 mixed |
| `admin/` | 运维编辑 + override 持久化；两条不变量的执行者 |
| `control/` | HTTP 控制端点（读免鉴权 / 写带 Bearer secret） |
| `menu/` | 交互菜单：经 yaml.Node 树回写 profile |

监听端口来自 profile 的 `listeners`（现网 79xx 段）；controller 端口来自 `external-controller`。部署形态：`/opt/nak/sub.yaml` + systemd `nak.service`。

**gitignore 的文件别碰**：`testdata/prod-sub.yaml`（真实订阅凭据，永不提交）、`sub.yaml`、`*.override.yaml`、`bin/`。

---

## 2. 必跑命令

```bash
gofmt -l .            # 必须无输出
go vet ./...
go test ./...         # 全绿；region 包 ~10s 是正常的（真实拨号语义）
go test -tags "full with_quic" ./...
#   quic 传输的测试驱动 sing-box 自己的服务端，那个服务端带 `with_quic` 构建标签，
#   所以这组测试只在带上该标签时存在。CI 跑全部三种组合
```

行为或契约变更再加（python 脚本对**构建出的二进制**打真实流量）：

```bash
go build -o nak-test.exe . && python e2e_check.py
#   e2e_check.py 固定找仓库根部 nak-test.exe（Linux 上也用这个文件名，内容是 ELF 无妨）
./build.sh && python admin_e2e.py      # admin_e2e / contract_check 固定用 bin/nak.exe
./build.sh && python contract_check.py # 改了 /proxies 形状必跑；改端点形状必须同步改该脚本
go build -o nak-test.exe . && python logformat_check.py
#   logformat_check.py 起真实二进制三次：json 必须可解析、缺省必须仍是 text、错值必须启动失败

python unit_check.py
#   unit_check.py 核对 nak.service 的 ReadWritePaths 是否覆盖 profile 所在目录；改 unit 或改 override 路径必跑

python ci_check.py
#   ci_check.py 核对 ci.yml 与 AGENTS.md 一致：跑到的脚本都存在、AGENTS 要求的都跑到、
#   两种构建与体积/内存门都在。改 workflow 或改必跑清单必跑

python docs_check.py
#   docs_check.py 核对索引与磁盘一致：每个文档都在索引里、ADR 编号连续、首行标题对得上、
#   引用的 ADR 都有文件。改文档结构或加 ADR 必跑

python readme_check.py
#   readme_check.py 核对 README 的数字与构建一致：两种构建的体积、徽章、go 指令，
#   以及每个注册的协议是否出现在两种语言的构建表里。改体积、改协议或改徽章必跑

python measure_check.py
#   measure_check.py 核对 measure-local.py 的读数口径：/proc 解析、平台分派、每行读数
#   都带 VmRSS/WorkingSet 标签。改测量脚本必跑（两套口径不能直接比，标签是唯一防线）

python matrix_check.py
#   matrix_check.py 核对 功能差距矩阵：协议列与 proxy.Build 的注册表双向一致，且六张表
#   列数对得上表头、每行最后一列非空（空白的差异读起来像疏漏而不是取舍）。改表必跑

go build -tags full -o nak-full.exe . && python panel_check.py
#   panel_check.py 起两个构建问 /panel：full 必须给页面且拒写，lite 必须回 501 并点名构建标签

go build -tags full -o nak-full.exe . && python quota_check.py
#   quota_check.py 起真实二进制 + SOCKS 客户端：额度花完后第二次连接必须收到 0x02

go build -tags full -o nak-full.exe . && python subscription_check.py
#   subscription_check.py 用一个本地 HTTP 服务器喂 profile：full 必须替换并留 .bak，lite 必须不动

python scripts/throughput_check.py
#   throughput_check.py 同机对比直连与经内核的 32 MB 上送：耗时不得超过直连的 3 倍。
#   只测 loopback + DIRECT 的转发开销，不代表带上游节点的端到端速度

python scripts/measure-local.py nak-test.exe && python scripts/measure-local.py nak-full.exe
#   measure-local.py 起内核、打 32 并发、采样三次。Linux 读 /proc/<pid>/status 的 VmRSS，
#   Windows 读 WorkingSet64——两套口径不可直接比较，每行读数都带标签。CI 在 Linux 上跑，
#   那是 VmRSS 分支唯一的真实执行处；本地 Windows 只能验证另一支

python scripts/stress_check.py nak-test.exe && python scripts/stress_check.py nak-full.exe
#   stress_check.py 默认四轮共 160 连接；带参数可打稳态（如 10 100 = 一千条）。
#   断言：最后三轮的每轮增量都超阈值才算泄漏（收敛的堆不是泄漏）、goroutine 不增长、不超 MemoryMax。
#   注意：它的连接是被**拒绝**的（上游 stand-in 不运行），所以量的是每连接固定开销，不含转发缓冲

python scripts/relay_check.py nak-test.exe && python scripts/relay_check.py nak-full.exe
#   relay_check.py 起一个本地 SOCKS5 echo 上游，让连接真正转发并保持打开，分两段测：
#   爬坡段记录峰值（这是 MemoryMax 必须覆盖的数字），稳态段固定连接数再跑四轮（这里涨了
#   才是泄漏——爬坡时并发在涨，拿第一轮比最后一轮会把正常行为判成泄漏）。
#   这是唯一测到转发缓冲的脚本，stress_check 的拒绝连接测不到

go build -tags full -o nak-full.exe . && python rules_check.py
#   rules_check.py 对两个构建各跑一次：full 按规则改道、lite 忽略规则；缺 nak-full.exe 会报缺

go build -tags full -o nak-full.exe . && python inbound_check.py
#   inbound_check.py 对两个构建各跑一次入站形态（ADR-012）：full 的 http 监听器要能
#   CONNECT 并转发、mixed 同端口要同时认 SOCKS5 与 HTTP；lite 两个监听器都要回落到
#   SOCKS5 而不是挂住。单元测试只覆盖解析，覆盖不到的是 region 构建接受非 socks 入站
```

构建/部署：

```bash
./build.sh                                   # linux/amd64 → ./nak，静态 + -trimpath
TARGET_OS=linux TARGET_ARCH=amd64 ./build.sh  # 交叉编译，CGO_ENABLED=0
sudo ./install.sh [profile.yaml]             # 装到 /opt/nak 并切 systemd
```

Go 工具链 1.26.0（go.mod 钉；`apernet/hysteria/core/v2` 要求 1.26，所以这个下限由依赖决定，不是选择）。
仓库 LF-only 由 `.gitattributes` 强制，Windows 上开发不要引入 CRLF。

---

## 3. 提交信息

**不用 Conventional Commits 前缀**——标题是平实的英文祈使句（与既有历史一致；改这个约定先开 ADR）。正文写根因、方案、验证、风险、refs。

真实范例（`108102e`）：

```text
fix six defects the menu shipped with, found by probing it

Each of these was a real way the menu could mislead or break a deployment:

- Option 5 claimed to save, but every edit already saves, so it reported success
  for an action that never ran. ...
```

- 一个提交一件事；`docs:` 类纯文档改动独立提交
- 验证写实际命令与结果，不写过程叙事、AI 自述
- 决策叙事（备选方案、权衡）写进 `docs/nak-dev-docs/1-决策记录/` 的 ADR，提交里最多留一句「见 ADR-XXX」
- 修复缺陷：先让测试失败，再修；提交里注明「回退修复则测试红」

---

## 4. 注释

默认不写。只有以下情况写：

- 代码本身表达不了的**约束**：不变量（region 不得被清空）、次序要求（bind 在宣布就绪之前）、失败语义（Acquire 失败时为何在内部回退计数）
- 外部数据的坑（`servername` 与 `sni` 两种拼法并存、CDN 节点不能回退到拨号地址）
- 为什么不能采用更直观的写法（菜单为何走 yaml.Node 而不是 config.Profile）

风格基准：`region/region.go`、`main.go` 的包注释与函数注释。禁止：变更日志式注释、评审记录、AI 对话残留、解释显而易见的事。

---

## 5. 项目关键约定

### 内存纪律（本仓库的第一公约）

数字是验收标准：二进制 9.16 MB（默认构建；`-tags full` 为 14.71 MB）、空闲 RSS 19.6 MB、40 并发中继 29.7 MB（对照 mihomo 59.1/94.6，同机 `/proc/<pid>/status` 口径）。开发机复测（WorkingSet 口径，**与前者不可直接比较**）：空闲 11.6 / 13.1 MB、32 线程持续建连 4 秒 14.2 / 15.6 MB、160 条同时存活的中继 14.3 / 15.5 MB。**「32 并发」不是 32 条连接的每连接成本**——measure-local.py 的线程是循环建连的，4 秒里跑过数百条；每连接成本看 relay_check.py 的同时存活读数，约 18 KB。systemd 的 `GOMEMLIMIT=48MiB`、`MemoryHigh=64M`、`MemoryMax=128M` 依据这组数字设定。**任何新功能/新依赖合入前同法重测**（`scripts/measure-local.py` / `measure-live.sh`），README 与 docs/nak-dev-docs/2-架构设计/内存足迹 的表同步更新。

### Region 契约（ADR-002）

- 组名 `region-<LABEL>-<PORT>` 构成 region；**listener 声明的端口永远赢**，组名端口只是提示
- 网关从 `GET /configs` 读端口，不解析名字；`/proxies` 组名保证 `region-` 前缀 + `-<port>` 后缀
- `/configs.listeners` 的 JSON 键是首字母大写（`Region`/`Port`/`Address`，结构体无 tag）——**这是 new-api 已在解析的契约**，改动必须连 `contract_check.py` 一起改

### 所有权分离（ADR-004）

- profile 归订阅服务商；运维编辑进 `<profile>.override.yaml`，启动回放
- 两条不变量**代码强制**：region 不得失去全部可拨号成员（清空操作 400）；pin 是偏好不是覆盖（死节点仍被故障转移移开）

### 错误处理两级

- **启动期 fail-fast**：配置错、引用未知成员、未知协议、bind 冲突、公网绑定无 secret——非 0 退出
- **运行期 log-and-continue**：单连接失败、健康检查失败——记 slog，服务不中断
- 运行期出现配置类错误 = 启动校验有漏洞，修校验而不是加恢复

### 菜单回写（ADR-007）

菜单编辑走 `yaml.Node` 树（`profileDoc`），**绝不**用 `config.Profile` 结构体回写——那会删掉 rules/DNS/注释/键序。每次保存先写 `.bak`；改端口联动改组名；共享组的编辑直接拒绝。

### 并发

- 计数器用 `atomic`（inFlight/active/lastCheck）；可热改的集合用 `RWMutex`（region 成员表，sweep 前快照）
- goroutine 必须绑 `ctx` 或有明确 Close 路径，不接受泄漏几个也没事

### 依赖

新依赖对照内存数字评估；密码学/QUIC/VMess 用维护中的库（quic-go、sing），不自研；YAML 用 `yaml.v3`（菜单需要 yaml.Node，换库先过 ADR）。

---

## 6. 已知坑

- **`ProtectSystem=strict` 与 override 写入（P1，已修）**：unit 现在有 `ReadWritePaths=/opt/nak`；`unit_check.py` 核对 profile 目录是否被这些路径覆盖，回退修复则该检查失败
- **`tolerance` 的语义是防抖动，不是负载分担**：`url-test` 模式下，当前节点若仍在「最快延迟 + tolerance」以内就保持不变，避免为几毫秒来回切换（`region.sweep`，由 `TestSweepKeepsNodeWithinTolerance` 与 `TestSweepSwitchesOutsideTolerance` 覆盖）。它与 mihomo 的同名键不同：mihomo 在容差内做负载分担，这里不做——region 是「一个国家的出口」，把请求分给慢节点违背这个内核的取舍
- **菜单拒绝非 TTY 输入**：管道喂 stdin 会报错退出（防 EOF 空转）。测试驱动菜单用 `menu.Options{In: io.Reader}`，不要伪造 TTY
- **`region` 包测试 ~10s**：真实拨号语义的测量，不是慢，别加 `-short` 跳过逻辑
- **`proxy/realprofile_test.go`** 读 `testdata/prod-sub.yaml`，文件缺失时跳过——保持跳过语义，**绝不**构造真实凭据文件提交
- **e2e 三脚本的二进制名是写死的**：`nak-test.exe`（仓库根部）、`bin/nak.exe`；改名脚本会静默找不到
- **端口段**：region 监听 79xx、controller 独立；e2e 用 17901/17902/18080/1890x/19091，新测试避开现网端口
- **`./build.sh` 产物 `./nak` 被 gitignore**（与 `*.exe` 一起），别把构建产物提交进来
- **`/configs.listeners` 的大写 JSON 键是契约，不是疏漏**：`Endpoint` 结构体没有 tag，键是
  `Region`/`Port`/`Address`，与 `/proxies` 的小写不一致。new-api 已按大写解析，改名等于让网关读不到端口。
  改它要连 `contract_check.py`、`new-api对接契约.md` 与 new-api 一起改
- **两个 quic-go 同时在依赖树里**：TUIC 用官方的 `quic-go/quic-go`，hysteria2 用 `apernet/quic-go`（fork，只有这个 fork 才有 hysteria 需要的拥塞控制接口）。两者不冲突，但链进 full 构建后体积多出约 2 MB，是单笔最大的依赖成本。lite 完全不链接它们。
- **quic 传输的测试靠 sing-box 的 `with_quic` 构建标签**：`transport/v2rayquic` 整个包都在该标签下，不带它测试连符号都看不到。CI 因此跑三种组合（无标签 / `full` / `full with_quic`），少跑一种等于这组测试不存在
- **anytls 靠 `replace` 才能引入**：该库的 `go.mod` 声明 `module anytls`，而仓库在 `github.com/anytls/anytls-go`。`anytls` 首段没有小数点，不是合法模块路径，所以 `go get github.com/anytls/anytls-go` 直接失败。go.mod 里的 `replace anytls => github.com/anytls/anytls-go v0.0.13` 是唯一入口，删掉它构建立刻断。
- **`_lite.go` 不等于「lite 会编译它」**：`go list -deps .` 才是判据。`resolver` 与 `subscription`
  两个包在 lite 下完全不在依赖图里，它们的 `_lite.go` 从未被编译进任何产物——删掉后两种构建
  体积一字节不变。留下的只是错觉。判断某个 `_lite.go` 有没有用，看定义它的函数在无标签文件里
  有没有调用点，而不是看文件在不在
- **lite 解析但不消费的键必须告警**：规则、订阅、DNS 三处都有对应 Warn，由
  `router_lite_test.go` 钉住。ADR-010 对 DNS 许过「启动时告警一次」，此前实现里没有，
  profile 写了 `dns:` 段会静默——这类承诺要么有测试要么会漂
- **矩阵的性能表会漂，而且漂的方向是低估**：它写着 9.20 / 12.13 MB 两轮之后真实数字是 9.16 / 14.71，full 的空闲 RSS 格子里填的还是 lite 部署机的 29.7 MB。`matrix_check.py` 现在自己构建两种二进制比对，0.01 MB 的偏差也报。同一段「出站协议」还留着「Hysteria2 与 AnyTLS 未做」，而它上面两行标着 ✓ 真对端——**表内自相矛盾时，检查只核对有注册表支撑的那一列，其余靠人读**
- **`mixed-port` 不被读取**：`testdata/e2e.yaml` 里有 `mixed-port: 7890`，但内核从不解析它——
  Clash 兼容 profile 只读本内核用到的键（§1）。所以该端口既不 bind 也不冲突，别指望它
  去改监听端口；监听端口只来自 `listeners` 与 region 组名（ADR-002）
- **README.md 是对外门面，而它会漂**：三轮之前它写着 9.21 MB 与 12.53 MB，徽章把体积存成字面量所以重跑生成器也只是复制旧值。`readme_check.py` 现在构建两种二进制、读徽章、读 go.mod、读注册表，逐项比对；改数字或改协议后跑它，别靠眼睛

---

## 7. 文档（docs/nak-dev-docs/）

- **索引**：`docs/nak-dev-docs/README.md`；结构仿 Qomicex `junsi-dev-docs`
- **ADR**：编号由文件名承载，正文首行标题与文件名一致；当前 001–012 无空缺，新增从 **013** 起。开新 ADR 前先核对文件名，不要只按「最大号+1」
- **已知问题/待办**的唯一事实源：`docs/nak-dev-docs/8-部署运维/TODO.md`（修完移入已归档并链闭环记录，不直接删）
- **端点形状**：`docs/nak-dev-docs/3-API规范/控制端点列表.md` 与 `new-api对接契约.md`——改端点必须同步这两篇 + `contract_check.py`
- **内存口径**：`docs/nak-dev-docs/2-架构设计/内存足迹.md`——测法与数字的权威出处

---

## 8. 工具链现状（基线，2026-10-24 实测）

- `gofmt -l .`：**0**（无输出）
- `go vet ./...`：**0 警告**
- `go test ./...`：**全绿**（7 个包有测试，合计 ~13s）
- e2e 脚本：`.github/workflows/ci.yml` 在 ubuntu-latest 上跑 §2 的全部检查，外加 lite ≤9.5MB /
  full ≤40MB 的体积预算与一千条连接的内存上限。Windows 本地跑法不变；脚本里的二进制名带 `.exe`
  后缀在 Linux 上照用，别「顺手」改成不带后缀
- 直接依赖 9 个（go.mod）：uuid、websocket、sing、sing-shadowsocks、sing-vmess、quic-go、yaml.v3、apernet/hysteria、anytls + testify（测试）。加依赖先过内存纪律

---

## 9. 常见任务

### 添加控制端点

1. `control/server.go`：`mux.HandleFunc` 注册 + handler（写端点接 `authorizeWrite`，错误用 `writeError`）
2. 请求体用 `decodeBody`（自带 1MB 限额），别裸读
3. 同步 `docs/nak-dev-docs/3-API规范/控制端点列表.md` + `contract_check.py`（若动 /proxies 形状）
4. 跑 §2 全部命令

### 添加节点协议

1. `proxy/` 新建拨号器（实现 `DialContext`），注册进 `Registry`/`Build`
2. `config.ProxyEntry` 补键；**未知 type 仍在 Build 时报错**——不潜伏到首次使用
3. 若引第三方库：先过内存纪律（同机重测）
4. `proxy/proxy_test.go` 补对应用例

### 修改菜单

探测驱动：把菜单当黑盒逐项戳（合法/非法/边界/运维真实操作顺序），先写失败测试再修。六缺陷的教训见 `docs/nak-dev-docs/1-决策记录/VERIFICATION_LOG-菜单六缺陷探测修复.md`。

### 改内存行为 / 加依赖

1. 改前记录基线（`scripts/measure-local.py`）
2. 改后同法重测，更新 README 数字表 + `2-架构设计/内存足迹.md`
3. 若改变了 GOMEMLIMIT/MemoryMax 的设定依据，同步 `nak.service` 注释

### 开新 ADR

1. 复制既有 ADR 的六段结构（属性表/背景/决策/备选方案/影响/修订记录）
2. 文件名 `ADR-NNN-标题.md`，编号接着现有最大值往下排（当前到 012）
3. 更新 `docs/nak-dev-docs/README.md` 索引

---

## 10. 禁止事项

- 提交无法解释的代码
- 伪造测试结果、命令输出、issue / PR 引用
- 泄露订阅凭据（`testdata/prod-sub.yaml`、`sub.yaml`、`*.override.yaml`）
- 大规模无意义重构、格式化无关文件
- 生成垃圾注释、过程叙事、emoji、自夸、免责声明
- 在提交信息中写 AI 对话、评审元信息、临时环境细节
- 顺手加宽 scope（TUN/DNS/UDP/规则引擎/geo/进程匹配）而不开 ADR、不重测内存
- 用 `config.Profile` 结构体回写 profile（会删字段，见 ADR-007）
- 把 CRLF 提交进仓库（`.gitattributes` 强制 LF）
- 跳过 `contract_check.py` 就改 `/proxies` 或 `/configs` 的形状
