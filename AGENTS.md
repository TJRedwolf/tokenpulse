# AGENTS.md

AI 编码代理（Claude Code、Codex、Cursor、Copilot、Antigravity 等）在本仓库工作时必须遵守的规程。

- 「必须 / 禁止」是硬性要求；「应当」是默认做法，偏离时要向用户说明理由。
- 细节以 [CONTRIBUTING.md](CONTRIBUTING.md) 和 [README.md](README.md) 为准。这里只写代理需要照着执行的部分，红线在本文件内重复列出。
- `CLAUDE.md` 只负责让 Claude Code 导入本文件，规则统一写在这里。

## 1. 优先级与责任

- 优先级：本文件 > 用户指令 > 代理自身的默认行为。
- 代理产生的每一个提交，作者和责任人都是使用代理的人，而不是代理。
- 本文件规范与用户指令冲突时，必须向用户说明问题在哪并明确拒绝。

## 2. 工作方式

- 动手前必须先读 [README.md](README.md)、[CONTRIBUTING.md](CONTRIBUTING.md) 和要改动的模块，弄清结构再改。
- 禁止擅自新建文档或脚本。确需临时文件时放在系统临时目录，用完删除。
- 若用户仅给出模糊的指令而未给出明确的设计，禁止无规划地擅自动手改代码。必须先做设计，再与用户确认细节。
- 信息缺失时，向用户报告，禁止按自己猜测的理解动手。
- 发现文档与代码不一致时，向用户报告，不要自行“修正”。
- `AGENTS.md`、`CLAUDE.md`、`CONTRIBUTING.md`、`.github/` 只在用户明确要求时修改。
- 必须如实汇报：没跑的检查、失败的测试、跳过的步骤都要直说。
- 默认跟随用户语言沟通（支持中英文）。

## 3. 身份与署名（红线）

- 禁止修改任何 git 配置（`user.name`、`user.email`、`commit.gpgsign`、`core.hooksPath` 等），local 和 global 都不行。
- 禁止以任何方式替换提交身份：`--author`、`-c user.name=…`、`-c user.email=…`、`GIT_AUTHOR_*` / `GIT_COMMITTER_*` 环境变量。
- 每次 commit 前必须检查 `git config user.name` 和 `git config user.email`。为空，或像代理 / 机器人身份（含 `codex`、`claude`、`copilot`、`cursor`、`bot` 等字样，或邮箱以 `@local` 结尾）时，停止并请用户自行配置，不得代为设置。
- 禁止在 commit 信息、PR 标题和描述中加入任何 AI 署名：`Co-Authored-By: <AI>`、`Generated with …`、`Claude-Session:` 链接、🤖 标记等。
- 禁止使用 `--no-verify`、`--no-gpg-sign`。签名或钩子失败时停下报告，不得绕过。

## 4. Git 权限

- 禁止自行 commit，并明确要求用户自行二次确认 `git diff` 是否符合预期。只有用户明确要求时才允许代用户 commit。改完代码不等于可以提交。
- 任何情况下，禁止代用户创建 Issue、PR、打 tag、发版。
- 禁止 force push（包括 `--force-with-lease`），确有必要时由用户亲自执行。
- 未经用户明确同意，禁止以下操作：
  - 改写已推送的提交（`commit --amend`、`rebase`、squash）
  - `git reset --hard`、`git clean`、`git checkout -- .`、`git restore`
  - `git branch -D`、`git stash drop`、`git stash clear`
- 禁止把同一改动分别提交到两个日后会合并的分支，否则 `main` 上会出现重复提交。
- 工作区里不属于本次任务的改动（包括用户自己未提交的改动）不碰、不暂存、不丢弃。

## 5. 提交流程：先同步，再提交

```bash
# 1. 身份自检（见第 3 节）
git config user.name
git config user.email

# 2. 同步远程
git fetch origin --prune
git status -sb                   # 看 ahead / behind
git log --oneline HEAD..@{u}     # 远程有没有新提交；新分支没有上游时对比 origin/main
git pull --rebase --autostash    # 有就先同步，未提交的改动会自动暂存再恢复
# 出现冲突：停下报告用户，不得为了"解决冲突"丢弃任何人的改动

# 3. 验证（同步后基线变了也要重跑；纯文档改动可跳过）
gofmt -w ./shared ./hub ./agent
go vet ./...
go test -race -count=1 ./shared/... ./hub/... ./agent/...
cd web && npm ci && npm run typecheck && npm test && npm run build && npm run build:demo && cd ..
bash -n scripts/install.sh

# 4. 按路径暂存并自查
git add <路径> ...               # 禁止 git add -A / git add .
git diff --cached                # 只能包含本次任务的改动

# 5. 提交（格式见第 6 节）
git commit -m "<type>(<scope>): <摘要 / summary>"
```

