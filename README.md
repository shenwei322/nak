# nak — Narrow AI Kernel

<p>
  <a href="https://github.com/shenwei322/nak/releases/tag/v1.0.0"><img alt="release v1.0.0" src=".github/badges/release.svg"></a>
  <img alt="go 1.25.1" src=".github/badges/go.svg">
  <img alt="binary 9.16 MB" src=".github/badges/binary.svg">
  <img alt="idle rss 19.6 MB" src=".github/badges/idle-rss.svg">
  <img alt="scope: TCP only" src=".github/badges/scope.svg">
  <img alt="license MIT" src=".github/badges/license.svg">
</p>

> 每个出口区域一个独立 SOCKS5 监听，网关靠选端口选国家。
> One SOCKS5 listener per outbound region; the gateway picks a country by picking a port.

**简体中文** · [English](#english)

---

## 简体中文

### 🎯 它是什么

「轻量」在这里是设计，不是形容词。内核只做 AI API 网关真正需要的事——把一条 TCP 连到已知主机——其余一概拒绝。内存数字正来自这份拒绝。

它之所以存在，是因为通用代理内核 mihomo 要 94.6 MB 才能跑在一台 1.6 GB 的主机上，而那台主机还同时跑着 Postgres、Redis、网关和 nginx。nak 只做网关需要的事，常驻 19.6 MB。

### 📊 实测足迹

两个内核在同一台主机（1.6 GB，上海）上测量，该主机同时运行 Postgres、Redis、网关与 nginx。数字取自 `/proc/<pid>/status`，不是文档。

| | nak | mihomo | 比值 |
| --- | --- | --- | --- |
| 二进制（linux/amd64） | 9.16 / 14.71 MB（lite / full） | 59.10 MB | 小 6.4 倍 |
| 空闲 RSS（部署机，VmRSS 口径） | 19.6 MB | 94.6 MB | 少 4.8 倍 |
| 空闲 RSS（开发机复测，WorkingSet 口径） | 11.6 / 13.1 MB（lite / full） | — | — |
| 空闲线程（部署机） | 8 | 8 | 持平 |
| 40 并发中继（部署机，VmRSS 口径） | 29.7 MB | — | +10.1 MB |
| 32 线程持续建连 4 秒（开发机复测，WorkingSet 口径） | 14.2 / 15.6 MB（lite / full） | — | — |
| 160 条同时存活的中继（开发机复测，WorkingSet 口径） | 14.3 / 15.5 MB（lite / full） | — | — |

9.16 MB 是默认构建，14.71 MB 是 `-tags full`。ADR-009 补的能力里有两组重依赖：uTLS（REALITY 与 ClientHello 指纹，1.44 MB，因为它 fork 了整份 `crypto/tls`）和 h2/grpc 传输（0.40 MB，连同它拉进来的 `x/net/idna`）。ADR-010 之后 full 又增加了协议与传输，其中最大的一笔是 hysteria2（+2.09 MB，它需要 `apernet/quic-go` 这个 fork）。这些都不进 lite。

下表的体积都是 `linux/amd64`、`CGO_ENABLED=0`、`-trimpath -ldflags "-s -w"`。换平台会变：同一份代码原生构建 `windows/amd64` 是 9.38 MB，因为链接进去的运行时不同。

| 构建 | 二进制（linux/amd64） | 能力 |
| --- | --- | --- |
| 默认 | 9.16 MB | socks5、http、vmess、vless、tuic、trojan，跑在 tcp、ws、httpupgrade |
| `-tags full` | 14.71 MB | 再加 shadowsocks（含 2022）、ssh、hysteria2、anytls；传输再加 h2、grpc、REALITY、ClientHello 指纹、xhttp、quic；入站再加 http 与 mixed；以及 UDP 中继、规则引擎、DNS 解析、规则集、订阅自动更新、`/panel`、限速与配额 |

默认构建遇到 full 专属的能力时按名拒绝并点名 `-tags full`，而不是静默降级：REALITY 节点、shadowsocks 节点、xhttp 或 quic 传输都会在载入时报错。`client-fingerprint` 或 `disable-sni` 只在首次出现时告警一次——指纹是伪装，缺了握手仍能完成；REALITY 缺了，服务端会直接拒绝。

上表的 RSS 两行来自部署机，尚未针对本版重采。同机同 profile 的 A/B（Linux 6.18，`/proc/<pid>/status` 的 VmRSS，`testdata/e2e.yaml`）给出的是二进制变化对应的增量：

| 构建 | 空闲 RSS |
| --- | --- |
| `96f9f4a`（ADR-009 之前） | 8.14 MB |
| 默认 | 8.99 MB |
| `-tags full` | 9.48 MB |

40 连接保持的读数沿用 8.35 MB / 9.08 MB 那两次，本次只重采了空闲列。

绝对值低于上表，是因为该 profile 只有两个 region 且没有上游流量；有意义的只有差值。

持续负载下常驻集不会失控：四轮 40 连接（共 160 条）把 RSS 从 29.7 MB 推到 39.8 MB，而打开句柄数持平在 14，说明增长来自收集器的工作集而非连接泄漏。unit 文件里的软 `GOMEMLIMIT` 与 `GODEBUG=madvdontneed=1` 让这份工作集不会变成永久预留——Go 默认会把已释放的堆慢慢还，流量停下很久之后 RSS 读数依然偏高。

任何加宽 scope 的功能，都该拿这组数字衡量，因为数字本身就是目的。

### 🚫 lite 不做的事

TUN、DNS 拦截、UDP 中继、规则引擎、geo 数据库、进程匹配在 `nak` 里全部不存在——这份省略正是内存差距的全部原因，不是疏漏。完整版按 ADR-010 的批次逐个补齐其中大部分；TUN 与进程匹配仍然明确不做，因为部署形态是服务端出站代理，入站永远是 SOCKS5，那两项解决的是本机透明代理问题。

### 🧭 两个发行版

同一个代码库，两个构建（ADR-010）：

| | `nak`（默认） | `nak-full`（`TAGS=full`） |
| --- | --- | --- |
| scope | 窄内核，ADR-001 原样 | 按批次补齐 |
| 协议 | socks5、http、vmess、vless、tuic、trojan | 再加 shadowsocks（含 2022）、ssh、hysteria2、anytls |
| 传输与 TLS | tcp、ws、httpupgrade | 再加 h2、grpc、REALITY、ClientHello 指纹、xhttp、quic |
| 门槛 | ≤9.5 MB，空闲 ≤22 MB | ≤40 MB，空闲 ≤80 MB |

lite 的窄 scope 是永久的，不是「暂时不做」：新功能只进 full。理由是体积——把 UDP 中继、规则引擎、DNS 与订阅一起塞进一个二进制，按主流实现估算会推到 25–40 MB，那时它就不再是这个项目了。差距清单见 [`2-架构设计/功能差距矩阵.md`](docs/nak-dev-docs/2-架构设计/功能差距矩阵.md)，协议列由 `matrix_check.py` 与注册表双向核对。

`full` 已补齐 ADR-010 的全部批次：Shadowsocks 与 SS2022（B1）、规则引擎（B2）、UDP 中继（B3）、DNS 解析（B4）、xhttp 与 quic 传输（B5）、AnyTLS / hysteria2 / SSH（B6）、订阅自动更新与 `/panel`（B7）、限速与配额（B8）。规则支持 `DOMAIN`、`DOMAIN-SUFFIX`、`DOMAIN-KEYWORD`、`IP-CIDR`、`IP-CIDR6`、`MATCH`；目标可写 region 短标签（`JP`）或组名（`region-JP-7902`），也可写 `DIRECT` 让内核本机直连。`GEOIP`、`GEOSITE`、`RULE-SET`、`SCRIPT` 会被跳过并在启动日志里逐条列出——它们需要本内核不携带的数据库或脚本宿主。lite 解析同一份 `rules:` 但不应用，启动时告警一次。

`full` 还有一个只读面板：`GET /panel` 返回单个自包含 HTML 页面，列出每个 region 的当前节点、成员数、健康状态、上下行与内存占用，每 3 秒自己刷新。页面不引用任何外部资源——运维网络常常连不到 CDN，一个样式加载失败的仪表盘看起来和内核挂了没区别。所有写端点仍然要 Bearer secret，面板里不放 secret，因为它会被任何能访问这个端口的人看到。

UDP 覆盖到哪一步要说清楚：SOCKS5 `UDP ASSOCIATE` 已通，出口有五条——`DIRECT` 本机直连、socks5 节点的 UDP 中继、trojan 的协议内 UDP（每包带目标地址），以及 vless 与 vmess 的协议内 UDP（目标写进请求头，每个目标一条隧道）。规则同样参与选路。lite 这两样都不存在：`UDP ASSOCIATE` 直接回 `0x07`（command not supported），协议内 UDP 的代码整个在 `full` 标签下。

### 📁 目录

| 路径 | 职责 |
| --- | --- |
| `main.go` | 载入 profile、构建 registry、为每个 region 开监听 |
| `config/` | profile 解析与校验 |
| `proxy/` | 每协议一个拨号器。默认构建：`socks5`、`http`、`vmess`、`vless`、`tuic`、`trojan`，传输 tcp、ws、httpupgrade。`-tags full` 再加 `shadowsocks`（含 2022）、`ssh`、`hysteria2`、`anytls`，传输 h2、grpc、REALITY、指纹、xhttp、quic，以及 UDP 中继与规则引擎 |
| `region/` | region 分组、健康检查、故障转移选择 |
| `menu/` | 交互菜单，经 `yaml.Node` 树回写 profile（ADR-007） |
| `socks/` | 入站 SOCKS5，每 region 一个 |
| `admin/` | 运维编辑：增删节点、钉住节点，并持久化 |
| `control/` | 网关与控制台使用的 HTTP 端点，以及 full 的 `/panel` |
| `testdata/` | 测试与端到端脚本使用的离线样本 |
| `scripts/` | 体积、内存、吞吐与压力测量；`matrix_check.py` 等核对脚本 |

### 📐 Region 契约

名为 `region-<LABEL>-<PORT>` 的组构成一个 region，标签是 `LABEL`，监听绑定 `<PORT>`。listener 自己声明的端口永远赢，组名不可能悄悄搬走一个监听。

网关从控制端点读回端口，而不是解析名字，这样两侧不会漂移。

### 🔌 控制端点

只读，可安全暴露给监控方：

| 端点 | 报告 |
| --- | --- |
| `GET /proxies` | 每个 region 的成员、当前节点、存活状态、实际选择算法 |
| `GET /configs` | 监听列表（region → 端口） |
| `GET /version` | `nak/1.0` 与运行时长 |
| `GET /connections` | 最近 256 条转发记录（定长环形缓冲） |
| `GET /traffic` | 进程生命周期内累计上下行字节 |
| `GET /memory` | 运行时堆计数，用于免 profiler 核查 |
| `GET /proxies/{name}/delay` | 对某 region 当前节点按需探测一次往返 |

可写，供控制台使用：

| 端点 | 行为 |
| --- | --- |
| `GET /nodes` | 列出全部节点、所属 region 与失败状态 |
| `POST /nodes` | 新增节点，可顺带加入某个 region |
| `DELETE /nodes?name=` | 移除节点及其全部成员资格 |
| `POST /nodes/select` | 把某 region 钉到某个成员 |
| `POST /regions/members` | 整体替换某 region 的成员表 |

写操作要求 profile 里配置 `secret`，以 `Authorization: Bearer <secret>` 发送。内核在「可写 API + 无 secret + controller 绑定可路由地址」时拒绝启动，因为敞开的重配置端口是立足点，不是功能。回环绑定可以省略 secret。

运维编辑持久化到 `override-path`（默认 `<profile>.override.yaml`），启动时回放。profile 始终是服务商的事实源，override 只记录运维改过的东西：运维新建的节点能扛过订阅刷新，被运维删掉的订阅节点也不会被刷新带回来。

两条不变量由代码强制，而不只是写在文档里：region 不得失去全部可拨号成员；钉节点表达的是偏好——节点失效时故障转移照样离开它，所以钉住的死节点只会让 region 降级，不会让它死掉。

### 🔧 运行

两种模式，靠是否指定 profile 区分：

```sh
nak                      # 交互菜单：改端口、controller、secret
nak -f /opt/nak/sub.yaml # serve，systemd 用的是这个
nak -version             # 打印版本
```

这个区分是刻意的。systemd 永远带 `-f`，因此手滑敲下的 `nak` 会打开菜单，而不是启动第二个抢不到端口的实例，然后失败退出。菜单在没有终端时拒绝运行，而不是从管道读到 EOF 后空转。

菜单编辑走解析后的 YAML 树，不走本内核的配置结构体，因为订阅 profile 里带着内核根本不读的 rules、DNS 和密钥——用残缺结构体回写会把它们删掉。每次保存都在 profile 旁写一份 `.bak`；改监听端口时同步改组名，让名字与绑定端口无法互相矛盾。

### 🧪 构建与测试

```sh
./build.sh                                   # linux/amd64，默认构建 9.16 MB
TAGS=full ./build.sh                         # 全部能力，14.71 MB
TARGET_OS=linux TARGET_ARCH=amd64 ./build.sh  # 交叉编译
```

```sh
gofmt -l .                                  # 必须无输出
go vet ./... && go vet -tags full ./...
go test ./...                               # 默认构建
go test -tags full ./...                    # full 构建
go test -tags "full with_quic" ./...        # quic 传输：它的测试驱动 sing-box 自己的服务端，
                                            # 那个服务端带 with_quic 标签，不带就看不到符号
```

对构建产物打真实流量（脚本里的二进制名是写死的，见 AGENTS.md §6）：

```sh
go build -o nak-test.exe . && python e2e_check.py       # 端到端
go build -o nak-test.exe . && python logformat_check.py # 三种日志配置，含错值必须启动失败
go build -tags full -o nak-full.exe . && python rules_check.py        # 两个构建各跑一次
go build -tags full -o nak-full.exe . && python panel_check.py        # full 给页面，lite 回 501
go build -tags full -o nak-full.exe . && python quota_check.py        # 额度耗尽后回 0x02
go build -tags full -o nak-full.exe . && python subscription_check.py # full 替换留 .bak，lite 不动
./build.sh && python admin_e2e.py                       # 可写 API 演练
./build.sh && python contract_check.py                  # new-api 解析的 /proxies 载荷
python scripts/throughput_check.py                      # 32 MB 上送，不得超过直连 3 倍
python scripts/stress_check.py nak-test.exe             # 160 连接，断言最后三轮增量收敛
python matrix_check.py                                  # 矩阵协议列与注册表双向一致
python docs_check.py                                    # 索引与磁盘一致
python ci_check.py                                      # ci.yml 与本文件必跑清单一致
python unit_check.py                                    # ReadWritePaths 覆盖 profile 目录
```

`proxy/realprofile_test.go` 在 `testdata/prod-sub.yaml` 存在时读取它，缺失时跳过。该文件是真实订阅凭据，永不提交。

验证等级在矩阵里逐行标注：`真对端` 表示测试启动的是第三方实现的服务端（sing-box、Xray、anytls 等），`自建制` 表示服务端由本仓库写，`单元` 只证明构造正确。`matrix_check.py` 会核对这一列非空，因为空白的差异读起来像疏漏而不是取舍。

顶部的徽章是仓库内的 SVG（`.github/badges/`），由 `scripts/gen-badges.py` 生成。数字变了要重跑它，否则徽章会和正文对不上。

### 🚀 部署

```sh
sudo ./install.sh          # 安装到 /opt/nak，启用 nak.service
```

回滚：`systemctl disable --now nak && systemctl enable --now mihomo`。

### 📚 文档

设计与决策记录在 [`docs/nak-dev-docs/`](docs/nak-dev-docs/)。内存口径、region 契约、鉴权策略、override 语义、控制端点形状都由对应的 ADR 承载；`8-部署运维/TODO.md` 是待办的唯一事实源。

---

## English

### 🎯 What it is

"Lightweight" is the design here, not modesty. The kernel handles only what an AI API gateway needs — one TCP connection to a known host — and refuses everything else. The footprint comes from that refusal.

It exists because a general-purpose proxy kernel (mihomo) needed 94.6 MB to run on a 1.6 GB host that also runs Postgres, Redis, a gateway, and nginx. `nak` does only what the gateway needs, and idles at 19.6 MB.

### 📊 Measured footprint

Both kernels were measured on the same host (1.6 GB, Shanghai), which also runs Postgres, Redis, the gateway, and nginx. Figures come from `/proc/<pid>/status`, not from documentation.

| | nak | mihomo | ratio |
| --- | --- | --- | --- |
| Binary (linux/amd64) | 9.16 / 14.71 MB (lite / full) | 59.10 MB | 6.4× smaller |
| Idle RSS (deployment host, VmRSS) | 19.6 MB | 94.6 MB | 4.8× less |
| Idle RSS (dev host, WorkingSet) | 11.6 / 13.1 MB (lite / full) | — | — |
| Threads idle (deployment host) | 8 | 8 | equal |
| 40 concurrent relays (deployment host, VmRSS) | 29.7 MB | — | +10.1 MB |
| 32 threads dialling for 4 s (dev host, WorkingSet) | 14.2 / 15.6 MB (lite / full) | — | — |
| 160 concurrent live relays (dev host, WorkingSet) | 14.3 / 15.5 MB (lite / full) | — | — |

9.16 MB is the default build and 14.71 MB is `-tags full`. Two of the capabilities ADR-009 added carry heavy dependencies: uTLS (REALITY and ClientHello fingerprints, 1.44 MB, because it forks all of `crypto/tls`) and the h2/grpc transports (0.40 MB, together with the `x/net/idna` they pull in). After ADR-010 the full build gained more protocols and transports, the largest being hysteria2 at +2.09 MB because it needs the `apernet/quic-go` fork. None of that reaches lite.

Every size below is `linux/amd64` with `CGO_ENABLED=0` and `-trimpath -ldflags "-s -w"`. Another platform gives another number: a native `windows/amd64` build of the same code is 9.38 MB, because a different runtime is linked in.

| Build | Binary (linux/amd64) | Capabilities |
| --- | --- | --- |
| default | 9.16 MB | socks5, http, vmess, vless, tuic, trojan over tcp, ws, httpupgrade |
| `-tags full` | 14.71 MB | adds shadowsocks (incl. 2022), ssh, hysteria2, anytls; transports h2, grpc, REALITY, ClientHello fingerprints, xhttp, quic; http and mixed inbounds; plus UDP relay, rules, rule sets, DNS, subscription refresh, `/panel`, rate limits and quota |

A REALITY node in the default build is refused at load time and skipped. A `client-fingerprint` or `disable-sni` node is warned about once: a fingerprint is disguise, so the handshake still completes without it, while a REALITY server rejects a ClientHello it did not seal.

The RSS rows above come from the deployment host and have not been re-sampled for this build. A same-profile A/B on Linux 6.18 (`/proc/<pid>/status` VmRSS, `testdata/e2e.yaml`) shows what the binary change costs:

| Build | Idle RSS |
| --- | --- |
| `96f9f4a` (before ADR-009) | 8.14 MB |
| default | 8.99 MB |
| `-tags full` | 9.48 MB |

The 40-connection readings still come from the earlier pair, 8.35 MB / 9.08 MB; only the idle column was re-sampled here.

The absolute numbers are lower than the table above because that profile has two regions and no upstream traffic; only the difference is meaningful.

Under sustained load the resident set stays bounded: four rounds of 40 connections (160 in total) moved RSS from 29.7 MB to 39.8 MB while the open-handle count held flat at 14, so the growth is the collector's working set rather than a connection leak. A soft `GOMEMLIMIT` and `GODEBUG=madvdontneed=1` in the unit file keep that working set from becoming a permanent reservation — Go otherwise returns freed heap to the OS lazily, and RSS reads high long after traffic stops.

Adding a feature that widens the scope should be weighed against these numbers, because the numbers are the point.

### 🚫 What lite does not do

TUN, DNS interception, UDP relay, a rule engine, a geo database, and process matching are all absent from `nak` — that omission is the entire reason for the memory difference, not an oversight. The full build closes most of that gap batch by batch per ADR-010; TUN and process matching stay out, because the deployment shape is a server-side egress proxy whose inbound is always SOCKS5, and those two solve a local transparent-proxy problem instead.

### 🧭 Two distributions

One code base, two builds (ADR-010):

| | `nak` (default) | `nak-full` (`TAGS=full`) |
| --- | --- | --- |
| Scope | the narrow kernel, ADR-001 unchanged | fills in batch by batch |
| Protocols | vmess, vless, tuic, trojan, socks5, http | adds shadowsocks (more to come) |
| Transports and TLS | tcp, ws, httpupgrade | adds h2, grpc, REALITY, ClientHello fingerprints |
| Budget | ≤9.5 MB, ≤22 MB idle | ≤40 MB, ≤80 MB idle |

The narrow scope is permanent for lite, not deferred: new capabilities only land in full. The reason is size — UDP relay, a rule engine, DNS and subscription updates together would push a single binary to 25–40 MB by the mainstream implementations, and at that point it stops being this project. The gap list is in [`2-架构设计/与主流内核的能力对比.md`](docs/nak-dev-docs/2-架构设计/与主流内核的能力对比.md).

`full` carries Shadowsocks (B1), the rule engine (B2) and the first half of UDP relay (B3). Rules accept `DOMAIN`, `DOMAIN-SUFFIX`, `DOMAIN-KEYWORD`, `IP-CIDR`, `IP-CIDR6` and `MATCH`; a target may be a region label (`JP`), a group name (`region-JP-7902`), or `DIRECT` to dial from this host. `GEOIP`, `GEOSITE`, `RULE-SET` and `SCRIPT` are skipped and listed line by line at startup, because they need a database or script host this kernel does not carry. lite parses the same `rules:` key and applies none of it, warning once at startup.

`full` also serves a read-only panel: `GET /panel` returns one self-contained HTML page listing each region's current node, member count, health, up/down bytes and memory use, refreshing itself every three seconds. It references nothing external — an operations network often cannot reach a CDN, and an unstyled dashboard looks exactly like a broken kernel. Every write endpoint still demands the bearer secret, and the page carries no secret, because anyone who can reach the port would see it.

How far UDP actually goes: SOCKS5 `UDP ASSOCIATE` works, with five exits — `DIRECT` from this host, a socks5 node's datagram relay, trojan's in-protocol UDP (target named per datagram), and vless and vmess in-protocol UDP (target bound into the request header, one tunnel per destination). Rules take part in the choice. lite has none of the in-protocol forms: the code sits entirely behind the `full` tag, and `UDP ASSOCIATE` answers `0x07`, command not supported.

### 📁 Layout

| Path | Role |
| --- | --- |
| `main.go` | Loads the profile, builds the registry, opens one listener per region |
| `config/` | Profile parsing and validation |
| `proxy/` | One dialer per node protocol. Default build: `socks5`, `http`, `vmess`, `vless`, `tuic`, `trojan` over tcp, ws, httpupgrade. `-tags full` adds `shadowsocks` (incl. 2022), `ssh`, `hysteria2`, `anytls`, the h2/grpc/REALITY/xhttp/quic transports, ClientHello fingerprints, UDP relay and the rule engine |
| `region/` | Region groups, health checking, failover selection |
| `menu/` | Interactive menu, rewrites the profile through a `yaml.Node` tree (ADR-007) |
| `socks/` | Inbound SOCKS5 server, one per region |
| `admin/` | Operator edits: add, remove, and pin nodes, with persistence |
| `control/` | HTTP endpoints the gateway and the console use, plus `/panel` in full |
| `testdata/` | Offline fixtures used by tests and the end-to-end scripts |
| `scripts/` | Size, memory, throughput and stress measurement; the `*_check.py` verifiers |

### 📐 Region contract

A group named `region-<LABEL>-<PORT>` becomes a region whose label is `LABEL` and whose listener binds `<PORT>`. The listener's own declared port always wins, so a group name can never silently move a listener.

The gateway reads the port back from the control endpoint rather than parsing the name, which keeps the two sides from drifting.

### 🔌 Control endpoints

Read-only, safe to expose to a monitoring caller:

| Endpoint | Reports |
| --- | --- |
| `GET /proxies` | Each region's members, selected node, liveness, and selection algorithm |
| `GET /configs` | The listener list (region → port) |
| `GET /version` | `nak/1.0` and uptime |
| `GET /connections` | The last 256 forwarded connections, fixed-size ring |
| `GET /traffic` | Cumulative up/down bytes for the process lifetime |
| `GET /memory` | Runtime heap counters, for checking a deployment without a profiler |
| `GET /proxies/{name}/delay` | One on-demand round trip for a region's current node |

Writable, for the console:

| Endpoint | Does |
| --- | --- |
| `GET /nodes` | Lists every node, its regions, and its failure state |
| `POST /nodes` | Adds a node, optionally appending it to a region |
| `DELETE /nodes?name=` | Removes a node and its memberships |
| `POST /nodes/select` | Pins a region to one of its members |
| `POST /regions/members` | Replaces a region's member list |

Writes require `secret` in the profile, sent as `Authorization: Bearer <secret>`. The kernel refuses to start with a writable API, no secret, and a controller bound to a routable address, because an open reconfiguration port is a foothold rather than a feature. A loopback bind may omit the secret.

Operator edits persist to `override-path` (default `<profile>.override.yaml`) and are replayed at startup. The profile stays the provider's source of truth; the override records only what an operator changed. A node the operator created survives a profile refresh, and a subscription node the operator removed stays removed.

Two invariants are enforced rather than merely documented: a region cannot be left with no dialable members, and pinning a node expresses preference — failover still moves off it if it stops working, so a pinned dead node degrades a region instead of killing it.

### 🔧 Running

Two modes, separated by whether a profile is named:

```sh
nak                      # interactive menu: edit ports, controller, secret
nak -f /opt/nak/sub.yaml # serve, which is what the systemd unit does
nak -version             # print the version
```

The split is deliberate. systemd always passes `-f`, so a stray `nak` typed by hand opens the menu instead of starting a second kernel that fails to bind the same ports. The menu refuses to run without a terminal rather than reading end-of-file from a pipe and spinning.

Menu edits go through the parsed YAML tree, not through this kernel's own config struct, because a subscription profile carries rules, DNS, and keys the kernel never reads — round-tripping a partial struct would delete them. Every save writes a `.bak` beside the profile, and changing a listener port also renames its region group so the name and the bind port cannot disagree.

### 🧪 Building and testing

```sh
./build.sh                                   # linux/amd64, default build 9.16 MB
TAGS=full ./build.sh                         # every capability, 14.71 MB
TARGET_OS=linux TARGET_ARCH=amd64 ./build.sh  # cross-compile
```

```sh
gofmt -l .                                  # must print nothing
go vet ./... && go vet -tags full ./...
go test ./...                               # default build
go test -tags full ./...                    # full build
go test -tags "full with_quic" ./...        # quic transport: its test drives sing-box's own
                                            # server, and that package is behind with_quic
```

Traffic against the built binary (the scripts hardcode their binary names, see AGENTS.md §6):

```sh
go build -o nak-test.exe . && python e2e_check.py       # end to end
go build -o nak-test.exe . && python logformat_check.py # three log configs, bad value must fail startup
go build -tags full -o nak-full.exe . && python rules_check.py        # both builds, one run each
go build -tags full -o nak-full.exe . && python panel_check.py        # full serves, lite answers 501
go build -tags full -o nak-full.exe . && python quota_check.py        # 0x02 once the quota is spent
go build -tags full -o nak-full.exe . && python subscription_check.py # full replaces with .bak, lite does not
./build.sh && python admin_e2e.py                       # the writable API, traffic follows
./build.sh && python contract_check.py                  # the /proxies payload new-api parses
python scripts/throughput_check.py                      # 32 MB upload, under 3x direct
python scripts/stress_check.py nak-test.exe             # 160 connections, last three deltas must converge
python matrix_check.py                                  # matrix protocol column matches the registry
python docs_check.py                                    # index and disk agree
python ci_check.py                                      # ci.yml and this list agree
python unit_check.py                                    # ReadWritePaths covers the profile directory
```

`proxy/realprofile_test.go` reads `testdata/prod-sub.yaml` when it exists and skips otherwise. That file holds live subscription credentials, so it is never committed.

Every row of the matrix carries a verification level. `真对端` means the test starts a server written by someone else — sing-box, Xray, anytls — so a passing run is evidence of interoperability rather than of self-consistency. `自建制` means the server is written here, `单元` means only construction is checked. `matrix_check.py` requires the column to be non-empty, because a blank cell reads like an oversight rather than a trade-off.

The badges at the top are SVGs committed under `.github/badges/` and generated by `scripts/gen-badges.py`. Re-run it when a number moves, or the badge will contradict the text below.

### 🚀 Deploying

```sh
sudo ./install.sh          # installs to /opt/nak, enables nak.service
```

Rollback: `systemctl disable --now nak && systemctl enable --now mihomo`.

### 📚 Docs

The design and decision record lives in [`docs/nak-dev-docs/`](docs/nak-dev-docs/). Memory methodology, the region contract, the auth policy, override semantics, and the endpoint shapes each have an ADR; `8-部署运维/TODO.md` is the single source of truth for open work.
