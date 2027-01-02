# Post-`ce9c5560a` 深度代码审阅与修复清单（上游合并 · 深链过滤 · 目录用量 · Markdown 扫描）

- **审查基线**：`main` @ `85e4866d2`（PR `#126` 合并提交，代码树与分支头提交 `99a7f0cae` 完全一致；审阅区间 `ce9c5560a..85e4866d2`，覆盖 PR `#105` 上游 `v0.50.0..v0.53.0` 合并及后续修复 PR `#106..#123`、PR `#124` 裸会话深链无过滤保持、PR `#125` Usage 多目录 `source_dir` 筛选、PR `#126` 单波浪号删除线显式开关）
- **审查日期**：2027-01-01
- **审查方法**：先完成审阅区间定界，并行派发 4 路只读专项视角排查，再由独立复核视角在 `99a7f0cae`（= `85e4866d2`）逐行核对源码、运行隔离 Go 单测与前端 Vitest 最小复现用例做交叉去噪：
  - 视角 1（`PR #105 Go / Storage / Parser / CI`）：`dataVersion` `257..263` 整库无损重建与元数据迁移、Claude / Codex / Gemini / Antigravity 解析与谱系、SQLite / PostgreSQL / ClickHouse 三后端搜索与隐藏目录、CLI 与 GitHub Actions workflow 重试配置
  - 视角 2（`PR #105 Frontend + PR #124 Deep-Link Filters`）：fork 界面样式与 8 语言文案对齐、侧栏分组与树引导线、SharedWorker 实时事件总线、裸 `/sessions/<id>` 深链与 `yokedDates` / `popstate` 过滤状态同步
  - 视角 3（`PR #125 Usage Source-Directory Filter`）：多 home 目录分组与会话计数、前缀匹配 SQL 边界安全、SQLite 日志化热缓存与窄窗口加载、跨操作系统路径分隔符、`servicehttp` API 版本门控与多后端测试覆盖
  - 视角 4（`PR #126 Opt-in Single-Tilde Strikethrough`）：Marked 分词边界、8 路渲染缓存与 4 路会话内搜索块缓存、未知 XML 块预格式化扫描器、全量渲染调用点与本地化键集合
  - 独立复核（`Verifier`）：回读源码核实精确文件行号与符号，执行隔离复现测试确认触发链路，剔除误报与 `ce9c5560a` 之前的存量非回归项

## 各 PR 审阅结论概览（基于 `85e4866d2` / `99a7f0cae`）

- **PR `#105`（`feat: merge upstream v0.50.0 through v0.53.0`，`92fea637d`，含 `#106..#123` 后续修复）**：核心 fork 架构（`dataVersion` `257..263` unscoped 重建、文件夹/结束标记/续接/回退输入/分叉点元数据迁移、Claude 活分支与 `/compact`、Gemini 单请求 token 累加、fork 界面样式/趋势页/摩擦日志网页入口移除、SharedWorker 实时连接、8 语言对齐、副本列与推送指纹）核查健康；剩余 **0 High、4 Medium、3 Low** 待修（`M-01..M-04`、`L-01..L-03`）。
- **PR `#124`（`fix(frontend): keep bare session deep links unfiltered`，`0d219c498`）**：存在 **1 High、1 Medium** 回归（`H-02`、`M-05`）。提交 `cc8273277` 在 `resetFiltersForRoot` 后重新放开了裸 `/sessions/<id>` 深链上的 `sessionEntryDateParams`，开启跨页联动日期（`yokedDates`）时会击穿 `filterPersistenceHeld` 并永久覆写 `localStorage["session-filters"]` 中已保存的非日期筛选条件；浏览器后退（`popstate`）回到初始裸深链也会将筛选条件恢复到裸 URL 上。
- **PR `#125`（`feat(usage): add source directory filter for multi-home CLIs`，`4c357a6e8`）**：存在 **1 High、3 Medium、4 Low** 缺陷（`H-01`、`M-06..M-08`、`L-04..L-07`）。稳态 SQLite 日志化用量热缓存在 `SourceRoots` 激活窄窗口查询时漏选 `s.git_branch`，导致按分支分组全部塌缩为空字符串（`(no branch)`）；`RootDBFile` 虚拟容器路径（含默认 Hermes `~/.hermes/state.db#<id>`）、跨系统副本路径分隔符及 `servicehttp` API 版本门控亦需补齐。
- **PR `#126`（`feat(markdown): make single-tilde strikethrough opt-in`，`85e4866d2` / `99a7f0cae`）**：整体稳健，存在 **0 High、1 Medium、0 Low** 边界缺陷（`M-09`）：`nextScannerToken` 拒绝多波浪号串（`~~` / `~~~`）时仅前进 1 个字符而非跳过整段连续 `~+`，导致未知 XML 块扫描与 Marked 分词失步。

> **编号与复选框使用规则**：
> - 本清单按严重度统一编号为 `H-01..H-02`、`M-01..M-09`、`L-01..L-07`，共 **18 项**已复核确认（**High 2 项**、**Medium 9 项**、**Low 7 项**）。
> - 每个修复批次均须在 `.worktrees/<topic>` 独立工作树与功能分支上开发、验证并提交。PR 合并前，将本批次已完成条目的 `- [ ]` 改为 `- [x]`，并在标题行尾注明 PR 号（例如 `- [x] \`H-01\` ...（PR #128）`）。
> - 若某条目仅部分修复，保留 `- [ ]`，并在该条目末尾追加一行 `部分完成（PR #xx）：已做...；未做...，原因...`。
> - 修复前必须在最新 `main` 上复核目标文件行号、上下文以及当前最新的 `server.APIVersion` 与 `db.dataVersion`。本 fork 的 PR 统一使用 **merge commit** 合并（`gh pr merge <num> --repo <owner>/<repo> --merge --match-head-commit <sha>`，禁止 squash 或 rebase）。

---

## 通道 × 批次总览表

按代码目录边界、OpenAPI 契约重生成依赖、`dataVersion` 语料摘要记录与 CI 触发范围，将 18 项问题划分为 **4 条互不重叠的并行通道、共 5 个内聚批次（`Batch A`..`Batch E`）**。既可按 `Batch A -> Batch B -> Batch C -> Batch D -> Batch E` 全串行逐批推进，也可按 4 条通道并行推进（其中 **Channel 1 内部 `Batch A -> Batch B` 必须严格串行**）：

| 并行通道 | 批次（通道内串行） | 主题 | 包含条目 | 主要改动文件边界 | 共享版本号 / 生成产物约束 | 触发的 Fork CI |
| --- | --- | --- | --- | --- | --- | --- |
| **Channel 1：`Storage & API`** | **Batch A** | Usage 热缓存分支列、`source_dir` 虚拟容器路径与跨系统分隔符、`servicehttp` 版本门控及测试矩阵补齐 | `H-01`, `M-06`, `M-07`, `M-08`, `L-04`, `L-05`, `L-06`, `L-07`（8 项） | `internal/db/{usage_cache_candidates,hidden_sources,filter_matrix_test,usage_source_roots_test}.go`、`internal/config/agent_directories.go`、`internal/service/{usage,direct}.go`、`internal/servicehttp/http.go`、`cmd/agentsview/usage.go`、`internal/dbtest/`（及 `internal/postgres/`、`internal/clickhouse/` 新增 `*_test.go`） | **不升 `APIVersion`、不改 `openapi.yaml`、不升 `dataVersion`**（`M-08` 仅新增客户端常量 `UsageSourceDirAPIVersion = 90` 校验既有 `APIVersion = 90` 服务端） | `Fork Checks` + `Fork CJK FTS` |
| **Channel 1：`Storage & API`** | **Batch B**（须待 Batch A 合入 `main` 后拉起） | 侧栏分支选择器 `hidden_dirs` 过滤、设置页 `scan_dirs` 规范化路径返回与 OpenAPI 统一重生成 | `M-01`, `L-01`（2 项） | `internal/db/sessions.go`、`internal/postgres/{sessions,hosted_forward}.go`、`internal/clickhouse/sessions.go`、`internal/config/config.go`、`internal/server/{server,huma_routes_metadata,huma_routes_settings}.go`、`cmd/agentsview/testdata/api_versions/`、`openapi.yaml`、`internal/apiclient/client.gen.go`、`frontend/src/lib/api/generated/**`、`frontend/src/lib/components/{filters/SessionFilterControl,settings/AgentDirSettings}.svelte` | **单次统一升级 `server.APIVersion`（`90 -> 91`）**，新增一条 `cmd/agentsview/testdata/api_versions/91-<contract>-<summary>` 记录并执行一次 `cd frontend && npm run generate:api`；直接复用 Batch A 修好的 `HiddenSourcesPredicate` | `Fork Checks` + `Fork CJK FTS` |
| **Channel 2：`Parser & Lineage`** | **Batch C** | Claude `derived-from` 谱系、Antigravity CLI 多跳 raw capture、Codex 同格式回放与回滚隐藏用量对账 | `M-02`, `M-03`, `M-04`, `L-02`（4 项） | `internal/parser/{claude,claude_provider,antigravity_cli_raw_capture,codex_fork_replay,codex}.go`、`internal/service/codex_fork_context.go`、`internal/sync/codex_fork.go`、`internal/db/db.go`（仅 `dataVersion` 常量与注释）、`internal/parser/testdata/data-version-output-digests/` | **单次协调升级 `dataVersion`（`263 -> 264`，保持 unscoped，不写入 `dataVersionScopes`）**，在 `internal/parser/testdata/data-version-output-digests/` 生成唯一 `264-<digest>.json` 记录 | `Fork Checks` + `Fork CJK FTS` |
| **Channel 3：`Frontend State & Markdown`** | **Batch D** | 裸 `/sessions/<id>` 深链 `yokedDates` 持久化保护、`popstate` 无过滤回退与 Markdown 未知 XML 块多波浪号扫描同步 | `H-02`, `M-05`, `M-09`（3 项） | `frontend/src/App.svelte`、`frontend/src/App.test.ts`、`frontend/src/lib/stores/sessions.svelte.ts`（及必要时 `router.svelte.ts`）、`frontend/src/lib/utils/markdown.{ts,test.ts}` | **不改后端路由、不改 `frontend/src/lib/api/generated/**`**，与 Batch B 前端组件零文件交集 | `Fork Checks` |
| **Channel 4：`CI Workflows`** | **Batch E** | `fork-cjk-fts.yml` 与 `rolling-release.yml` 下载重试及 Windows MinGW 预装回退加固 | `L-03`（1 项） | `.github/workflows/{fork-cjk-fts,rolling-release}.yml` | 不改业务代码、OpenAPI 契约或 `dataVersion` | `Fork Checks` + `Fork CJK FTS` |