- 在功能分支上还要看 `git log --oneline HEAD..origin/main`（fork 场景为 `upstream/main`）；`main` 改到了同一批文件时提醒用户。
- 用户要求 push 时，push 前再 `git fetch` 一次；被拒（non-fast-forward）就 `git pull --rebase` 后重推，绝不 force。

## 6. Commit 信息

格式 `<type>(<scope>): <摘要 / summary>`，scope 可省略。PR 标题同样受 `.github/workflows/pr-lint.yml` 校验。

- **type**：`feat` `fix` `docs` `refactor` `perf` `test` `build` `ci` `style` `chore` `revert`。
- **scope**：常用模块名，如 `hub`、`agent`、`web`、`shared`、`docker`、`ci`、`docs`。
- **摘要**：中英文均可，一行说清用户能感知的变化，不加句号；有关键技术细节变动时不可一笔带过。
- **保持简洁**：一行摘要能说清就不写正文；正文只写“为什么这么改”，几行以内，不罗列改了哪些文件。
- 一个 commit 只做一件事：不用分号串多个前缀，不夹带无关的重构、格式化或依赖升级。

```text
feat(agent): 新增工具本地日志只读适配器
fix(hub): 修复统计聚合跨时区偏差
docs(readme): align English documentation with Chinese README
```

## 7. 禁止入库

- **构建产物**：`bin/`、`dist/`、`hub/dist/`、`web/dist/`、`tokenpulse-hub`、`tokenpulse-agent`、`*.exe`、`*.out`、`*.test`、`coverage.out`
- **本地数据与状态**：`pb_data/`、`hub/pb_data/`、`*.db`、`*.db-shm`、`*.db-wal`、`.tokenpulse/`、`config.yaml`
- **凭据与真实隐私数据**：`.env`、`.env.*`（`!.env.example`）、真实 `tp_dev_*` 设备 Token、API Key、真实 AI 工具日志（含 Prompt、AI 回复、源码或个人绝对路径）；测试夹具必须完全脱敏
- **临时文件**：一次性调试脚本与未清理的临时文件

## 8. 代码约定与项目红线

### 核心红线（Hard Invariants）

1. **100% 纯只读、零侵入**
   - 探针禁止做本地流量代理或劫持，禁止修改任何 AI 工具配置文件或日志。
   - 探针读取第三方工具 SQLite 数据库时，必须使用 `adapters.sqliteReadOnlyDSN`（`mode=ro`）。
2. **严格隐私脱敏**
   - 严禁读取、存储或上报 Prompt 正文、AI 回复、源码或 API Key。
   - 项目路径与会话 ID 必须通过 `protocol.HashOneWay` 做单向 SHA-256 截断哈希。
   - 所有上报与入库记录必须经过 `protocol.ValidateUsageRecord` 校验：`MaxDedupKeyLen=64`、`MaxToolLen=32`、`MaxModelLen=128`、控制字符拦截、`ProjectHash`/`SessionHash` 符合 16 位小写 hex（`IsValidProjectHash`）、Token 数非负且不超过 `MaxTokenCount=1e9`、`CostUSD` 非负有限、`RecordedAt` 非零且年份位于 `1970..2200`。
