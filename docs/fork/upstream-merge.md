# 合并 upstream 的流程

本 fork（`origin`）在 upstream（`kenn-io/agentsview`）之外加了自己的功能，例如
Claude 活分支选择、Codex rollback、会话关系树、input outline、rolling build 和
自更新。本文说明如何把 upstream 的更新合进来，同时保留这些功能。

## 基本做法

- 用 `git merge`，不用 rebase。`origin/main` 已经公开推送，每次构建都会打
  `build-*` tag 并发布 rolling release，rebase 会改写这些历史。
- 每次合并只产生一个合并提交。它的 message 集中记录 fork 的每个功能是保留、重做
  还是丢弃，以及原因。
- 先在单独的合并分支上完成合并和验证，再把 `main` fast-forward 到合并分支并推送。
  推送 `main` 会立即发布 rolling release。推送合并分支不会自动构建；想先测试
  二进制，就运行 `gh workflow run rolling-release.yml --ref <合并分支>`。它只
  生成一个 `build-*` 快照，不更新 `latest`；fast-forward 后，`main` 的构建会复用
  这个快照。fork 的检查（Fork Checks 和 Fork CJK FTS）只在 PR 上运行，推送
  `main` 不运行它们；想在发布前跑一遍检查，先推送合并分支并开 PR，检查通过后再
  fast-forward。见下文[CI workflow 的 runner](#ci-workflow-的-runner)。

## 步骤

1. 同步 fork：

   ```sh
   git checkout main
   git pull --ff-only origin main
   git fetch upstream
   ```

1. 查看 upstream 新增了什么：

   ```sh
   git log --no-merges --reverse --format='%h %ad %s' --date=short main..upstream/main
   ```

1. 建备份分支和合并分支，日期用当天：

   ```sh
   git branch backup/main-pre-merge-YYYYMMDD main
   git checkout -b merge/upstream-YYYYMMDD main
   git merge --no-ff --no-commit upstream/main
   ```

1. 按下文的规则解决冲突。

1. 按下文的清单验证。

1. 提交合并提交，推送合并分支，把 `main` fast-forward 过去并推送：

   ```sh
   git push -u origin merge/upstream-YYYYMMDD
   git checkout main
   git merge --ff-only merge/upstream-YYYYMMDD
   git push origin main
   ```

## 解决冲突的规则

先按[合并 upstream 时的取舍](merge-preferences.md)决定。那里记录了维护者对界面、
会话关系和后端冲突的取舍，以及每次合并的逐项决定；本文没覆盖、那里也没有的新情况
再问维护者。

### fork 功能和 upstream 重写撞在一起

把 fork 自上次合并以来的提交逐个归类：

- **保留**：在 upstream 新代码上重新实现，而不是保留旧代码。
- **丢弃**：upstream 已经有同等或更好的实现。
- **合并时附带的工作**：例如接口改名、生成代码、CI 修复。

在合并提交 message 里分这三类写清楚。

### upstream 测试编码了相反的语义

例如 upstream 在 rewind 后保留较早的分支，而 fork 跟随最后写入的活分支（和
Claude Code 显示一致）。这类测试改成 fork 的语义，并在测试里注释原因。

### 生成文件

`openapi.yaml`、`internal/apiclient/client.gen.go` 和
`frontend/src/lib/api/generated/**` 不手工合并：

1. 先解决手写的源文件，例如 `internal/server/huma_routes_*.go`、
   `internal/service/service.go`、`internal/servicehttp/http.go`。
1. 生成器要编译 `cmd/agentsview`，而它依赖 `client.gen.go`。先把
   `client.gen.go` 的冲突取两边并集，让它能编译。
1. 重新生成：

   ```sh
   bun run --cwd frontend generate:api
   ```

1. `bun run --cwd frontend check` 会再生成一次，结果有变化就失败，可用来确认生成
   文件已是最新。

### `dataVersion`（`internal/db/db.go`）

数据库或 session 记录的版本低于当前版本，就重新解析。upstream 用
`dataVersionScopes`（`internal/db/data_version_scope.go`）给版本声明影响范围：
声明了 scope 的版本只就地重新解析列出的 provider，没声明的版本做一次不删数据的
整库重建。

合并时按下面的规则取值：

1. 取 upstream 的最大版本和 fork 当前版本中较大的那个加一（2026-12-01 的合并取
   198，2026-12-23 的合并取 257），不给这个版本声明 scope。fork 的解析规则（例如
   Claude 活分支、谱系识别、Codex 回滚）会改变 fork 会话的身份和关系，upstream 的
   scope 覆盖不到，所以升级时整库重新解析。把 `ForkRebuildDataVersion`
   （`internal/db/data_version_scope_fork.go`）改成同一个值。
1. upstream 声明的 scope 全部保留，包括 fork 自己用过的版本号。fork 以前的版本由
   新版本取代：2026-12-23 的合并后，198–205 在代码里只表示 upstream 的含义，fork
   当时的规则由 257 覆盖，`db.go` 的版本注释里有摘要。
1. `TestParsedOutputMatchesDataVersion`（`internal/parser`）要求当前版本有一份
   解析结果摘要记录，并且同一个版本只能有一条 bump 记录。两边都用过的版本，
   `internal/parser/testdata/data-version-output-digests/` 里只留 upstream 的
   记录，删掉 fork 的，再给新版本加一个 `<版本>-<摘要>.json`；测试失败信息会给出
   版本、摘要和各 provider 的摘要。
1. 合并之外，fork 自己改变了解析结果而 upstream 没有升版本时，也在当前值上加一，
   并照上一步补记录（例如 199–205）。这些版本同样不声明 scope：
   `agentsview switch` 切回旧 build 时把归档标成目标版本减一，靠目标版本没有
   scope 来让旧 build 整库重新解析，否则其他 provider 会留着新 build 写的结果。

fork 和 upstream 会用同一个版本号表示不同的内容，而 upstream 有几处一次性步骤按旧
版本号判断要不要执行（例如 Codex 分页的 ID 映射），fork 的旧归档可能被误判成"已经
做过"。`internal/db/data_version_fork_origin.go` 处理这件事：

| 归档的版本 | 谁写的                                                        | 重建时怎么读                                                                                                                                           |
| ---------- | ------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| 127–136    | 第一次 2026-12 合并之前的 fork build，内容相当于 upstream 126 | 打开归档时，如果只有 fork 的表（`session_folders`、`session_end_marks`）、没有 upstream 后加的表，就记一个标记，之后按 126 读，upstream 的步骤全部执行 |
| 198–205    | 两次合并之间的 fork build，内容相当于 upstream 197            | 按原值读。upstream 197 之前的步骤它们都执行过，之后按版本号判断的步骤都从 205 之后开始                                                                 |

检查标记的范围是 127 到 `ForkRebuildDataVersion` 减一，跟着这个常量走，不用另外
改。下次合并时要看的是：

- upstream 新增的、按旧版本号判断的步骤，以及把已有步骤的版本号改掉的提交。门槛
  落在 fork 用过的区间（127–136、198–205，以及 257 到 fork 合并前的当前版本）里的
  步骤，会被 fork 写的归档跳过，要像 127–136 那样换算。upstream 从 257 开始还会
  继续用后面的号，所以 257 及之后的每个 fork 版本都要这样检查一遍。
- `dataVersionScopes` 里 upstream 新增的条目不能和 fork 没有 scope 的版本合到同一
  个号上：新的 fork 版本永远取最大值加一，并且不出现在 `dataVersionScopes` 里。
- upstream 测试"就地升级"时假设起点之后的每个版本都声明了 scope。这类测试在 fork
  里先调用 `db.DeclareForkRebuildScopedForTest`（`internal/sync` 里是
  `scopeForkRebuildForTest`），不改断言。

### 接口新增方法

fork 给共享接口加的方法（例如 `db.Store.GetInputOutline`）要在 upstream 新增的
实现上补齐。编译失败会指出缺哪个，例如 `postgres.HostedStore`。

### `AGENTS.md`

upstream 在 #3603 把 `AGENTS.md` 改成短的入口，细节搬进各个指南（写作规则在
`docs/README.md`，测试规则在 `docs/agents/testing.md`，CI 规则在
`docs/agents/build.md`）。fork 跟随这个结构，只在里面保留自己加的规则：

- "Where to Read Next" 表里 "Merging upstream into this fork" 一行，它指向本文和
  [合并 upstream 时的取舍](merge-preferences.md)。
- "Build and Checks" 一节里关于 CI 的一段：upstream 的 CI workflow 在 fork 里停用，
  fork 的检查在 `fork-checks.yml` 和 `fork-cjk-fts.yml` 里，链接到下文的 CI 一节。
- "Git and Pull Requests" 一节里的这些规则：
  - 每个需要新分支的改动都在 `.worktrees/` 下自己的 worktree 里做。
  - 提交 message 里不加 `Co-authored-by:`、`Model used:` 这类署名行，它们只用于发给
    upstream 的 PR。
  - 每次 push 后监控它触发的全部 workflow 运行。
  - 功能分支改好后自动推送、开 PR，检查通过后合并。
  - fork 用 merge commit 合并 PR，upstream 用 squash merge。

upstream 同一节里有几条相反的规则：不要监控 GitHub Actions、不要 push、不要合并
PR、每个提交都写 `Co-authored-by:`。合并时不要把它们加回来。

### CI workflow 的 runner

fork 不跑 upstream 的 CI，只在 GitHub 托管 runner 上跑自己的一套精简检查。这是
维护者 2026-12-01 的决定，见[合并 upstream 时的取舍](merge-preferences.md#ci)。

#### upstream 的 workflow

下面这些 upstream workflow 在 GitHub 仓库设置里手动停用（`disabled_manually`），
并一直保持停用。它们的文件和 upstream 完全一致，fork 不改：

- `ci.yml` 和调用它的 `ci-pr.yml`
- `cjk-fts.yml`
- `ci-macos-main.yml`
- `desktop-artifacts.yml`、`desktop-artifacts-pr.yml` 和 `desktop-macos-main.yml`
- `fuzz.yml`
- `msys2-update-check.yml`

用 `gh workflow list --repo <owner>/<repo> --all` 查看各 workflow 的状态，不要
重新启用它们。`ci.yml` 的 `changes` 和 `ci-pr.yml` 的 `CI gate` 用只有 upstream
才有的 Namespace profile，在 fork 里会一直排队，直到 GitHub 取消；其余 job 大多
和 fork 自己的检查重复。upstream 自己的规则（合并队列、哪些检查只在 `main` 上跑）
见 [Build and Dependency Rules](../agents/build.md#merge-queue-checks)，它们不适用
于 fork。

下面三个 upstream workflow 保持启用，fork 在它们的 job 上加了
`if: github.repository == 'kenn-io/agentsview'`，所以在 fork 里显示为跳过：

| workflow                  | 跳过的原因                                                                                                                            |
| ------------------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| `sibling-pins.yml`        | 它检查 kenn-io 仓库之间互相固定的 PR 构建，fork 不用；它的 runner 也是 Namespace profile                                              |
| `workflow-validation.yml` | 它检查 `actions.lock` 覆盖每个 workflow 的 action；fork 自己的 workflow 在文件里用 SHA 固定 action，不在 lockfile 里                  |
| `release-commands.yml`    | 它拿 README 和安装脚本里的命令对照 kenn-io 的最新 release，而 fork 的 README 写的是 rolling build 和 `agentsview switch` 等 fork 命令 |

#### fork 自己的 workflow

| workflow                           | 何时运行                                           | 检查什么                                                                             |
| ---------------------------------- | -------------------------------------------------- | ------------------------------------------------------------------------------------ |
| `fork-checks.yml`（Fork Checks）   | PR（只改 Markdown 的除外），或手动运行             | lint、Go 测试、脚本测试、前端检查和生产构建、Chromium E2E                            |
| `fork-cjk-fts.yml`（Fork CJK FTS） | 改了 `cjk-fts.yml` 路径过滤范围内文件的 PR，或手动 | 装上 CJK FTS sidecar 后跑 `internal/db`、`internal/service` 和 `internal/mcp` 的测试 |
| `rolling-release.yml`              | 推送 `main`，或手动运行                            | 见上文"基本做法"                                                                     |

Fork Checks 的命令照搬 `ci.yml`：

| job                                              | 运行的命令                                                                                                                                                                                                           |
| ------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Lint                                             | `make nilaway-golangci-build` 用 fastgcl 构建 `./custom-gcl`，再依次跑 `make lint-workflow-retries lint-config-check lint-sql lint-golangci-ci`、`make nilaway` 和 `make lint-huma`；前两组合起来等于 `make lint-ci` |
| Shell scripts                                    | `ci.yml` 的 "Docs and scripts" job 跑的脚本测试，加上 `install_rolling_test.sh`、`rolling_sidecar_test.sh` 和 `desktop/scripts/test-prepare-sidecar.sh`                                                              |
| Rolling installer (Windows)                      | `scripts/install_rolling_test.ps1`                                                                                                                                                                                   |
| Go Test (Linux, CLI, database, sync, and server) | `testpool` 用多个进程一起跑 `./cmd/agentsview`、`./internal/db`、`./internal/sync` 和 `./internal/server`                                                                                                            |
| Go Test (Linux, Other packages)                  | 其余的包，然后是 `make test-evalingest` 和模拟器（`./cmd/perfsim`，比较耗时，放在最后单独跑）                                                                                                                        |
| Go Test (Windows, Server and raw archive)        | `testpool` 跑 `./internal/server`、`remotesync`、`rawarchive`、`rawwatch`、`archivesource` 和 `artifact`                                                                                                             |
| Go Test (Windows, Other packages)                | 其余的包；CLI、模拟器、`capture`、`db`、`parser` 和 `sync` 只在 Linux 上跑                                                                                                                                           |
| Frontend                                         | 检查 `bun.lock` 里没有间接的 Git 依赖，然后 `bun install --frozen-lockfile`、`bun run check:vp`、`bun run check`、`bun run check:kit-ui`、`node --run test` 和 `bun run build`                                       |
| E2E (chromium, shard …/2)                        | 预先构建 `testfixture` 和 `agentsview`，通过 Microsoft 镜像里的 Playwright browser server 分 2 个 shard 跑 `node --run e2e -- --project=chromium`                                                                    |

几条贯穿全部 job 的约定：

- 依赖安装和前端构建用 Bun 1.4.5，Vitest 和 Playwright 在 Node.js 26.12.1 上跑，和
  upstream 固定的版本一致。Go 版本取自 `go.mod`。
- Go 测试构建都加 `-tags fts5` 和 `-DSQLITE_NO_SYNC`。
- 和 upstream 一样，Go 测试按运行编号打乱顺序（`GOFLAGS` 里的 `-shuffle`），失败的
  测试不自动重跑。要在本机重现，把日志里的 `-shuffle` 值传给 `go test`。
- upstream 用一个 Linux job 跑全部 Go 测试，fork 分成两个来缩短等待：Fork Checks 不在
  `main` 上运行，没有 upstream 那份从 `main` 存下来的编译缓存，每次都要多花时间编译。
- 每条下载命令都用 `kit-retry` 包住。

`ci.yml` 里下面这些检查 fork 不跑：race detector、macOS、Windows 上的 lint 和上表没
列的包、PostgreSQL、CockroachDB 和 ClickHouse 集成测试、WebKit E2E、x86-64-v2 启动
检查、桌面单元测试、文档站检查和页面首屏（first-paint）检查。需要其中某项时，把
`ci.yml` 里对应的步骤加进 `fork-checks.yml`。

fork 的 workflow 在文件里用完整 SHA 固定每个 action，版本写在注释里，提交取
`actions.lock` 里 upstream 用的同一个。它们用 `./.github/actions/...` 引用本仓库
的 action，不用 upstream 配合 lockfile 的 `$/` 写法。改了 workflow 后，在本机
运行 `make lint-workflow-retries`。它检查 `.github` 下所有 workflow 的下载命令
（例如 `bun install`、`go mod download` 和 `docker pull`）都用 `kit-retry` 包住，
Fork Checks 的 lint job 也跑它。再用 `actionlint` 检查 fork 的 workflow；本机的
`actionlint`（v1.7）不认识 upstream workflow 里的 `$/` 写法和 `cache-mode`，这类
报错可以忽略。

#### 只改 Markdown 的 PR

`fork-checks.yml` 的 `pull_request` 触发条件有路径过滤：PR 只改了构建和测试用不到
的 Markdown 时，不运行 Fork Checks。下面这些 Markdown 仍然触发它：

- `testdata/` 下的 Markdown，它们是解析器的测试输入。
- `plugins/` 下的 Markdown，它们随插件发布。
- `docs/` 顶层的指南（`README.md`、`changelog.md` 和 `contributing.md` 除外）。
  `docs/embed.go` 把它们嵌进二进制供 MCP 文档搜索，测试也会读。
- `docs/internal/session-format-sources.md`，解析器测试会读它。

`fork-cjk-fts.yml` 用 `cjk-fts.yml` 的路径过滤，只在 PR 改了 `internal/`、`docs/`
顶层的 Go 文件和指南、`Makefile`、`go.mod`、`go.sum` 或 sidecar 构建脚本时运行。
`rolling-release.yml` 对推送也有类似的路径过滤：只改了二进制不嵌入的 Markdown 的
推送不触发构建。

GitHub 按整个 PR 相对分叉点的改动来判断，所以 PR 里只要有代码改动，后面追加的纯
文档提交照样触发检查。`Sibling pins on main` 没有路径过滤，只改文档的 PR 也会
启动它，但它的 job 在 fork 里跳过。被路径过滤跳过的检查会一直显示 Pending：如果
以后给 `main` 开分支保护并把这些检查设为必需，只改文档的 PR 将无法合并。

#### 改动很多的 PR

GitHub 只拿 PR 改动的前 300 个文件匹配路径过滤，改动文件更多的 PR（例如合并
upstream 的 PR）可能不启动 Fork Checks 或 Fork CJK FTS。推送后用
`gh run list --branch <分支> --commit "$(git rev-parse HEAD)"` 确认两者都运行了；
没有运行的，在 PR 分支上手动运行：

```sh
gh workflow run fork-checks.yml --repo <owner>/<repo> --ref <分支>
gh workflow run fork-cjk-fts.yml --repo <owner>/<repo> --ref <分支>
```

手动运行用分支上的 workflow 文件。`TestAPIVersionContract` 这时拿分支最新提交的
第一个父提交作对比基准，而不是 `main`。

#### 合并新的 upstream 时

1. upstream 的 workflow 文件直接取 upstream 的版本，不做改动，它们在仓库设置里保持
   停用。upstream 删掉的 workflow 跟着删掉。上文跳过的三个 workflow 例外：取
   upstream 的版本后，加回 job 上的 `if`。
1. upstream 新增的 workflow 推到 `main` 后会以启用状态出现在
   `gh workflow list --all` 里。fork 用不到的，请维护者在仓库设置里停用，或者像
   上面三个一样在 job 上加 `if` 跳过。
1. 对照 upstream `ci.yml` 和 `cjk-fts.yml` 的变化更新 `fork-checks.yml` 和
   `fork-cjk-fts.yml`：命令、构建 tag、Go、Bun 和 Node 版本、环境变量（例如
   `API_VERSION_BASE`）、测试分组、超时和路径过滤。upstream 升级 action 时，按
   `actions.lock` 里的新提交更新 fork workflow 里的 SHA 和版本注释。
   `rolling-release.yml` 也用同一套 SHA 和 Bun 版本。
1. fork 自己的脚本和测试（`scripts/install-rolling*`、`scripts/rolling-sidecar.sh`、
   `build_script_test.go` 等）跟着 upstream 的构建改动走。例如 upstream 改用 Bun 后，
   在仓库里搜一遍 `npm` 和 `npx`，确认没有漏掉的调用。
1. `.github/workflows/actions.lock` 随 upstream 更新，fork 不重新生成。
1. 合并 PR 推送后，确认 Fork Checks 和 Fork CJK FTS 都运行了，见上文"改动很多的
   PR"。

### kit-ui 升级

kit-ui 的函数和常量也会改变 fork 界面的样子，不只是 CSS。升级后逐项核对：

- token 数格式用 fork 自己的 `formatTokenCount`（`frontend/src/lib/utils/format.ts`，
  例如 `343.1k`），不要从 kit-ui 导入。
- 消息颜色的默认值在 `frontend/src/lib/utils/messageColors.ts` 的 `FORK_COLORS` 里，
  和 `app.css` 的变量保持一致，不跟随 kit-ui 的 `brand.json`。
- 用合并前后的两个程序打开同一份测试归档（`cmd/testfixture` 生成），固定浏览器
  时钟，按浅色和深色逐页截图比较像素。会话详情应该一致，状态栏的版本号除外。

### 多语言文件

`frontend/messages/*.json` 的 key 集合必须和 `en.json` 完全一致，包括 upstream
新增的语言。

## 验证清单

1. Go 格式和静态检查：

   ```sh
   go fmt ./...
   go vet -tags fts5 ./...
   ```

1. Go 测试，至少覆盖 parser、db、sync、service、server、servicehttp、postgres、
   clickhouse、update 和 `cmd/agentsview`。

1. 本机有些测试依赖较新的 git 或系统环境，会失败。在干净的 upstream worktree 上跑
   同一组测试，对比失败的测试名，确认合并没有新增失败：

   ```sh
   git worktree add --detach .worktrees/upstream-baseline upstream/main
   ```

   不要把它建在 `/tmp` 下：有些解析器测试的 fixture 用 `/tmp` 下不存在的路径作
   cwd，查找 git 仓库时会找到 `/tmp` 里的这个 worktree，两边都会失败。逐包串行运行
   （`-p 1`，大包用 `-timeout 90m`），并设置 `umask 022`：整体并行跑时负载过高会
   超时，umask 0002 会让 `internal/capture` 的目录安全检查失败。

   只在合并分支上失败的测试，通常是没有文本冲突的语义冲突，要逐个查清。例如
   2026-10-09 的合并中，upstream 的 Claude 增量 re-parse（#1972）和 fork 的 chunk
   合并规则互相影响，只有两个 sync 测试暴露了它。

1. 前端：

   ```sh
   cd frontend
   bun install --frozen-lockfile
   bun run i18n:compile
   bun run check
   node --run test
   ```

   单独重跑超时失败的测试文件。单独能通过的，一般是并行负载下的超时。

## 本机环境注意事项

- **没有 `bun`**：前端依赖安装、构建和 `make frontend` 都需要 Bun 1.4.5。Vitest 和
  Playwright 用 Node.js 跑，但依赖也要先用 Bun 装好；仓库里不再有
  `package-lock.json`，不要用 `npm install` 代替。
- **sqlite3.h 找不到**：先运行 `make sqlite-vec-header`，再设置
  `CGO_CFLAGS="-O2 -g -I$PWD/.sqlite-include"`。
- **glibc 2.34 之前的头文件没有 `SYS_close_range`**：例如 Ubuntu 20.04，会让
  `internal/rawderive` 编译失败。只在本机的 `CGO_CFLAGS` 里加
  `-DSYS_close_range=436`（amd64 和 arm64 的调用号都是 436），不要改源码。rolling
  release 使用的 `manylinux_2_28` 镜像已经定义了它。
- **`compile: version "go1.x" does not match go tool version`**：环境变量 `GOROOT`
  （例如 mise 设置的）指向比 `go.mod` 要求更旧的 Go。运行 `make` 前 `unset GOROOT`，
  或先把版本管理器里的 Go 升到 `go.mod` 要求的版本。
- **`bun.lock` 里出现镜像地址**：`bun install` 会把本机配置的 npm 镜像地址写进
  `bun.lock`，提交前把这些 URL 改回空字符串。
- **硬盘慢，本机测试跑不动**：把 `GOCACHE` 和 `TMPDIR` 放到 `/dev/shm` 并定期清理
  旧缓存。全量测试推送分支后交给 GitHub 上的 Fork Checks，大约 12 分钟。
- **Go 模块或前端依赖下载失败**：在配置了代理的用户 shell 里运行下载命令。
- **`vp fmt` 极慢或卡住**：oxfmt 默认按 CPU 核数起线程，在受限沙箱里可能卡住。改用
  `bunx vp fmt --threads 4 <dir>`。

## 合并记录

| 日期       | 合并提交   | upstream 范围                                       | 提交数 |
| ---------- | ---------- | --------------------------------------------------- | ------ |
| 2026-09-22 | `89c7d8d9` | v0.36 到 v0.44（到 `e5582c3b`）                     | 591    |
| 2026-10-09 | `7cca11d3` | v0.44.0 之后的 main（到 `413277eb`）                | 169    |
| 2026-12-01 | `ecbc290f` | v0.45 到 v0.49.1 之后的 main（到 `9536813f`）       | 1041   |
| 2026-12-23 | `8919eef3` | v0.49.1 之后到 v0.53.0 之后的 main（到 `76a440a8`） | 607    |