### 条目编号 -> 批次速查索引

- **High（2）**：`H-01` -> Batch A；`H-02` -> Batch D
- **Medium（9）**：`M-01` -> Batch B；`M-02` -> Batch C；`M-03` -> Batch C；`M-04` -> Batch C；`M-05` -> Batch D；`M-06` -> Batch A；`M-07` -> Batch A；`M-08` -> Batch A；`M-09` -> Batch D
- **Low（7）**：`L-01` -> Batch B；`L-02` -> Batch C；`L-03` -> Batch E；`L-04` -> Batch A；`L-05` -> Batch A；`L-06` -> Batch A；`L-07` -> Batch A

### `agentsview` 专属全局碰撞点与跨批次协调规则

1. **`APIVersion` 与 OpenAPI 生成文件单点串行规则（`Batch A -> Batch B`）**：
   - 当前 `internal/server/server.go:88` 为 `APIVersion = 90`。`cmd/agentsview/api_version_contract_test.go`（`TestAPIVersionContract`）会对剥离文案后的规范化 OpenAPI 文档计算摘要，任何 Huma 路由输入/输出结构变化都要求递增 `server.APIVersion`、在 `cmd/agentsview/testdata/api_versions/` 新增 `<version>-<contract-digest>-<summary-digest>`，并通过 `cd frontend && npm run generate:api` 同步重生成 `openapi.yaml`、`internal/apiclient/client.gen.go` 与 `frontend/src/lib/api/generated/**`。
   - `M-01`（`GET /api/v1/branch-names` 新增 `apply_hidden_dirs` 查询参数）与 `L-01`（`GET /api/v1/settings` 返回 `scan_dirs` 对应的解析后规范根路径）均改动 Huma OpenAPI 结构。将两项合并在 **Batch B** 一次性重生成并只升一次 `APIVersion`（`90 -> 91`），可彻底避免两个分支同时占用版本 `91` 触发 `API version 91 has different contract digests` 以及 `openapi.yaml` / `client.gen.go` 合并冲突。若因特殊原因需将 `M-01` 与 `L-01` 拆为两个 PR，也必须严格串行，后合入分支先合并最新 `main` 再取 `92` 重新执行 `npm run generate:api`。
   - `M-08` 针对的是 PR `#125` 在 `APIVersion = 90` 已上线的 `source_dir` 查询参数，仅在客户端补 `service.UsageSourceDirAPIVersion = 90` 版本门控，不触碰 OpenAPI 生成链，留在 **Batch A** 先行合入。
2. **`dataVersion` 与语料输出摘要单点收敛规则（`Batch C`）**：
   - 当前 `internal/db/db.go:889` 为 `dataVersion = 263`（`ForkRebuildDataVersion = 257`，`257..263` 均不写入 `dataVersionScopes`，维持 unscoped 整库无损重解析以保障 `agentsview switch` 切回旧版本时的重解析不变量）。`internal/parser/data_version_output_test.go`（`TestParsedOutputMatchesDataVersion`）强制要求当前 `dataVersion` 拥有匹配的 `internal/parser/testdata/data-version-output-digests/<version>-<digest>.json`，且同一版本号最多只能有一条 `bump: true` 记录。
   - `M-02`（`claude.go` 修复 `recordedForkParent` 在无兄弟目录扫描或越过 256 行头部嗅探窗口时的分叉归属）会改变受影响 Claude 会话落库的 `ParentSessionID`、`RelationshipType` 与重放前缀裁剪结果，需要升级一次 `dataVersion` 以重解析存量归档。`L-02`（`codex.go` 仅在 `processRolledBack` 未发出隐藏用量行时记录 `rolledBackOrigins`）改变 `sess.CodexFork.RolledBack` 内存集合及 `internal/sync/codex_fork.go` 中 `reconcileCodexFork` 的归档保留判定。将 `M-02`、`M-03`、`M-04`、`L-02` 全部收敛在 **Batch C**，全轮只做一次 unscoped `dataVersion` 升级（`263 -> 264`）并只生成一份 `264-<digest>.json`。
3. **并行通道间零文件冲突守卫**：
   - **Batch C（`M-04`）禁止修改 `internal/service/direct.go`**：`direct.go:834` 的 `truncateForkContextToReplay` 本身与 agent 类型无关，`M-04` 仅需修改 `internal/service/codex_fork_context.go` 与 `internal/parser/codex_fork_replay.go`（新增测试放入 `internal/service/codex_fork_context_test.go`），从而与 Batch A（`L-06`）修改的 `internal/service/direct.go:1599-1611` 保持零文件交集。
   - **多通道并行勾选本清单时的合并提示**：各批次仅勾选各自 `## Batch X` 章节内的复选框，章节之间留有充足上下文行，Git 三方合并可自动合入；每次推送前仍须按 `AGENTS.md` 核对 `main` 上最新的 `APIVersion` 与 `dataVersion` 未被其他 PR 占用。

---

## Batch A：Usage 热缓存、`source_dir` 路径匹配、版本门控与多后端测试（Channel 1 · 第一批）

### - [x] `H-01` [Batch A] [Storage · High] SQLite 日志化用量热缓存在激活 `source_dir` 过滤时漏选 `s.git_branch`，导致按分支拆分全部塌缩为 `""`（`(no branch)`）（PR #128）
- **来源 PR**：PR `#125`（`4c357a6e8`，`feat(usage): add source directory filter for multi-home CLIs`）
- **位置**：
  - `internal/db/usage.go:220-222`（`RequiresArchiveSessionFilter()` 在 `len(f.SourceRoots) > 0` 时返回 `true`）
  - `internal/db/usage_cache_daily.go:39-41,92-95`（`getDailyUsageUncached` 将查询类型切为 `usageQueryKindToken`；`assembleDailyUsageFacts` 按 `group.GitBranch` 聚合分支桶）
  - `internal/db/usage_cache_journal.go:215,349`（`prepareJournaledUsageWindow` 与 `captureJournaledUsageWindow` 以 `narrow: true` 调用 `loadUsageSnapshotSessions`）
  - `internal/db/usage_cache_candidates.go:450,464-469`（`loadUsageQuerySessionRecords` 中 `{"s.git_branch", &record.session.GitBranch, false}` 的 `window` 标志为 `false`，在 `narrow == true` 时不查询 `s.git_branch` 列）
  - `internal/db/usage_rollup_query.go:398-406,501,835`（`scanUsageDailyRollupRows` 与 `aggregateUsageRollupExceptions` 将空字符串 `session.GitBranch` 写入所有 `usageFactsGroup`；`verifyForwardUsageRollupSessions` 还将空的 `snapshot.Sessions[idx].GitBranch` 与 `item.baked.GitBranch` 比对，在并发写入校验时误判前向安装校验失败）