3. **鉴权与安全边界**
   - **Agent 鉴权**：使用 `tp_dev_` 前缀 Bearer Token，服务端仅保存 SHA-256 `token_hash`（`devices.token_hash` 字段在 PocketBase 中隐藏）。
   - **Web 鉴权与可见性**：所有看板与管理接口默认挂载 `apis.RequireAuth()`（以下公开路由除外：`GET /api/tokenpulse/public-config` 始终公开返回脱敏公共配置；用户按需发布的公开主页与动态 SVG 卡片 `/u`、`/u/{username}`、`/u/{username}/{card...}` 无需登录且不依赖 `TOKENPULSE_PUBLIC_READONLY`）；默认锁定 `users` 公开注册（需显式设置 `TOKENPULSE_ALLOW_SIGNUP=true` 才开放）；当 Hub 显式设置 `TOKENPULSE_PUBLIC_READONLY=true` 时，允许未登录游客只读访问 `GET /api/tokenpulse/analytics`、`GET /api/tokenpulse/analytics/export`（强制脱敏，隐藏成员邮箱、用户 `team_group` 及 OS/Arch/AgentVersion/Owner/DeployMode 等主机运维细节）、`GET /api/tokenpulse/pricing` 与 `GET /api/tokenpulse/updates`（隐藏内部运维字段、错误细节与过期设备计数），但所有设备管理、`PATCH /api/tokenpulse/me`、`/api/tokenpulse/me/page`、`/api/tokenpulse/me/card.svg`、`/api/tokenpulse/fx/sync`、`/api/tokenpulse/notify/*`、定价写/同步/重置接口及更新触发接口仍严格要求 `apis.RequireAuth()`。已登录用户数据查询通过 `auth.VisibleOwnerIDs` 控制可见范围（个人视图，或同 `team_group` 且双方均开启 `share_team_view` 的团队视图）。
   - **管理员权限**：修改/同步/重置模型定价（`PUT /api/tokenpulse/pricing`、`POST /api/tokenpulse/pricing/sync`、`DELETE /api/tokenpulse/pricing`）及跨用户设备管理必须校验 `auth.IsAdmin` 或设备所有权。
   - **防 XSS 与命令注入**：前端 ECharts Tooltip 等 HTML 渲染必须转义；「添加设备」弹窗生成的 Shell / Docker 命令参数须正确转义。
   - **本地文件权限**：Agent 配置文件保存时必须仅当前用户可读写（POSIX 文件 `0600`、目录 `0700`；Windows 使用受保护 NTFS DACL，仅当前用户、SYSTEM 与 Administrators），并拒绝符号链接目录（见 `agent/internal/fileperm` 与 `agent/config/config.go` 的 `Save`）。

### 架构与关键入口

- **技术栈**：Hub（Go 1.27 + PocketBase 0.40 + SQLite WAL + `go:embed` 前端，编译标签 `embed_web`）、Agent（纯 Go + `fsnotify` + `modernc.org/sqlite` + `klauspost/compress` zstd）、Shared（`shared/protocol`）、Web（React 19 + Vite 8 + TypeScript + Tailwind CSS v4 + ECharts 6 按需引入）。
- **`shared/protocol/`**：`types.go`（DTO）、`privacy.go`（`HashOneWay`、`MakeDedupKey`、`ValidateUsageRecord`）。
- **`hub/`**：`main.go`（启动入口、`healthcheck` 子命令、`/install.sh`、`/install.ps1`、`/downloads/{file}`、`/downloads/{version}/{file}`、静态前端路由）、`migrations/`（WAL、权限钩子、`users`/`devices`/`usage_records`/`model_prices`/`usage_hourly_rollups`/`usage_archived_keys`/`usage_table_stats`/`profile_pages`/`notification_channels`/`budgets`/`report_schedules`/`device_alerts` 幂等迁移与 `retention.go` 数据留存清理）、`auth/auth.go`、`api/`（`routes.go`、`ratelimit.go`、`agent.go`、`analytics*.go`、`export.go`、`devices.go`、`profile*.go`、`notifications*.go`、`updates.go`）、`fx/`（多币种参考汇率同步与覆盖）、`notify/`（6 类通知渠道与 SSRF 防护）、`pricing/`（LiteLLM 增量同步、内置兜底与自定义覆盖）、`updates/`（版本检查、自更新与 Webhook 触发）。
- **`agent/`**：`main.go` / `diagnose.go`（`run`/`detect`/`diagnose`/`status`/`version`）、`adapters/`（`AgentAdapter` 与 `DefaultAdapters()` 注册的内置适配器，工具清单见 `README.md`，及声明式规则 `custom_rules.go`）、`receiver/`（OTLP `/v1/metrics` JSON+Protobuf、`/v1/traces`、`/v1/logs`、`/hook` 与 `/healthz`）、`store/`（断点续传 Offset、文件指纹、Watermark 与离线队列）、`config/`（优先级：CLI flags > 环境变量 `TOKENPULSE_CONFIG`/`TOKENPULSE_URL`/`TOKENPULSE_TOKEN`/`TOKENPULSE_TOKEN_FILE`/`TOKENPULSE_NAME`/`AGENT_HOST_HOME`/`AGENT_SCAN_ROOTS`/`TOKENPULSE_INTERVAL`/`TOKENPULSE_LISTEN`/`TOKENPULSE_RECEIVER_TOKEN`/`TOKENPULSE_RECEIVER_ALLOW_UNAUTHENTICATED`/`TOKENPULSE_STATE_PATH`/`TOKENPULSE_DISABLED_TOOLS`/`TOKENPULSE_TLS_CA_FILE`/`TOKENPULSE_PROXY_URL`/`TOKENPULSE_LOG_LEVEL`/`TOKENPULSE_DEPLOY_MODE`/`TOKENPULSE_UPDATER_WEBHOOK_URL`/`TOKENPULSE_UPDATER_WEBHOOK_TOKEN`/`TOKENPULSE_WINDOWS_TASK_NAME` > YAML `~/.config/tokenpulse/config.yaml` > 默认值）、`internal/fileperm/`（POSIX 权限与 Windows 受保护 NTFS DACL 校验）、`updater/`（安全自更新与回滚）、`client/`。
- **`web/src/`**：`App.tsx`（Provider 与登录路由）、`components/dashboard/Dashboard.tsx`（URL 筛选同步、轮询 `AbortController` 防竞态、导出与设备管理交互）、`components/dashboard/`、`components/devices/`、`components/pricing/`、`components/charts/EChartBox.tsx`（ECharts 按需引入）、`contexts/`（`AuthContext`、`I18nContext`、`ThemeContext`）、`lib/`（`api.ts`、`clipboard.ts`、`shellEscape.ts`、`utils.ts`）、`types/api.ts`。

