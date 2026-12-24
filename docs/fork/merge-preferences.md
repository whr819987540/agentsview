# 合并 upstream 时的取舍

维护者对合并 upstream 时各类冲突的取舍记录在这里。合并时先按本文决定，只有本文
没有覆盖的新情况才需要问维护者，问到的结果也补进本文。合并步骤见
[合并 upstream 的流程](upstream-merge.md)。

## 界面

- fork 已有的界面一律保留 fork 的样式，包括样式配置：`frontend/src/app.css` 里的
  变量、组件里的 CSS 和数字格式（例如 `343.1k ctx`、`12,814`）。upstream 的全站
  改版（例如 #2767）不带进这些界面。
- upstream 新引入的组件和页面用 upstream 的样式。
- upstream 升级 kit-ui 等界面依赖时可以跟进版本，但 fork 界面用到的样式变量要固定
  在 fork 的值。
- 会话详情不能有任何外观变化，包括会话头部、消息块、工具/思考/代码块、消息头按钮
  和右侧分析面板。合并前后用同一份数据截图，逐张对比，有差别就修到一致。
- 例外：粘贴到提示词里的截图显示在会话详情里，用 upstream 的样式（2026-12-23 的
  决定）。图片在提示词文字下面，点击看原图；图片取不到时显示
  `[image unavailable]`。
- upstream 给 fork 已有界面加的新按钮，默认不加进 fork 的布局，对应的快捷键可以
  保留。下文"逐项决定"里的例外照做。
- 顶栏保留 fork 的版本，包括会话相关的按钮和"趋势"标签。
- 命令面板是例外，用 upstream 的样式。

## 会话列表与关系

- Claude 会话 rewind 后跟随最后写入的分支，和 Claude Code 一致。upstream 以第一个
  子分支为主线的逻辑和测试，改成 fork 的语义。
- 压缩（`/compact`）不打断这条规则：用 `compact_boundary` 的 `logicalParentUuid`
  接回压缩前的对话，主会话只留最后写入的分支，超过三轮的旧分支照常存成分叉。
  upstream 按文件顺序显示压缩过的会话。没有可用的 `logicalParentUuid`，或文件里
  还有别的根时，仍按文件顺序显示全部消息（2026-12-24 的决定）。
- 谱系识别保留 fork 的模型。upstream 新增的谱系证据（例如 Claude Code 写的
  `derived-from` 记录）作为优先级更高的证据加进 fork 的模型，不替换它。
- 带 `derived-from` 记录的分叉显示为 ⑂ 分叉，不显示为 continuation。
- 只复制了历史、还没有自己一轮对话的分叉照样列出。
- upstream 把无人值守运行（`claude -p`、`codex exec`）挂到启动它的会话下，直接
  采用。
- 中途停止（unclean）的会话和其他会话一起按时间排序，不沉到底部。
- 侧边栏的分组和排序规则以 fork 为准。upstream 重构这部分代码时，把 fork 的规则
  移植到新结构里。

## 后端

- 两边对同一问题用不同机制、互不替代时，两边都保留。例如 Codex：fork 处理
  `thread_rolled_back` 回滚，upstream 把 undo history 拆成多页会话。
- Codex 里被回滚的轮次不显示，也不算提示次数和工具调用，但它们花掉的 token 照样计入
  用量和费用，按原轮次的模型和时间归属（2026-12-24 的决定）。upstream 以后处理
  `thread_rolled_back` 时，保留这条规则。
- 同一功能两边各做了一遍、upstream 更完整时，取 upstream，再把 fork 独有的行为
  移植上去。例如多标签页共享实时连接、消息跳转和阅读位置。
- fork 给共享接口加的功能，要在 upstream 新增或重构的存储实现上补齐，包括
  PostgreSQL 和 ClickHouse 副本上的结束标记、稍后标记和输入大纲。upstream 删除的
  后端（例如 DuckDB）连同 fork 在上面的改动一起删除。
- upstream 重建归档时给会话搬迁的元数据（星标、名字），fork 的文件夹和结束、稍后
  标记也要一起搬。
- 两边的 API 参数组合起来语义冲突、又没有调用方需要时，直接报错，不静默返回。例如
  `include_fork_context` 和 `compact_boundary` 同时传。