- **触发条件与复现证据**：
  - 当 SQLite 用量缓存完成后台日志回填（`StartUsageCacheBackfill` + `WaitUsageCacheBackfill` 稳态覆盖，或执行过一次无过滤 `/usage` 查询）后，在 `/usage` 页面同时开启 **Directory**（`source_dir`）筛选与按 **Branch** 分组（`branch_breakdowns=true`）。
  - 隔离 `internal/db` 单测复现证明：完成 `StartUsageCacheBackfill` + `WaitUsageCacheBackfill` 后，带 `BranchBreakdowns: true` 与 `SourceRoots` 调用 `GetDailyUsage` 返回 `Daily[0].BranchBreakdowns[0].Branch == ""`，而 `getDailyUsageLegacy` 返回真实分支 `"feat/branch-a"`。（现有 `internal/db/usage_source_roots_test.go:80-83` 的 `TestUsageSourceRootsFiltering` 未写入非空 `GitBranch`、未开启 `BranchBreakdowns: true`，且未运行 `StartUsageCacheBackfill`，因此未能覆盖日志化热路径。）
  - **用户影响**：在 SQLite 上任选一个目录筛选并按分支查看用量时，所有未变更会话的分支统一丢失为 `(no branch)`，且与冷启动 SQLite、PostgreSQL（`pgCaptureUsageMetadata` 始终查询 `COALESCE(s.git_branch, '')`）及 ClickHouse 结果不一致。
- **修复方案**：
  - 在 `internal/db/usage_cache_candidates.go:450` 将 `s.git_branch` 的 `window` 标志改为 `true`（`{"s.git_branch", &record.session.GitBranch, true}`）。
  - 在 `internal/db/usage_source_roots_test.go` 中为会话写入非空 `GitBranch`，先执行 `StartUsageCacheBackfill` + `WaitUsageCacheBackfill` 进入热日志态，再以 `BranchBreakdowns: true` + `SourceRoots` 断言分支明细与 `getDailyUsageLegacy` 一致。
- **验证命令**：
  - `go test -tags fts5 ./internal/db -run 'TestUsageSourceRoots|TestDailyUsage|TestUsageRollup' -count=1`

### - [x] `M-06` [Batch A] [Storage / Config · Medium] `RootDBFile` / 虚拟容器型 provider（`hermes`、`augure-desktop`、`goose`、`crush`）目录计数与 `source_dir` 过滤失配，含默认 Hermes（`~/.hermes/state.db#<id>`）（PR #128、#130）
- **来源 PR**：PR `#125`（`4c357a6e8`）
- **位置**：
  - `internal/db/hidden_sources.go:35-46,63-75`（`sessionSourceRootPrefix`、`sourceRootsMatchExpr`）
  - `internal/config/agent_directories.go:214-268`（`SessionSourceGroupHome`、`AgentSourceGroups`）
  - 关联实现参考：`internal/parser/types.go:854-865,1378`、`internal/parser/hermes.go:661-678`（`hermesStatePaths`）、`internal/parser/virtual_source_path.go:10-12`（`VirtualSourcePath`）
- **触发条件与复现证据**：
  - 隔离 `internal/db` 单测复现出两类失配路径：
    1. **默认 Hermes 安装**：默认 `AgentDirs[AgentHermes]` 配置为 `~/.hermes/sessions`，而 `hermesStatePaths` 会向上查找同级 `~/.hermes/state.db` 并将 `sessions.file_path` 存为 `<hermes-home>/state.db#<sessionID>`。`AgentSourceGroups` 仅保留 `<hermes-home>/sessions`，前缀 `<hermes-home>/sessions/` 永远无法匹配 `<hermes-home>/state.db#<sessionID>`。
    2. **直接配置 `RootDBFile` 单库路径**：按 `CheckScanRootKind` 允许的方式直接配置 SQLite 文件根路径（如 `/profiles/work/state.db`、`/profiles/work/sessions.db`、`/workspace/.crush/crush.db`）时，`sourceRootsMatchExpr` 只匹配 `file_path = <dbPath>` 或前缀 `<dbPath>/`，不匹配 `VirtualSourcePath` 生成的 `<dbPath>#<sessionID>`（分隔符为 `#` 而非 `/`）。
  - 两种场景下目录计数均返回 `SessionCount = 0`、用量聚合 `InputTokens = 0`。
  - **用户影响**：`GET /api/v1/usage/directories` 因计数为 `0` 漏列上述目录；传入 `source_dir=<agent>:<path>` 返回 `$0.00` 空报告；同时 `HiddenSourcesPredicate` 也无法隐藏单文件数据库根路径下的 `#<id>` 虚拟成员会话。
- **修复方案**：
  - 在 `internal/db/hidden_sources.go` 的 `sourceRootsMatchExpr` 中，除匹配 `path = exact` 与 `startsWith(path, prefix)`（`<exact>/`）外，同时匹配 `startsWith(path, exact+"#")`（注意同步确认每个 `SessionSourceRoot` 的绑定参数个数变化，与同批次 `L-05` 的动态分块计算联动）。
  - 在 `internal/config/agent_directories.go`（`AgentSourceGroups` / `ResolveUsageSourceDir`）中，当 `AgentHermes` 的配置根路径以 `/sessions`（或 `\sessions`）结尾时，将同级 `state.db` 一并纳入该目录组的匹配 `Dirs`。
- **验证命令**：
  - `go test -tags fts5 ./internal/db ./internal/config ./internal/server -run 'TestUsage|TestHiddenSources|TestAgentSourceGroups' -count=1`

### - [x] `M-07` [Batch A] [Config / Service / Storage · Medium] 跨操作系统路径分隔符在远端副本或多系统归档上破坏 `ResolveUsageSourceDir`、`NormalizeSourceRoots` 与 `sessionSourceRootPrefix`（PR #128、#130）
- **来源 PR**：PR `#125`（`4c357a6e8`）
- **位置**：
  - `internal/config/agent_directories.go:218-231,335-341`（`SessionSourceGroupHome`、`ResolveUsageSourceDir`）
  - `internal/service/usage.go:248,282-290`（`NormalizeSourceRoots`、`expandUsageSourceDirs`）
  - `internal/db/hidden_sources.go:40-45`（`sessionSourceRootPrefix`）
- **触发条件与复现证据**：
  - Linux 上运行的 `pg serve`、`clickhouse serve` 或导入的多机归档中保存了 Windows 客户端推送的 `sessions.file_path`（例如 `C:\profiles\work\.codex-work\sessions\rollout-1.jsonl`），收到 `source_dir=codex:C:\profiles\work\.codex-work`；或 Windows 服务端收到 POSIX 路径 `source_dir=codex:/profiles/work/.codex-work`。
  - 上述三处均直接调用宿主机 `filepath.Clean` 与 `filepath.Separator`，在 Linux 上会拼出混合分隔符 `C:\profiles\work\.codex-work/sessions/`，在 Windows 上会把 `/` 全部改写为 `\`，导致字节精确前缀匹配 `startsWithSQL` 全部失配。
  - **用户影响**：副本模式或跨平台归档下按异构操作系统的 `source_dir` 筛选命中 `0` 行，返回空报告。
- **修复方案**：
  - 抽取平台无关的路径风格识别辅助函数（识别 `s3://`、Windows 盘符如 `C:\` / `C:/` 及 UNC `\\server\share`、以及 POSIX `/` 路径），在路径清理、home 子目录后缀剥离/展开及 `sessionSourceRootPrefix` 追加末尾分隔符时保留路径自身的分隔符风格，而不依赖宿主机 `filepath.Separator`。
- **验证命令**：
  - `go test -tags fts5 ./internal/config ./internal/service ./internal/db -run 'TestResolveUsageSourceDir|TestNormalizeSourceRoots|TestUsageSourceRoots' -count=1`

### - [x] `M-08` [Batch A] [Client / HTTP · Medium] `servicehttp`（`httpBackend`）向旧版守护进程发送 `SourceDirs` 时缺少 `requireAPIVersion` 门控，且 `bufferedUsageSummaryQuery` 丢失 `SourceDir`（PR #128）
- **来源 PR**：PR `#125`（`4c357a6e8`）
- **位置**：
  - `internal/servicehttp/http.go:1200-1225,1321-1343,1458-1527`（`UsageSummary`、`UsageHourly`、`UsagePairwiseComparison`、`bufferedUsageSummaryQuery`）
  - `cmd/agentsview/usage.go:629-638`
  - `internal/server/server.go:80-88`（`APIVersion = 90`）