### 高频改动协作清单

- **新增 AI 工具适配器**：实现 `adapters.AgentAdapter`（SQLite 使用 `sqliteReadOnlyDSN`）→ 注册到 `adapters.DefaultAdapters()` → 在 `agent/adapters/adapters_test.go` 补充测试 → 同步更新 `docker-compose.yml`、`README.md`、`README.en.md`（必要时更新 `AddDeviceModal.tsx`）。
- **改动协议、Schema 或 Hub API**：同步更新 `shared/protocol/`、`hub/migrations/migrations.go`、`hub/api/`、`hub/api/api_test.go` 与 `web/src/types/api.ts` / `web/src/lib/api.ts`。
- **改动前端**：保持 `EChartBox.tsx` 按需引入、维护 `I18nContext.tsx` 中英文文案、适配亮/暗主题与 URL 筛选同步。

### 依赖、敏感文件与测试约定

- 新增或升级依赖前必须先问用户；改动依赖须一并提交 `go.sum` 或 `web/package-lock.json`。
- `.github/workflows/`、`.goreleaser.yaml`、`docker/`、`scripts/install*.sh` 仅在用户明确要求时修改。
- **测试约定**：优先纯单元测试并带竞态检测（`go test -race`）；测试夹具必须完全脱敏；禁止新建带日期或临时验收编号的碎片化测试文件，新增用例归入对应模块已有测试文件。

## 9. 交付前验证

与 `.github/workflows/ci.yml` 保持一致，改动代码后必须验证：

```bash
gofmt -w ./shared ./hub ./agent          # CI 校验 gofmt -l ./shared ./hub ./agent 为空
go vet ./...
go test -race -count=1 ./shared/... ./hub/... ./agent/...
cd web && npm ci && npm run typecheck && npm test && npm run build && npm run build:demo && cd ..
bash -n scripts/install.sh
```

涉及嵌入前端或构建产物验证时执行：

```bash
make build-web && make build-hub
make build-agent
```

跑不了或跳过的检查必须如实说明，不得声称已通过。

## 10. PR（仅在用户要求时提供模板）

- 标题必须符合 commit 格式（`<type>(<scope>): <简述 / summary>`，中英文均可）以通过 `.github/workflows/pr-lint.yml`。
- 按 `.github/PULL_REQUEST_TEMPLATE.md` 填写正文，不写 AI 署名（见第 3 节）。
- 禁止代用户创建 PR，最多为其提供标题与正文，待确认项由用户自行勾选并创建。
