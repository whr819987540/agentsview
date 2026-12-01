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
  这个快照。CI（`ci-pr.yml` 调用的 `ci.yml`、`cjk-fts.yml` 和 `fork-checks.yml`）
  在 PR 上运行，`ci.yml` 在推送 `main` 后也会运行；想在发布前让 CI 跑一遍，可以
  先推送合并分支并开 PR，CI 通过后再 fast-forward。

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
   cd frontend && npm run generate:api
   ```

1. `npm run check` 会再生成一次，结果有变化就失败，可用来确认生成文件已是最新。

### `dataVersion`（`internal/db/db.go`）

数据库或 session 记录的版本低于当前版本，就重新解析。upstream 用
`dataVersionScopes`（`internal/db/data_version_scope.go`）给版本声明影响范围：
声明了 scope 的版本只就地重新解析列出的 provider，没声明的版本做一次不删数据的
整库重建。

合并时按下面的规则取值：

1. 取 upstream 的最大版本加一（2026-12 的合并取 198），不给这个版本声明
   scope。fork 的解析规则（例如 Claude 活分支、谱系识别、Codex 回滚）会改变 fork
   会话的身份和关系，upstream 的 scope 覆盖不到，所以升级时整库重新解析。
1. `TestParsedOutputMatchesDataVersion`（`internal/parser`）要求当前版本有一份
   解析结果摘要记录。在 `internal/parser/testdata/data-version-output-digests/`
   里加一个 `<版本>-<摘要>.json`；测试失败信息会给出版本、摘要和各 provider 的
   摘要。
1. 合并之外，fork 自己改变了解析结果而 upstream 没有升版本时，也在当前值上加一，
   并照第 2 步补记录。

fork 和 upstream 会用同一个版本号表示不同的内容。例如 fork 的 127–135 和
upstream 的 127–135 含义不同，fork 的 198 是"upstream 197 加 fork 规则"，而
upstream 以后也会用到 198。upstream 有几处一次性迁移按旧版本号判断要不要执行
（例如 Codex 分页的 ID 映射），fork 的旧归档会被误判成"已经做过"。
`internal/db/data_version_fork_origin.go` 处理这件事：打开归档时，如果版本在
127–197 之间，并且只有 fork 的表（`session_folders`、`session_end_marks`）、没有
upstream 后加的表，就记一个标记；之后重建时把旧版本按 126 处理，让 upstream 的
迁移全部执行。下次合并时：

- 看 upstream 新增的按版本号判断的迁移，确认这个标记仍然覆盖它们。
- 如果 upstream 也用到了 fork 用过的版本号，把检测范围的上限改到新的
  upstream 最大版本。

### 接口新增方法

fork 给共享接口加的方法（例如 `db.Store.GetInputOutline`）要在 upstream 新增的
实现上补齐。编译失败会指出缺哪个，例如 `postgres.HostedStore`。

### `AGENTS.md`

保留 fork 自己加的规则：

- 任务路由表里 "Merging upstream into this fork" 一行，它指向本文和
  [合并 upstream 时的取舍](merge-preferences.md)。
- Git and Delivery 一节中"每次 push 后监控它触发的全部 workflow 运行"的规则。
  upstream 的 Pull Requests 一节有"除非用户要求，不要监控 GitHub Actions"的两条
  规则，与它相反，合并时不要把这两条加回来。
- Git and Delivery 一节中"功能分支改好后自动推送、开 PR、检查通过后合并"的交付
  规则，以及允许推送功能分支的那句。upstream 写的是"除非用户要求，不要 push"和
  "不要合并 PR，合并由用户决定"，合并时保留 fork 的写法。
- Commit Messages 一节说明 fork 用 merge commit 合并 PR，upstream 写的是
  squash merge。
- Namespace profile 说明后面的一句：fork 里这些 job 改用托管 runner 或跳过，
  链接到下文的 CI 一节。

### CI workflow 的 runner

upstream 从 #2236（`65006001`）起所有 job 都用 GitHub 托管 runner，只有几个只跑
几秒的 job 用 Namespace profile `namespace-profile-linux-1cpu`。Namespace profile
只有 upstream 有，fork 里用它的 job 会一直排队，直到 GitHub 取消。fork 因此在
upstream 的 workflow 上做了下面这些改动，其余 job 在 fork 里照常运行，包括
`ci.yml` 的 lint、Go 测试（Linux、Windows、macOS、race 和集成测试）、前端和
Playwright E2E，以及 `cjk-fts.yml`。`ci.yml` 在 PR 和推送 `main` 时都运行。

| 位置                                                                                  | fork 里的处理                                                      | 原因                                                                                                                                                   |
| ------------------------------------------------------------------------------------- | ------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `ci.yml` 的 `changes`、`ci-pr.yml` 的 `CI gate`                                       | `runs-on` 用表达式：upstream 用 Namespace，fork 用 `ubuntu-latest` | 其他 job 按 `changes` 的路径分组决定是否运行，`CI gate` 汇总结果；upstream 的行为不变                                                                  |
| `sibling-pins.yml`                                                                    | 跳过                                                               | 它检查 kenn-io 仓库之间互相固定的 PR 构建，fork 不用                                                                                                   |
| `release-commands.yml`                                                                | 跳过                                                               | 它拿 README 和安装脚本里的命令对照 kenn-io 的最新 release，而 fork 的 README 写的是 rolling build 和 `agentsview switch` 等 fork 命令                  |
| `workflow-validation.yml`                                                             | 跳过                                                               | 它检查 `actions.lock` 覆盖每个 workflow 的 action；fork 自己的 `rolling-release.yml` 和 `fork-checks.yml` 在文件里用 SHA 固定 action，不在 lockfile 里 |
| `ci.yml` 的 `docs` job：docs check 和文档页 first-paint 两步                          | 跳过这两步，脚本测试和应用页 first-paint 照跑                      | docs check 从 `docs-assets` 和 `docs-generated-assets` 分支取截图，fork 没有这两个分支，也不发布文档站                                                 |
| `desktop-artifacts.yml`（`frontend` 和 `build`）、`desktop-macos-main.yml`（`build`） | 跳过                                                               | fork 只通过命令行安装，不发布桌面安装包；PR 上的 `desktop-artifacts-pr.yml` 调用 `desktop-artifacts.yml`，一并跳过                                     |
| `ci-macos-main.yml`                                                                   | 跳过                                                               | fork 不发布 macOS 构建                                                                                                                                 |
| `fuzz.yml`（`fuzz-budget` 和 `fuzz`）                                                 | 跳过                                                               | fuzz 的目标都是 upstream 的解析器，upstream 每周已经在跑                                                                                               |
| `msys2-update-check.yml`                                                              | 跳过                                                               | 它提示 upstream 何时更新 `ci.yml` 里的 MSYS2 固定版本，fork 合并 upstream 时会带上这些更新                                                             |
| `ci-pr.yml` 的 `pull_request` 触发条件                                                | 加路径过滤                                                         | 见下文"只改 Markdown 的 PR"                                                                                                                            |

"跳过"指在 job 或 step 上加 `if: github.repository == 'kenn-io/agentsview'`。
需要其中某个检查时，去掉对应的 `if` 即可；桌面构建已经使用托管 runner。

fork 自己的 workflow：

- `fork-checks.yml` 只跑 upstream CI 没有的检查：rolling build 安装脚本
  （`install_rolling_test.sh` 和 Windows 上的 `install_rolling_test.ps1`）、
  rolling build 的 CJK sidecar 打包（`rolling_sidecar_test.sh`），以及
  `desktop/scripts/test-prepare-sidecar.sh`。upstream 只在 fork 跳过的桌面构建里
  运行最后这个测试。前端生产构建不用单独跑：`ci.yml` 的 e2e job 已经运行
  `npm run build`。
- `rolling-release.yml` 见上文"基本做法"。

`ci.yml` 的 lint job 运行 `make lint-workflow-retries`，它检查 `.github` 下所有
workflow 的下载命令都有重试，包括 fork 自己的 workflow。所以 `rolling-release.yml`
用 `kit-retry` 包住 `npm ci`。改了 workflow 后，在本机运行
`make lint-workflow-retries`。本机的 `actionlint`（v1.7）不认识 upstream 用的
`$/` 本仓库 action 写法和 `cache-mode`，会对它们报错，这些报错可以忽略。

#### 只改 Markdown 的 PR

`ci-pr.yml` 的 `pull_request` 触发条件和 `fork-checks.yml` 加了路径过滤，这是
fork 加的：PR 只改了构建和测试用不到的 Markdown 时，不运行 CI 和 Fork Checks。
下面这些 Markdown 仍然触发 CI：

- `testdata/` 下的 Markdown，它们是解析器的测试输入。
- `plugins/` 下的 Markdown，它们随插件发布。
- `docs/` 顶层的指南（`README.md`、`changelog.md` 和 `contributing.md` 除外）。
  `docs/embed.go` 把它们嵌进二进制供 MCP 文档搜索，测试也会读。
- `docs/internal/session-format-sources.md`，解析器测试会读它。

`rolling-release.yml` 按同样的规则判断推送：只改了二进制不嵌入的 Markdown 的推送
不触发构建。

GitHub 按整个 PR 相对分叉点的改动来判断，所以 PR 里只要有代码改动，后面追加的纯
文档提交照样触发检查。`Sibling pins on main` 没有路径过滤，只改文档的 PR 也会
启动它，但它的 job 在 fork 里跳过。被路径过滤跳过的检查会一直显示 Pending：如果
以后给 `main` 开分支保护并把这些检查设为必需，只改文档的 PR 将无法合并。

#### 合并新的 upstream 时

1. 上表里的 workflow 有冲突时，取 upstream 的版本，再加回上表的 fork 改动。
1. upstream 新增用 Namespace profile 的 job 时（用
   `grep -rn namespace-profile .github` 查），按上表处理：fork 需要的 job 用
   `runs-on` 表达式，用不到的加 `if` 跳过。
1. upstream CI 开始覆盖 `fork-checks.yml` 里的某个检查时，把它从
   `fork-checks.yml` 删掉。
1. `.github/workflows/actions.lock` 随 upstream 更新，fork 不重新生成。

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
   npm ci
   npm run i18n:compile
   npm run check
   npx vp test run
   ```

   单独重跑超时失败的测试文件。单独能通过的，一般是并行负载下的超时。