- **触发条件与复现证据**：
  - 使用 Go CLI / `servicehttp` 客户端携带非空 `req.SourceDirs` 访问 `APIVersion < 90` 的旧版守护进程（按仓库规范，Go CLI / HTTP 客户端负责 `requireAPIVersion` 版本门控），或走流式回退路径经 `bufferedUsageSummaryQuery` 构造缓冲查询。
  - 旧版服务端会静默忽略未知的 `source_dir` 查询参数并返回未过滤的全目录总计，而非明确报版本不兼容错误；`bufferedUsageSummaryQuery` 转换时未复制 `SourceDir: q.SourceDir`，直接丢弃目录筛选。
- **修复方案**：
  - 在 `internal/service` 定义 `UsageSourceDirAPIVersion = 90`（无需修改 `server.APIVersion` 或 `openapi.yaml`），在 `httpBackend` 的所有支持 `req.SourceDirs` 的用量请求入口（`UsageSummary`、流式摘要、`UsageHourly`、`UsageComparison` / `UsagePairwiseComparison`、`UsageTopSessions` 等，凡携带 `len(req.SourceDirs) > 0` 处统一核查）调用 `b.requireAPIVersion(ctx, service.UsageSourceDirAPIVersion, ...)`。
  - 在 `bufferedUsageSummaryQuery` 中补齐 `SourceDir: q.SourceDir`。
- **验证命令**：
  - `go test -tags fts5 ./internal/servicehttp ./cmd/agentsview -run 'TestUsage' -count=1`

### - [x] `L-04` [Batch A] [Service · Low] `service.BuildUsageFilter`（`expandUsageSourceDirs`）缺少 `~` 家目录展开，与 `Config.ResolveUsageSourceDir` 不一致（PR #128）
- **来源 PR**：PR `#125`（`4c357a6e8`）
- **位置**：
  - `internal/service/usage.go:264-292`（对比 `internal/config/agent_directories.go:303`）
- **触发条件与复现证据**：
  - 不经过 `Server.resolveUsageSourceDirs` 而直接调用 `service.SessionService` 或 `service.BuildUsageFilter` 并传入 `SourceDirs: []string{"codex:~/.codex-work"}` 时，`expandUsageSourceDirs` 未做 `~` 展开，直接生成相对路径 `"~/.codex-work/sessions"`，导致匹配 `0` 条会话。
- **修复方案**：
  - 在 `expandUsageSourceDirs` 执行路径清理前（对非 `s3://` 且非异构 Windows 盘符的 `~` / `~/...` 路径）通过 `pathutil.ExpandHome` 展开家目录。
- **验证命令**：
  - `go test -tags fts5 ./internal/service -run 'TestBuildUsageFilter|TestExpandUsageSourceDirs' -count=1`

### - [x] `L-05` [Batch A] [Storage · Low] `loadUsageQuerySessionRecords` 使用固定 `batchSize = 900` 未扣除 `len(filterArgs)`，多 `SourceRoots` 下存在超出 SQLite 999 绑定变量上限风险（PR #128、#130）
- **来源 PR**：PR `#125`（`4c357a6e8`）
- **位置**：
  - `internal/db/usage_cache_candidates.go:430,470-483`（对比 `internal/db/usage_rollup_query.go:292` 的 `verifyForwardUsageRollupSessions`）
- **触发条件与复现证据**：
  - 每个 `SessionSourceRoot` 在 `sourceRootsMatchExpr` 中占用 4 个绑定参数（`M-06` 补齐 `<exact>#` 前缀后将增至 6 个参数）。当候选会话数 `>= 900` 且 `SourceRoots` 达到约 17–25 个根路径（例如配置十余个多账户 Codex home，每个 home 展开为 `sessions` + `archived_sessions` 两个根）时，`len(filterArgs) + len(idArgs) > 999`，在 999 变量上限的 SQLite 构建或测试（`forceReaderVarLimit(..., 999)`）下直接报 `too many SQL variables`。
- **修复方案**：
  - 与 `verifyForwardUsageRollupSessions` 对齐，按 `chunkSize := max(1, maxSQLVars-len(filterArgs))` 动态计算每批查询的会话 ID 分块大小。
- **验证命令**：
  - `go test -tags fts5 ./internal/db -run 'TestUsageSourceRoots|TestLoadUsageQuerySessionRecords' -count=1`

### - [x] `L-06` [Batch A] [Service · Low] `directBackend.UsageSummary` 在仅按无逐消息 token 数据的 provider 的 `source_dir` 筛选而未传 `agent` 时，遗漏 `UnsupportedUsage` 提示横幅（PR #128、#130）
- **来源 PR**：PR `#125`（`4c357a6e8`）
- **位置**：
  - `internal/service/direct.go:1599-1611`
- **触发条件与复现证据**：
  - 在 `/usage` 页面将 Agent 保持为“全部”（`f.Agent == ""`），但通过 `source_dir=copilot:~/.copilot`（或 `factory` / `goose` / `crush` 等无逐消息 token 数据的 provider 目录）筛选时，`AgentFilterLacksPerMessageTokenData(f.Agent)` 仅检查 `f.Agent`，跳过 `UnsupportedUsage` 判定，导致前端展示空白 `$0.00` 报表而非“该 provider 无逐消息 token 数据”的说明横幅。
- **修复方案**：
  - 当 `f.Agent == ""` 且 `len(f.SourceRoots) > 0` 时，从 `f.SourceRoots` 推导去重后的有效 agent 集合（或与 `f.Agent` 求交集）后再传入 `AgentFilterLacksPerMessageTokenData` 与 `UnsupportedUsageKindForAgentFilter`。
- **验证命令**：
  - `go test -tags fts5 ./internal/service -run 'TestUsageSummaryUnsupported' -count=1`

### - [x] `L-07` [Batch A] [Testing · Low] `TestFilterMatrixUsage` 存在镜像断言、`TestUsageSourceRootsFiltering` 未真正预热日志缓存，且缺少 PostgreSQL / ClickHouse 的 `source_dir` 集成对等测试（PR #128、#130）
- **来源 PR**：PR `#125`（`4c357a6e8`）
- **位置**：
  - `internal/db/filter_matrix_test.go:144`
  - `internal/db/usage_source_roots_test.go:73-96`
  - `internal/postgres/sessions.go:1235`、`internal/postgres/hosted_forward.go:30`、`internal/clickhouse/sessions.go:369`（及共享测试包 `internal/dbtest/`）
- **触发条件与复现证据**：
  - `internal/db/filter_matrix_test.go:144` 直接调用被测私有函数 `sessionSourceRootPrefix(root)` 计算期望 SQL 绑定参数，构成同义反复（镜像断言），若 `sessionSourceRootPrefix` 自身拼错分隔符测试仍会假绿通过；
  - `internal/db/usage_source_roots_test.go:73-96` 虽写有预热日志缓存注释，却未调用 `StartUsageCacheBackfill` + `WaitUsageCacheBackfill`，未覆盖触发 `H-01` 的日志化路径；
  - `CountSessionsBySourceGroups` 与 `UsageFilter.SourceRoots` 在 PostgreSQL / `HostedStore`（`pgtest`）与 ClickHouse（`chtest`）上缺少类似 `internal/dbtest/hidden_sources.go` 的跨后端契约测试。
- **修复方案**：
  - 在 `filter_matrix_test.go:144` 改为断言手写字面量期望路径字符串（包含 `M-06` 新增的 `#` 虚拟路径前缀参数）；
  - 在 `TestUsageSourceRootsFiltering` 真正运行 `StartUsageCacheBackfill` + `WaitUsageCacheBackfill` 并覆盖非空 `GitBranch` + `BranchBreakdowns: true`；
  - 在 `internal/dbtest/` 新增共享的 `CountSessionsBySourceGroups` + `UsageFilter.SourceRoots` 对等断言套件，并在 SQLite、`internal/postgres/*_pgtest_test.go`（含 `HostedStore`）与 `internal/clickhouse/*_chtest_test.go` 接入（记住为 `pgtest` / `chtest` 文件手工检查 Go Context 规范，因 `make lint` 默认仅编译 `fts5` 标签）。
- **验证命令**：
  - `go test -tags fts5 ./internal/db -run 'TestFilterMatrixUsage|TestUsageSourceRootsFiltering' -count=1`
  - 若本机具备对应容器/服务环境，运行 `go test -tags "fts5 pgtest" ./internal/postgres -run 'TestSourceRoots|TestHiddenSources' -count=1` 与 `go test -tags "fts5 chtest" ./internal/clickhouse -run 'TestSourceRoots|TestHiddenSources' -count=1`（若环境未启用 PG/CH，须在交付说明中明确注明静态编译检查 `go vet -tags "fts5 pgtest" ./internal/postgres` 与 `go vet -tags "fts5 chtest" ./internal/clickhouse` 结果）。

