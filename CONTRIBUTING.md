# Contributing

本文适用于 issue、discussion、pull request。开发细节见 [docs/nak-dev-docs/README.md](docs/nak-dev-docs/README.md)。


## 最关键规则：你必须理解你的代码

如果你不能在不借助 AI 的情况下解释你的改动、边界条件以及它如何影响系统，就不要提交。

可以用 AI 写代码，也可以用 AI 追问代码库来建立理解。
禁止提交你无法解释的 agent 生成内容。
必须阅读并遵守 [AI_POLICY.md](AI_POLICY.md)。

## AI 使用

本仓库对 AI 使用有严格规则，见 [AI_POLICY.md](AI_POLICY.md)。
PR 必须披露 AI 使用情况。

## 首次贡献者

1. 先开 discussion，说明你想改什么、为什么。
2. 保持简洁。
3. 用你自己的话写，不要让 AI 代写。
4. 维护者回复 `!vouch` 后，才可以提交 PR。
5. 未 vouch 的 PR 会被自动或人工关闭。

原因：AI 让"看起来合理但质量低"的贡献成本变低，默认信任不再可行。

## Scope 是硬边界

nak 的轻量不是优化结果，是功能清单的长度：TUN、DNS 拦截、UDP 中继、规则引擎、geo 数据库、进程匹配**按设计不存在**，内存数字（docs/nak-dev-docs/2-架构设计/内存足迹）就是这些缺席的账面价值。

想加它们？先开 discussion，再开 ADR，同机重测内存。缺一个前置，PR 会被直接关闭——不是功能不好，是它属于 mihomo。

## Issue 与 PR

- Issue 只用于可执行事项。
- 功能设计先 discussion，不要用 WIP PR 讨论设计。
- PR 应关联已接受的 issue。
- PR 不是设计讨论场所。
- 没有 issue 的 PR 可能被关闭或长期搁置。

## 提交信息

本仓库不用 Conventional Commits 前缀——标题是平实的英文祈使句（与既有历史一致，改这个约定先开 ADR）：

```text
<小写开头的祈使句，说清这件事改变了什么>

<根因>

<方案>

<验证：实际运行的命令与结果>

<Refs>
```

只写：标题、根因、方案、验证、风险、refs。

禁止写：

- 修法一 / 修法二
- 方案一 / 方案二
- CodeRabbit / 评审过程
- worktree / CI 临时环境
- AI 对话、AI 自夸、免责声明
- emoji、口号、自我评价
- 小说式叙事、PR 复盘

仓库里的真实范例：

```text
fix six defects the menu shipped with, found by probing it

Each of these was a real way the menu could mislead or break a deployment:

- Option 5 claimed to save, but every edit already saves, ...
- The controller accepted 'not-an-address'. That value reaches bind time, ...

Every fix has a test that was confirmed to fail when the fix is reverted ...
```

一个提交一件事：无关改动拆成独立提交。

## 注释

默认不写注释。只有以下情况写：

- 代码本身表达不了的约束（不变量、次序要求、失败语义）。
- 外部接口或上游数据的坑（如 `servername` 与 `sni` 两种拼法并存）。
- 兼容性、安全性、性能陷阱。
- 为什么不能采用更直观的写法。

禁止：

- `// 修法一：...`、`// 方案二：...`
- 变更日志式注释。
- 评审记录、PR 讨论、AI 对话残留。
- 解释显而易见的事。

## 验证

提交前必须实际运行：

```bash
gofmt -l .          # 必须无输出
go vet ./...
go test ./...
```

行为或契约变更再加：

```bash
go build -o nak-test.exe . && python e2e_check.py   # 真实流量穿内核
./build.sh && python admin_e2e.py                    # 可写 API 与流量跟随
./build.sh && python contract_check.py               # /proxies 契约对 new-api 的形状
```

不得声称运行过未运行的命令。

修复缺陷的顺序固定：先让测试失败，再修——回退修复则测试必须红（见 docs/nak-dev-docs/1-决策记录/VERIFICATION_LOG-菜单六缺陷探测修复）。

## 审查清单

- 提交信息是否像 PR 复盘？是则打回。
- 注释是否在解释显而易见的事？是则删除。
- 是否声称测试通过但无命令/输出？是则打回。
- 是否使用 AI 但未披露？是则补充。
- 是否包含无关重构、格式化、重命名？是则拆分。
- 是否加宽了 scope 而没有 ADR 与内存复测？是则打回。

## 结语

我们制定这样的规则，不是为了刁难开发者。nak 的注释、提交与文档都在贯彻同一件事：每行代码都该能回答"为什么在，为什么这样写，代价是什么"。我们欢迎 AI 作为工具参与——规则约束的是不可解释的输出，不是使用工具的人。