- Gemini CLI 的 token 按每次请求计：`tokens.input` 是该次请求的完整提示大小，已
  包含缓存部分，所以未缓存输入取 `input - cached`，上下文大小取 `input`，逐条
  相加（2026-12-24 的决定）。upstream #837 把它当成累计值，存相邻两条的差，会
  少算输入和缓存读取。upstream 改正之前，合并时不要带回
  `applyGeminiCumulativeDeltas` 和它的测试。依据见
  [会话格式来源](../internal/session-format-sources.md#gemini-cli-gemini)。
- fork 的顶层命令保留原名，放进 upstream 帮助的分组：`switch` 放"其他命令"，
  `curation` 放"数据命令"。

## CI

- fork 保留自己的精简 CI（`fork-checks.yml` 和 `fork-cjk-fts.yml`，都用 GitHub
  托管 runner），不跑 upstream 的 CI。upstream 的 CI workflow 在仓库设置里停用，
  一直保持停用，文件取 upstream 的版本不改。详见
  [CI workflow 的 runner](upstream-merge.md#ci-workflow-的-runner)。

## 不要的 upstream 功能

- 摩擦日志（Friction Log）：只去掉网页里的入口，包括顶栏标签和页面。后端、
  `agentsview friction` 命令和 MCP 工具保留，它们默认关闭，留着可以减少以后合并
  的冲突。文档把它写成命令行和 MCP 功能，截图流程不截它的页面。

## upstream 删掉、fork 保留的功能

- 趋势（Trends）页面和顶栏的"趋势"标签：fork 保留。upstream 删掉它们时（例如
  #3246），从 fork 恢复页面、路由、多语言文案、e2e 测试、截图和
  [使用指南](../usage.md#trends)里的说明。页面读取的
  `GET /api/v1/trends/terms` upstream 仍然保留。

## 2026-12 合并的逐项决定

upstream `bb35a2d0a`（v0.49.1 之后 8 个提交）合入 `fad28ec82` 时的决定，编号和
当时的冲突清单一致。

| 编号 | 冲突 | 决定 |
| ---- | ---- | ---- |
| B1 | Claude rewind 后的主线 | fork 的活分支；移植 upstream 的 hook 输出归属和 PR 链接传播 |
| B2 | Claude 谱系识别 | fork 的模型加上 `derived-from`；显示为 ⑂ 分叉；纯复制的分叉照样列出 |
| B3 | 无人值守运行挂到启动会话下 | 取 upstream |
| B4 | Codex 回滚和 undo history | 都保留；fork 的回滚预扫描改读解码后的数据流，支持 `.jsonl.zst` |
| B5 | sync 整段替换消息的条件 | 两边条件取并集 |
| B6 | dataVersion | 取 198，不声明 scope，升级时整库重新解析 |
| B7 | SQLite schema | 取并集 |
| B8 | 重建时 Codex 会话改 ID | 现在就补文件夹和结束、稍后标记的搬迁 |
| B9 | DuckDB 被删除 | 删除 fork 的改动 |
| B10 | PostgreSQL、ClickHouse 上的结束标记和输入大纲 | 迁到新结构，保留 |
| B11 | `include_fork_context` 和 `compact_boundary` 同时传 | 报错 |
| B12 | `cmd/agentsview/update.go` | 两边结合 |
| B13 | CLI 帮助只列出有分组的命令 | `switch`、`curation` 保留原名并加分组 |
| B14 | 生成文件和机械冲突 | 解决手写源文件后重新生成 |
| F1 | 多标签页实时连接 | 取 upstream 的 SharedWorker 方案 |
| F2 | 隐藏标签页暂停刷新 | upstream 为底，补上 fork 的时钟追平、等待新耗时数据和 250 ms 延迟 |
| F3 | 打开和重载会话的竞态 | upstream 的处理，移植 fork 的"重载时不闪空" |
| F4 | 消息跳转和阅读位置 | upstream 的跳转，移植 fork 的阅读位置功能 |
| F5 | 内存优化 | 都保留 |
| F6 | 键盘 | fork 的 `[` `]` 加上 upstream 的 `t` |
| F7 | 侧边栏分组和排序 | fork 的规则；unclean 会话按时间排 |
| F8 | 多语言文件、依赖、e2e 等机械冲突 | 取并集，依赖版本取 upstream |
| V01 | 首页 | fork：按需打开仪表盘 |
| V02 | 侧边栏和会话家族 | fork |
| V03 | 侧边栏行悬停按钮 | fork |
| V04 | 会话头部 | fork；不加 prompt 跳转按钮，`t` 可用；阅读宽度只放在设置页，默认满宽 |
| V05 | 会话操作菜单 | fork 的菜单，在"删除"上面加 upstream 的"分析工具效果" |
| V06 | 分叉会话开头 | fork |
| V07 | 消息块样式 | fork |
| V08 | 父会话中的分叉点标记 | fork |
| V09 | 消息头悬停按钮 | fork；不加"复制消息链接" |
| V10 | 右侧分析面板 | fork |
| V11 | 仪表盘 | fork |
| V12 | 命令面板 | upstream 的样式；新增"包含子 agent"按钮，默认关闭。子 agent 指 Claude Task 子 agent 和挂到启动会话下的无人值守运行，不含分叉和 continuation |
| V13 | 设置页 | 两边的设置项合并 |

## 2026-12-23 合并的逐项决定

upstream `76a440a84`（v0.53.0 之后 83 个提交）合入 `ce9c5560a` 时的决定。维护者
的总原则是：功能有冲突时用 fork 的版本，没有冲突的 upstream 功能、修复和提速都
合进来；粘贴的截图显示在会话详情里。其余各项按本文已有的规则定。

| 编号 | 冲突 | 决定 |
| ---- | ---- | ---- |
| C1 | dataVersion | 取 257，不声明 scope；fork 的 198–205 由它取代 |
| C2 | 接口版本和 ClickHouse 结构版本 | `server.APIVersion` 取 89，ClickHouse `SchemaVersion` 取 17 |
| C3 | Claude rewind 主线和谱系 | fork 的模型；移植 upstream 对 `forkedFrom` 标记、启动会话和截断重写的修复。由别的 agent 启动的分叉，父会话是启动者，分叉来源记在 `forked_from_session_id` |
| C4 | Antigravity 解码 | fork 的解码器和来源顺序（sidecar、brain transcript、数据库），移植 upstream 的修复；猜字符串的旧解码删掉。IDE 会话只取一个来源，不再把数据库和 brain transcript 相加 |
| C5 | `/api/v1/usage/hourly` 两边各做了一遍 | fork 的返回内容、小时划分和图表；底层改读 upstream 的用量缓存，并补上 upstream 的字段和参数 |
| C6 | 全局搜索和内容搜索 | upstream 的新结构和快速路径；fork 的回收站、隐藏目录、排除子 agent 条件由共用函数提供 |
| C7 | 文件监听 | upstream 的结构；fork 给 Antigravity CLI 的单独节奏保留 |
| C8 | 回收站连同子 agent（#4477） | 取 upstream；逻辑上接续的会话不跟着进回收站 |
| S1 | 侧边栏行改成 agent 图标和 Markdown 标题（#3734） | 不要；侧边栏行用 fork 的 |
| S2 | 侧边栏筛选 | 加入 upstream 的 Git 分支筛选 |
| S3 | 会话详情里的彩色 diff 代码块（#4020）、工具组分页（#3723）、复制按钮改版（#3719） | 不要 |
| S4 | 会话详情里的行为修复 | 要：滚到顶部加载更早消息、切换分支后重读置顶、复制完整内容、失效的文件链接显示为代码、Codex code-mode 命令、Antigravity 会话间消息、T3 Code 指令折叠 |
| S5 | 设置页 | 两边合并，分组用 upstream 的，外观用 fork 的。fork 的"归档内容"并入"隐私与存储"；agent 目录只有一个面板 |
| S6 | 用量页按分支分组 | 要；按小时查看没有分支数据，分组选"分支"时只能按天看。点击分支聚焦不要 |
| S7 | 筛选按钮按最宽选项定宽、只显示选中值（#3771、#3799） | 不要 |
| S8 | 包管理和 lint | 跟随 upstream：npm 换成 Bun，`golangci-lint custom` 换成 fastgcl |