---

## Batch B：侧栏分支隐藏目录过滤、设置页规范化路径与 OpenAPI 统一升级（Channel 1 · 第二批，串行依赖 Batch A）

### - [x] `M-01` [Batch B] [Storage / API / Frontend · Medium] 侧栏 Git 分支选择器（`GET /api/v1/branch-names` / `SearchBranchNames`）在所有存储后端泄漏隐藏会话目录（`hidden_dirs`）中的分支名（PR #129、#130）
- **来源 PR**：PR `#105`（`92fea637d`）
- **位置**：
  - `internal/server/huma_routes_metadata.go:219-230,241-276`（`branchNamesInput`、`humaSearchBranchNames`）
  - `internal/db/sessions.go:7538-7548,7595-7646`（`BranchQuery`、`DB.SearchBranchNames`）
  - `internal/postgres/sessions.go:1354-1396`（`Store.SearchBranchNames`）与 `internal/postgres/hosted_forward.go:42-44`（`HostedStore.SearchBranchNames`）
  - `internal/clickhouse/sessions.go:436-478`（`Store.SearchBranchNames`）
  - `frontend/src/lib/components/filters/SessionFilterControl.svelte:266-277`（`searchSessionBranches` -> `GET /api/v1/branch-names?scope=roots`）
- **触发条件与复现证据**：
  - 在设置页配置 `[agents.<id>].hidden_dirs` 隐藏某个会话目录后，打开侧边栏筛选器中的 **Branch** 选择器。
  - 与 `/api/v1/projects`（`huma_routes_metadata.go:172`）、`/api/v1/sessions/sidebar-index`（`huma_routes_sessions.go:413`）和 `/api/v1/search`（`huma_routes_search.go:95-99,120,236`）不同，`BranchQuery` 和 `SearchBranchNames` 没有任何 `HiddenSources` / `HiddenSourcesPredicate` 过滤。
  - **用户影响**：隐藏目录中的 Git 分支名按最近活跃时间排在侧边栏分支选择器顶部暴露隐藏工作内容；用户点选仅存在于隐藏目录中的分支后，侧边栏会话列表被过滤为 `0` 条会话。由于 Usage 与 Activity 页面的分支筛选仍按设计包含隐藏目录，服务端必须采用显式可选参数而非无条件全局过滤。
- **修复方案**：
  - 在 `db.BranchQuery` 新增 `HiddenSources []SessionSourceRoot`，并在 SQLite（`internal/db/sessions.go`）、PostgreSQL / `HostedStore`（`internal/postgres/sessions.go`）与 ClickHouse（`internal/clickhouse/sessions.go`）的 `SearchBranchNames` 中统一接入 `HiddenSourcesPredicate`（同时扩展 `internal/dbtest/hidden_sources.go` 覆盖 `SearchBranchNames`）。
  - 在 `GET /api/v1/branch-names`（`branchNamesInput`）新增可选布尔查询参数 `apply_hidden_dirs`（默认 `false`，保持 Usage / Activity 行为不变）；当 `in.ApplyHiddenDirs` 为 `true` 时传入 `s.hiddenSessionSources()`。
  - 与同批次 `L-01` 合并执行一次 OpenAPI 升级（`server.APIVersion` 从 `90` 升至 `91`，更新 `cmd/agentsview/testdata/api_versions/` 并运行 `cd frontend && npm run generate:api`），随后在 `SessionFilterControl.svelte` 的侧边栏分支搜索调用中传入 `apply_hidden_dirs: true`（注意仅在侧栏会话筛选上下文开启，不影响 Usage / Activity 的分支选择器）。
- **验证命令**：
  - `go test -tags fts5 ./internal/db ./internal/server -run 'TestHiddenSources|TestSearchBranchNames|TestBranchNames' -count=1`
  - `API_VERSION_BASE=<fork-remote>/main make test-api-version`（当远端名为 `origin` 时可直接运行 `make test-api-version`）
  - `cd frontend && npm run check && npx vitest run src/lib/components/filters`

### - [x] `L-01` [Batch B] [Config / API / Frontend · Low] `AgentDirSettings` 对 Windows `~/` 路径、末尾斜杠路径及符号链接扫描目录丢失行内隐藏按钮，并在“其他已同步目录”重复列出（PR #129、#130）
- **来源 PR**：PR `#105`（`92fea637d`）
- **位置**：
  - `frontend/src/lib/components/settings/AgentDirSettings.svelte:88-103,344,363-364,473-482`（`scanRoot`、`otherDirs`、行内 `hideControl` 门控与底部兜底列表）
  - `internal/server/huma_routes_settings.go:90-145`（`sessionProviderResponse`、`humaGetSettings`）
  - `internal/config/config.go:2819-2830,2855-2886,3716-3724`
- **触发条件与复现证据**：
  - 在设置页 Agent Directories 中配置以下任一形式的自定义 `scan_dirs`：
    1. Windows 上的 `~/...` 路径（输入框占位文案与服务端校验明确引导用户输入 `~/`，服务端 `provider.scan_dirs` 保留原始正斜杠 `"~/..."`，而 `provider.dirs` 存为 `C:\profiles\work\...` 反斜杠绝对路径，前端 `root.endsWith(dir.slice(1))` 恒不匹配）；
    2. 任意平台带末尾斜杠的路径（如 `~/sessions/` 或 `/profiles/work/sessions/`）或指向符号链接的目录（`provider.scan_dirs` 保留原始拼写，而 `provider.dirs` 存为 `pathutil.ResolveAbsolute` 经 `EvalSymlinks` 解析后的规范路径）。
  - **用户影响**：`scanRoot(provider, dir)` 返回 `null`，导致该编辑行丢失眼睛隐藏切换按钮与已隐藏视觉状态，同时 `otherDirs(provider)` 在卡片底部“Other synced directories”下把同一目录的解析后路径再重复渲染一遍。
- **修复方案**：
  - 在 `GET /api/v1/settings` 的 `sessionProviderResponse` 中为每个 `scan_dirs` 条目返回服务端采用同一套 `ResolveAbsolute` / runtime 规范化逻辑解析出的对应根路径列表（例如与 `scan_dirs` 一一对齐的 `resolved_scan_dirs` 或映射字段），使 `AgentDirSettings.svelte` 直接使用服务端返回的规范根路径关联 `dirs` / `hidden_dirs` 并从 `otherDirs` 去重，不再依赖前端字符串后缀猜测。
  - 与同批次 `M-01` 共用同一次 `server.APIVersion` 递增（`90 -> 91`）和 `cd frontend && npm run generate:api` 重生成。
- **验证命令**：
  - `go test -tags fts5 ./internal/config ./internal/server -run 'TestHiddenDirs|TestSettings|TestScanDirs' -count=1`
  - `cd frontend && npm run check && npx vitest run src/lib/components/settings`

---

## Batch C：解析器谱系、多跳 Raw Capture、Codex 分叉回放与回滚对账（Channel 2）

### - [x] `M-02` [Batch C] [Parser · Medium] Claude `derived-from` `via:"fork"`（`recordedForkParent`）在 `opts.siblingLineage == false`（HTTP 上传与 S3 物化转录）或记录越过头部嗅探窗口且无 `launcherSessionID` 时被忽略（PR #131、#132）
- **来源 PR**：PR `#105`（`92fea637d`）
- **位置**：
  - `internal/parser/claude.go:162-168,600-608,658-671`（`claudeResolveSiblingLineage` 调用门控、`recordedForkParent` 提取、`replayParentID` 分支选择）
  - `internal/parser/claude_provider.go:281-285,349-353`（S3 `MaterializedFileSource` 与 `ParseUploadedTranscript` 均传 `siblingLineage: false, recordedLineage: true`）
  - 嗅探窗口参考：`internal/parser/claude_lineage.go:108,142`（256 行 / 首条链记录头部嗅探上限）
- **触发条件与复现证据**：
  - 隔离 `internal/parser` 单测复现证明：当通过 `ParseUploadedTranscript` 或 `MaterializedFileSource` 解析携带 `{"type":"derived-from","v":1,"sessions":[{"id":"<parent>","via":"fork"}]}` 的 Claude 分叉会话，或本地转录中 `derived-from` 落在前 256 行头部嗅探窗口之后且 `launcherSessionID == ""` 时：
    1. `claude.go:162` 仅在 `opts.siblingLineage` 为 `true` 时运行 `claudeResolveSiblingLineage`（内部含 `claudeResolveRecordedForkLineage`），导致 `lineage == nil`；
    2. `claude.go:604-606` 虽然从全文提取出了 `recordedForkParent`，但 `claude.go:658-664` 计算 `replayParentID` 时只检查 `lineage != nil` 与 `forkedFromSID != ""`，仅在 `launcherSessionID != ""`（第 669 行）时才读取 `recordedForkParent`。
  - **用户影响**：若文件不含逐行 `forkedFrom`，HTTP 上传、S3 同步及晚写 `derived-from` 的本地 Claude `/fork` 会话丢失 `ParentSessionID` 与 `RelationshipType = "fork"`；若是“分叉再分叉”（fork-of-a-fork），`ParentSessionID` 会错误挂到旧的 `forkedFrom` 祖父会话而非 `derived-from` 指定的直接父会话（违背 `derived-from` 高优先级规则）。
