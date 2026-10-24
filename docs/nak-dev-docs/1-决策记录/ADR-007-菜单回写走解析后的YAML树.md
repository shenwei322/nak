# ADR-007：菜单回写走解析后的 YAML 树，而非内核配置结构体

| 属性 | 内容 |
|---|---|
| 状态 | 已采纳 |
| 日期 | 2026-10-24 |
| 决策者 | AI Agent |
| 关联 | 提交 64a52a3、108102e；`menu/edit.go` 的 `profileDoc` / `save` |

## 背景

菜单要修改 profile 里的端口、controller、secret 并写回。最顺手的做法是把 profile 反序列化进 `config.Profile`、改字段、再序列化回去——但 `config.Profile` 是**内核自己的视图**：订阅 profile 携带的 rules、DNS、鉴权字段、注释、键顺序，内核一律不读，也就一律不在结构体里。用内核结构体回写，等于每次保存都把没读到的部分删掉。菜单手里的订阅 profile 是服务商生成的活文件，不是本内核的私有配置。

## 决策

菜单编辑全部经过 **`yaml.Node` 树**（`profileDoc`）：按路径定位到具体键做点改，树里其余部分原样保留——未知字段、注释、键序都不动。配套两条：

1. **每次保存先写 `.bak`**。菜单改的是服务商生成的文件，改坏了用户可能丢掉整个订阅；单个 `.bak` 而不是时间戳系列，因为连续保存会让旧备份很快失去价值。
2. **改 listener 端口必须联动改组名**。region 组名携带端口（ADR-002），只改 listener 会让名字与绑定漂移；菜单同时重命名 `region-<LABEL>-<PORT>` 组，两边保持一致。若**两个 listener 共享一个组**，重命名会拆散另一边——这种编辑直接拒绝，因为正确的解法是先拆组，那是用户的决定不是菜单的决定。

## 备选方案

### 方案 用 config.Profile 结构体回写
- 优点：类型安全，代码量最小
- 缺点：结构体没有 rules/DNS/未知键，保存即删除；注释与键序全丢
- 为何不选：README 的表述是「Menu edits go through the parsed YAML tree … because round-tripping a partial struct would delete them」

### 方案 模板重生成：读出需要的值，套模板写新文件
- 优点：输出完全可控
- 缺点：同样丢注释与未知字段；模板与真实 profile 形态永远在追
- 为何不选：比结构体回写多做了同样错误的事

### 方案 共享组时自动拆成两个组
- 优点：编辑总能成功
- 缺点：拆组改变成员表与故障转移语义，静默替用户做架构决定
- 为何不选：拒绝并解释，好过替用户改对拓扑

## 影响
- menu/edit.go（`profileDoc` 的树操作、`save` 的 `.bak` 写入、端口/组名联动与共享组拒绝）
- menu/menu.go（编辑入口与重启提示）
- menu/validate_test.go、shared_group_test.go（联动与拒绝的测试）

## 修订记录
| 日期 | 版本 | 修改内容 | 修改人 |
|---|---|---|---|
| 2026-10-24 | v1.0 | 初版创建（决策补记） | AI Agent |