## 本机环境注意事项

- **sqlite3.h 找不到**：先运行 `make sqlite-vec-header`，再设置
  `CGO_CFLAGS="-O2 -g -I$PWD/.sqlite-include"`。
- **glibc 2.34 之前的头文件没有 `SYS_close_range`**：例如 Ubuntu 20.04，会让
  `internal/rawderive` 编译失败。只在本机的 `CGO_CFLAGS` 里加
  `-DSYS_close_range=436`（amd64 和 arm64 的调用号都是 436），不要改源码。rolling
  release 使用的 `manylinux_2_28` 镜像已经定义了它。
- **Go 模块或 npm 下载失败**：在配置了代理的用户 shell 里运行下载命令。
- **`vp fmt` 极慢或卡住**：oxfmt 默认按 CPU 核数起线程，在受限沙箱里可能卡住。改用
  `npx vp fmt --threads 4 <dir>`。

## 合并记录

| 日期       | 合并提交   | upstream 范围                                 | 提交数 |
| ---------- | ---------- | --------------------------------------------- | ------ |
| 2026-09-22 | `89c7d8d9` | v0.36 到 v0.44（到 `e5582c3b`）               | 591    |
| 2026-10-09 | `7cca11d3` | v0.44.0 之后的 main（到 `413277eb`）          | 169    |
| 2026-12-01 | `ecbc290f` | v0.45 到 v0.49.1 之后的 main（到 `9536813f`） | 1041   |