- **修复方案**：
  - 在 `internal/parser/claude.go:658-664` 的 `replayParentID` `switch` 中，将 `case recordedForkParent != "" && recordedForkParent != sessionID: replayParentID = recordedForkParent` 置于 `forkedFromSID` 之前；同时在 `opts.recordedLineage` 为 `true`（即便 `opts.siblingLineage` 为 `false` 且存在可读路径时）允许基于已解析的 `recordedForkParent` 建立录制分叉谱系与重放前缀裁剪。
  - 与 Batch C 其余条目统一执行**单次 unscoped `dataVersion` 升级（`263 -> 264`）**：更新 `internal/db/db.go:889`（严禁将 `264` 写入 `dataVersionScopes`），并在 `internal/parser/testdata/data-version-output-digests/` 更新/新增唯一 `264-<digest>.json` 摘要记录。
- **验证命令**：
  - `go test -tags fts5 ./internal/parser ./internal/db -run 'TestClaude|TestParsedOutputMatchesDataVersion|TestDataVersion' -count=1`

### - [x] `M-03` [Batch C] [Parser / Raw Capture · Medium] Antigravity CLI 托管原始采集（`planRawCapture`）遗漏多跳 `/fork` / `/branch` / `/btw` 工作区继承所需的中间祖先 `.db` 文件（PR #131、#132）
- **来源 PR**：PR `#105`（`92fea637d`）
- **位置**：
  - `internal/parser/antigravity_cli_raw_capture.go:80-121`（`planRawCapture`）
  - `internal/parser/antigravity_cli_fork.go:188-241`（`resolveAntigravityCLIForkWorkspace`、`maxAntigravityForkHops`）
  - `internal/parser/antigravity_cli.go:420-434`
- **触发条件与复现证据**：
  - 执行托管原始同步（`agentsview raw sync`）采集 2 跳及以上的 Antigravity CLI 分叉链（`A -> B -> C`），其中中间分叉/分支会话 `B` 在 `history.jsonl`、`cache/last_conversations.json` 与 `conversation_summaries.db` 中没有直接工作区记录。
  - `planRawCapture` 为 `C` 生成采集清单时未纳入 `conversations/B.db`（及更上层祖先 `.db`），导致托管端派生解析执行 `resolveAntigravityCLIForkWorkspace` 时在缺失的 `B.db` 处提前中断。
  - **用户影响**：托管端派生的 `C` 会话丢失工作区（退化为空或 `unknown`），或被基于修改时间邻近度的 `inferAntigravityProjectFromHistoryFallback` 误归属到错误项目，破坏本地解析与托管原始派生的一致性。
- **修复方案**：
  - 在 `internal/parser/antigravity_cli_raw_capture.go` 的 `planRawCapture` 中，沿父对话链最多向上遍历 `maxAntigravityForkHops` 跳，将存在且位于 `root` 边界内、未超出 `maxEntries` 配额的祖先 `conversations/<parentID>.db` 一并加入采集清单（与 Claude / Codex 谱系采集包含兄弟/父转录文件的策略对齐）。
- **验证命令**：
  - `go test -tags fts5 ./internal/parser ./internal/rawderive -run 'TestAntigravityCLI' -count=1`

### - [x] `M-04` [Batch C] [Parser / Service · Medium] Codex 分叉上下文回放与 `history_base` 拼接硬编码 `AgentCodex` / `"codex:"`，且在 EOF 漏调 `flushPendingAgentResultsContext`（PR #131、#132）
- **来源 PR**：PR `#105`（`92fea637d`）
- **位置**：
  - `internal/service/codex_fork_context.go:12,22-25,67-90,122-130`（`codexSessionIDPrefix`、`forkContextLink`、`codexRolloutSession`、`codexForkReplayMessages`）
  - `internal/parser/codex_fork_replay.go:181-195,283-289`（`CodexForkReplayMessages`）
  - 关联上下文（**只读参考，勿在 Batch C 修改以免与 Batch A 冲突**）：`internal/service/direct.go:834-860`、`internal/parser/codex.go:2792`
- **触发条件与复现证据**：
  1. 对复用 Codex rollout 格式的同族 agent（`traex`、`augure-code`、`open-interpreter`，均通过 `parser.IsCodexFormatAgent` 解析）的分叉会话或 `history_base` 续页请求 `include_fork_context=true` 时，`codex_fork_context.go` 硬编码 `session.Agent != string(parser.AgentCodex)` 与 `"codex:"` ID 前缀，直接跳过回放裁剪与 `history_base` 查找。
  2. 对 `codex` 分叉请求 `include_fork_context=true` 且其复制的父前缀末尾含未配对的 `<subagent_notification>`（常规解析在 `codex.go:2792` EOF 时通过 `flushPendingAgentResultsContext` 刷出）时，`codex_fork_replay.go` 在 `sink.Finalize()` 前漏调 `b.flushPendingAgentResultsContext(ctx)`，导致回放消息序列与父会话消息序列失配，`truncateForkContextToReplay` 回退为不裁剪。
  - **用户影响**：父会话在分叉点之后产生的新消息无法在分叉边界前被正确裁掉；同格式兄弟 agent 的 `history_base` 撤销分页无法拼接。
- **修复方案**：
  - 在 `internal/service/codex_fork_context.go` 中改用 `parser.IsCodexFormatAgent(parser.AgentType(session.Agent))` 判定，按对应 agent 定义动态取 `IDPrefix` 替代硬编码 `"codex:"`，并将 `parser.AgentType(session.Agent)` 传入回放解析函数；**不要修改 `internal/service/direct.go`**，新增测试放在 `internal/service/codex_fork_context_test.go`。
  - 在 `internal/parser/codex_fork_replay.go` 接收目标 `parser.AgentType`（或保持兼容包装），并在 `sink.Finalize()` 前调用 `b.flushPendingAgentResultsContext(ctx)`。
- **验证命令**：
  - `go test -tags fts5 ./internal/parser ./internal/service -run 'TestCodexFork' -count=1`

### - [x] `L-02` [Batch C] [Parser / Sync · Low] Codex 分叉 `rolledBackOrigins` 将自身刚发出的隐藏仅用量行也标为已回滚，导致后续 `reconcileCodexFork` 丢弃其 `retainedEvents` 与已证实的 `TokenUsage` 回退（PR #131、#132）
- **来源 PR**：PR `#105`（`92fea637d`）
- **位置**：
  - `internal/parser/codex.go:423-435,506-537`（`rolledBackLines` 分支、`processRolledBack`）
  - `internal/sync/codex_fork.go:241-243,352-367,566-573,624-631`（`reconcileCodexFork`、`codexForkRolledBack`）
- **触发条件与复现证据**：
  - 当 Codex 分叉 rollout 回滚了一轮已经消耗 token 的对话时，`codex.go:428-433` 先把 `b.rolledBackOrigins[b.sourceOrigin()] = ts` 记录下来，紧接着第 434 行 `b.processRolledBack` 在完全相同的 `origin` 与 `ts` 上发出一条隐藏的 usage-only 消息行。
  - 在后续增量同步运行 `reconcileCodexFork` 时，`codexForkRolledBack(info, old.Origin, m)` 命中该 `origin` 与时间戳，把这条本属于子分叉自身的隐藏用量归档行误判为 `inheritedPrior[i] = true`，从而丢弃绑定在其 `MessageOrdinal` 上的 `retainedEvents`，并在父 rollout 消失且遇无 ID 轮次时跳过已证实的 `TokenUsage` 回退。
- **修复方案**：
  - 让 `processRolledBack` 返回 `bool`（表示本次是否发出了隐藏 usage-only 消息行），仅在**未发出**隐藏用量行且 `b.forkGate.lineagePositive` 为真时才将该 `sourceOrigin()` 记入 `b.rolledBackOrigins`。
  - 与同批次 `M-02` 共用 `Batch C` 的单次 `dataVersion` 升级（`263 -> 264`）。
- **验证命令**：
  - `go test -tags fts5 ./internal/parser ./internal/sync -run 'TestCodexRollback|TestCodexFork' -count=1`

---

## Batch D：前端裸深链过滤状态机与 Markdown 扫描器（Channel 3）

### - [x] `H-02` [Batch D] [Frontend · High] 开启跨页联动日期（`yokedDates`）或保留日期意图时打开裸 `/sessions/<id>` 深链，永久将 `localStorage["session-filters"]` 覆写为空白非日期筛选（PR #135、#136）
- **来源 PR**：PR `#124`（`0d219c498`，回归引入提交 `cc8273277`）
- **位置**：
  - `frontend/src/App.svelte:384-414,484-488,506-511,526-533,562-570`（`applySessionDateState`、`enteringBareSessionDeepLink`、`clearRootFilterProvenance`、`sessionEntryDateParams` 调用点）
  - `frontend/src/lib/stores/sessions.svelte.ts:349-364,404-413`（`applyPanelDateFilters`、`persistFiltersIfAllowed`）
  - `frontend/src/App.test.ts:2117-2164`
- **触发条件与复现证据**：
  - 用户在 `localStorage["session-filters"]` 中保存了非日期会话筛选（如 `project`、`agent`、`machine`、`branch`、`labels`、`pr`、`hideUnknownProject`、`includeOneShot`），同时开启了跨页联动日期（`localStorage["yoked-dates"]`），随后打开任意裸会话深链 `/sessions/<id>`（或 `/sessions/<id>?msg=2`）。
  - 链路与 Vitest 实测复现：
    1. `enteringBareSessionDeepLink` 调用 `sessions.resetFiltersForRoot({ preserveActiveSession: true })`，把 `sessions.filters` 清零并置 `filterPersistenceHeld = true`；
    2. `App.svelte:562-570`（`cc8273277` 移除了 `&& !enteringBareSessionDeepLink`）随即执行 `sessionEntryDateParams` -> `applyPanelDateFilters`；
    3. `applyPanelDateFilters` 在已清零的 `this.filters` 上写入联动日期边界并立即调用 `persistFiltersIfAllowed()`；此时因日期非空导致 `hasDefaultSessionFilters()` 变为 `false`，`filterPersistenceHeld` 被翻转为 `false` 并调用 `saveFilters(...)`；
    4. 实测预置 `{ version: 2, project: "saved-project", agent: "codex" }` 后按该路径执行，`localStorage["session-filters"]` 被立即覆写为仅含 `dateFrom`/`dateTo` 的对象，`restoreSavedFilters()` 返回 `project: ""`、`agent: ""`。（`App.test.ts:2136` 虽写入了 `saved`，但漏掉了相邻用例第 1995/2065 行的 `expect(localStorage.getItem("session-filters")).toBe(saved)` 断言。）
  - **用户影响**：凡开启联动日期的用户点击一次裸 `/sessions/<id>` 链接即永久丢失全部已保存的会话筛选偏好；此外若目标会话不在联动日期范围内，其父/兄弟会话树也会在侧边栏被日期条件筛掉。
- **修复方案**：
  - 对裸 `/sessions/<id>` 深链保持完整的无过滤语义（或在仅因深链入口注入跨页日期时保持 `filterPersistenceHeld` 与 `rootResetPending` 不被解除，绝不在用户主动修改筛选条件前改写 `localStorage["session-filters"]` 或向裸深链 URL 注入过滤查询参数而抹除根无过滤来源标记；注意审视联动日期是否根本不应过滤裸深链侧栏树，确保深链目标会话的上下文家族始终可见，并在切走去其他带日期页面时仍保留 `yokedDates` 自身存储不被清空）。
  - 在 `frontend/src/App.test.ts:2117-2164` 补齐 `expect(localStorage.getItem("session-filters")).toBe(saved)` 及目标会话位于联动日期区间外时侧栏家族不被隐藏的回归断言。
- **验证命令**：
  - `cd frontend && npm run check && npx vitest run src/App.test.ts src/lib/stores/sessions.test.ts`

### - [x] `M-05` [Batch D] [Frontend · Medium] 浏览器后退（`popstate`）返回初始裸 `/sessions/<id>` 深链时将已保存或当前筛选恢复到裸 URL 上，破坏无过滤状态与 URL 一致性（PR #135、#136）
- **来源 PR**：PR `#124`（`0d219c498`）
- **位置**：
  - `frontend/src/App.svelte:478,484-488,498-500,512-515,555-561,767-786`
- **触发条件与复现证据**：
  - 在 `localStorage` 存有会话筛选条件（`yokedDates` 关闭）时打开裸 `/sessions/<id>` 深链，然后执行以下任一导航再按浏览器后退（`popstate`）回到 `/sessions/<id>`：
    1. 点击顶栏切到其他路由（如 `/usage`、`/activity`、`/settings`）后按后退：此时 `isInitialRoute` 为 `false`，`enteringBareSessionDeepLink` 不成立，而 `enteringUnfilteredSessionDetail` 命中并主动调用 `sessions.restoreSavedFilters()`；
    2. 在会话页新增一次 push 历史的筛选（如点击标签或关闭详情后改筛选）再按后退回到裸 `/sessions/<id>`：因 `hasFilterParams(effectiveParams)` 为 `false`，`initFromParams` 被跳过，旧筛选原样滞留在 `sessions.filters` 中。
  - **用户影响**：地址栏显示无任何查询参数的裸 `/sessions/<id>`，但侧边栏实际处于已过滤状态，导致目标会话的父/兄弟树被隐藏且 URL 与内存筛选状态失步。
- **修复方案**：
  - 在浏览器 `history.state` 中记录裸会话深链的无过滤来源标记（或对 `popstate` 回到无过滤查询参数的裸 `/sessions/<id>` 历史条目采取与初始裸深链对称的 `resetFiltersForRoot({ preserveActiveSession: true })` 处理，而非走 `enteringUnfilteredSessionDetail -> restoreSavedFilters()`），同时继续保护 `localStorage["session-filters"]` 不被覆盖。
- **验证命令**：
  - `cd frontend && npm run check && npx vitest run src/App.test.ts`

### - [x] `M-09` [Batch D] [Frontend / Markdown · Medium] `nextScannerToken` 步入未闭合/被拒绝的多波浪号串（`~~` / `~~~`）内部，导致未知 XML 块预格式化扫描与 Marked 分词失步（PR #135、#136）
- **来源 PR**：PR `#126`（`85e4866d2` / `99a7f0cae`，`feat(markdown): make single-tilde strikethrough opt-in`）
- **位置**：
  - `frontend/src/lib/utils/markdown.ts:539-551`（`nextScannerToken`）
  - `frontend/src/lib/utils/markdown.ts:571-581`（`scanMarkdownTokens`）
  - `frontend/src/lib/utils/markdown.ts:753-776`（`findUnknownXmlCandidate`）
- **触发条件与复现证据**：
  - 开启 `renderUnknownXmlBlocksAsPreformatted: true` 时，Marked 的行内分词器将连续 `~+` 视为不可分割的原子分隔符串：在默认模式与单波浪号开启模式下，`<policy>\nTarget: ~~~100\n# heading\n</policy>\n200~~` 与 `Target: ~~~100\n<policy>\nbody\n</policy>\n200~~` 均产出 **0 个 `<del>`**；在单波浪号开启模式下，`<policy>\nTarget: ~~100\n# heading\n</policy>\nRange: 200~300` 与 `Target: ~~100\n<policy>\nbody\n</policy>\nRange: 200~300` 同样产出 **0 个 `<del>`**。
  - 但 `nextScannerToken` 在波浪号串首偏移处被 `tokenizer.del` 拒绝时返回 `undefined`，使 `scanMarkdownTokens` / `findUnknownXmlCandidate` 仅执行 `offset += 1` / `cursor += 1` 步入同一段 `~+` 的后缀（`~~100` 或 `~100`），进而跨越 `<policy>` / `</policy>` 误匹配出 `{ kind: "protected" }` 删除线区间。Vitest 实测上述 4 组输入均导致 `querySelector("pre.unknown-xml-block") === null`，XML 块退化为普通段落并泄漏内部 `# heading` 等 Markdown 标题格式。
- **修复方案**：
  - 在 `frontend/src/lib/utils/markdown.ts:539-551` 的 `nextScannerToken` 中，当 `src[offset] === "~"` 未能产出 `protected` 删除线 token 时，一口气扫过整段连续 `~+` 并返回 `{ kind: "ignored", start: offset, end: tildeEnd }`（与同文件第 461–466 行反引号串的 `ignored` 处理保持一致；转义 `\~~` / `\~~~` 已由第 486 行的 2 字符 `escape` 分支先行消费，不受影响）。
- **验证命令**：
  - `cd frontend && npm run check && npx vitest run src/lib/utils/markdown.test.ts`

---

## Batch E：Fork CI 与 Rolling Release Workflow 重试加固（Channel 4）

### - [x] `L-03` [Batch E] [CI Workflows · Low] `fork-cjk-fts.yml` 与 `rolling-release.yml` 遗漏下载重试包装及 Windows MinGW `release: false` 预装回退（PR #137、#138）
- **来源 PR**：PR `#105`（`92fea637d`）
- **位置**：
  - `.github/workflows/fork-cjk-fts.yml:45-64,77`
  - `.github/workflows/rolling-release.yml:189,301,315-322`
  - 对照基准：`Makefile:110-120`、`.github/workflows/fork-checks.yml:19-20,304-312`、`.github/workflows/ci.yml:383`
- **触发条件与复现证据**：
  1. `fork-cjk-fts.yml` 在 PR `#105` 移植 `make sqlite-vec-header`（内部执行 `$(DOWNLOAD_RETRY) go mod download github.com/mattn/go-sqlite3`）时未设置 `DOWNLOAD_RETRY: kit-retry 3 5`，且运行 `go tool gotestsum` 前未用 `kit-retry` 预拉取模块缓存（`make lint-workflow-retries` 仅扫描 YAML `run:` 块中的直接 shell 命令，未展开 `Makefile` 配方，因此漏检）。当触及 `go.mod`/`go.sum` 的 PR 未命中缓存且 `proxy.golang.org` 抖动时会直接失败。
  2. `rolling-release.yml` 在升级 `msys2/setup-msys2` 至 `v2.33.0` 时漏掉了 `ci.yml` 与 `fork-checks.yml` 同步引入的 `release: false`（不优先复用 GitHub 托管 Windows runner 预装的 MSYS2，遇 GitHub Releases 瞬时故障即双双失败），且 `build-linux` / `build-windows` 执行 `make pricing-snapshot` 时未配置 `DOWNLOAD_RETRY: kit-retry 3 5` 与 `GOPROXY: "https://proxy.golang.org|direct"`。
- **修复方案**：
  - 在 `.github/workflows/fork-cjk-fts.yml` 配置 `DOWNLOAD_RETRY: kit-retry 3 5`（确保 `PATH` 包含 `.github/scripts` 中的 `kit-retry`），并对 `gotestsum` 模块拉取补充 `kit-retry` 重试。
  - 在 `.github/workflows/rolling-release.yml` 为 `GOPROXY` 设置 `"https://proxy.golang.org|direct"`、在需要下载模块的构建 job 中接入 `kit-retry` 与 `DOWNLOAD_RETRY: kit-retry 3 5`，并在第 319 行 `Setup MinGW (retry on transient failure)` 补齐 `release: false`。
  - 修改后必须运行 `make lint-workflow-retries`（如本机装有 `actionlint` 亦一并校验这两个 fork workflow 文件）。
- **验证命令**：
  - `make lint-workflow-retries`
  - `go test -tags fts5 ./internal/workflowretry/... -count=1`

---

## 各 PR 已核查无回归区域（避免后续重复审阅）

- **PR `#105` 数据版本、解析器与三后端存储**：
  - `ForkRebuildDataVersion = 257`、`dataVersion = 263`，`257..263` 均保持 unscoped（不注册进 `dataVersionScopes`），完整守护 `agentsview switch` 回退整库重解析不变量；`CopySessionMetadataFrom` 正确迁移 `session_folders`、`session_folder_members`、`session_end_marks`、`session_continuations`、`rewound_inputs` 与 `fork_point_uuid`（含 `_codex_page_metadata` 分页 ID 重映射及 `usage`-only 清理策略）。
  - Claude 活分支选择、`/compact` `logicalParentUuid` 衔接、截断重写保护与 `usagefacts.OutputTotal` 去重正常；Codex `.jsonl.zst` 回滚重扫与 `checkpointUnsafe` 正常；Gemini 逐请求 token 求和正常；Antigravity 多源优先级（`sidecar -> transcript_full.jsonl -> transcript.jsonl -> .db`）与双通道 watcher 节流正常。
  - SQLite / PostgreSQL / `HostedStore` / ClickHouse 全部分词/前缀/语义搜索快路径均已正确套用 `HiddenSources`、`IncludeTrashed` 与 `ExcludeSubagents`；副本列、推送指纹、`SchemaVersion = 17`、`GetInputOutline` 与 `ErrForkContextCompactBoundary` 校验通过。
- **PR `#105` 前端、实时总线与多语言**：
  - fork 配色与排版变量（`FORK_COLORS`、`#009e73`、默认 `full` 阅读宽度、无原生 `<select>` 回归）、顶栏布局、趋势（Trends）标签页保留及摩擦日志（Friction Log）网页入口移除均符合 `docs/fork/merge-preferences.md`。
  - 命令面板（upstream 模态布局 + fork `Include subagents` / `Include trashed` 开关 + `apply_hidden_dirs: true`）、SharedWorker + BroadcastChannel 实时事件总线、隐藏标签页暂停追平、重载不闪空、阅读位置保持以及 8 套 `frontend/messages/*.json`（各 2,695 个 key 与占位参数 100% 对齐 `en.json`）均核查通过。
- **PR `#125` 前缀边界、缓存键与前端目录筛选状态**：
  - `sourceRootsMatchExpr` 采用字节精确前缀函数（`substr` / `left` / `startsWith`）而非 `LIKE`/`GLOB`，对 `_`、`%`、`\` 及相邻前缀（如 `~/.claude` 与 `~/.claude-work`、`/profiles/acc1` 与 `/profiles/acc10`）绝不串匹配。
  - `RequiresSessionScope()` 正确排除无会话路径的 Cursor 账户级用量；`UsageSlot`、ClickHouse `usageRowMemoKeyFor` / `deferSessions` 与三后端 `GetPlanUsageSessionCounts` 均已纳入 `SourceRoots`；6 个 Usage HTTP 端点参数校验、Orval 重复参数展开、`UsageStore` 派生范围刷新及 8 语言新增键完全对齐。
- **PR `#126` 分词边界、8 路/4 路缓存隔离与设置持久化**：
  - `doubleTildeStrikethroughBoundary()` 在默认模式下阻断单波浪号删除线并消除了未闭合单波浪号的二次方扫描退化，同时完整保留 `~~text~~`、`~~520~620~~`、反引号代码、围栏代码块、中日韩全角标点邻接与原始 HTML 文本回退。
  - 全部 8 路 Markdown 渲染缓存与 4 路会话内搜索块缓存完全隔离；全量 UI `renderMarkdown` 调用点、`selectionToMarkdown` 复制序列化、`agentsview-single-tilde-strikethrough` 设置持久化与 8 语言翻译均核查无误。

---

## 已排除的误报与 `ce9c5560a` 前存量项（非本轮回归，请勿重复上报）

- **`ToolCallGroup.svelte:101` 调用 `collectSearchBlocks(message)` 未传 `singleTildeStrikethrough`（PR `#126` 核查排除误报）**：
  - 该处紧接 `.filter((block) => block.kind === "thinking")`；`thinking` 块在 `frontend/src/lib/search/block-text.ts:127-130` 直接读取原始 `segment.content`，与 Markdown 删除线选项无关；且 `messageBlocks[0..3]`（`block-text.ts:39-44`）将 4 种渲染模式分存为独立的 `WeakMap`，模式 `0` 不会污染其他模式的缓存结果。
- **Web 前端未根据 `api_version` 对 `source_dir` 做门控（PR `#125` 核查排除误报）**：
  - 按仓库架构约定（`.roborev.toml` 规则 23），内嵌 Web 前端始终与同构建版本的服务端配对运行，前端不检查 `api_version`；跨版本兼容门控仅由 Go `servicehttp` / CLI / MCP 客户端负责（已由 `M-08` 覆盖）。
- **`ce9c5560a` 之前即存在、PR `#105..#126` 零改动的存量行为（经 `git diff ce9c5560a..92fea637d` 核实未触碰，不纳入本轮回归清单）**：
  1. `internal/postgres/session_end_marks.go:53-60,163-205`：`SessionEndMarksEditable` 的备库 / `OR` 权限判定及写入路径未调用 `mapPGWriteError` 映射 `db.ErrReadOnly`（PR `#105..#126` 改动 `0` 行）。
  2. `internal/parser/qoder.go:258-277`：`retagQoderResult` 覆写同文件 Qoder 子代理分叉 `results[1:]` 的 `RelationshipType` / `ParentSessionID`（PR `#105..#126` 改动 `0` 行）。
  3. `internal/service/direct.go:678-731`：`messagesWithForkContext` 未对分叉上下文消息应用 `f.Roles` 过滤且未填充 `FirstOrdinal` / `LastOrdinal`（属 `ce9c5560a` 前既有行为）。
