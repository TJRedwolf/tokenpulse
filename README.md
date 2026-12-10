# TokenPulse

简体中文 | [English](./README.en.md)

**TokenPulse** 是一个轻量级的自建 AI 用量监控平台（类似 Beszel 的 Hub + 探针架构），通过纯只读探针采集多台设备上的 AI 编程工具 Token 消耗，同时支持个人多设备与团队汇总视图。

> [!NOTE]
> 项目刚起步，可能存在不少问题或不完善之处，欢迎提 Issue 反馈或提交 PR 一起改进。

---

## 核心设计原则

- **100% 纯只读、零侵入**：探针不做本地流量代理或劫持，不修改任何 AI 工具配置文件。
- **严格隐私脱敏**：绝不上报 Prompt 正文、AI 回复、源码或 API Key；仅在本地解析后上报脱敏元数据（时间戳、设备 ID、工具名、模型名、各类型 Token 数、项目/会话单向 SHA-256 哈希）。
- **极简自建体验**：Hub 服务端以单一静态二进制（内嵌前端）或单容器运行；探针支持单二进制（Linux / macOS / Windows）与 Docker 只读挂载双模式部署。

---

## 核心功能

- **多维 SQL 聚合看板**：提供 KPI 指标卡、Token 与成本趋势图、工具/模型/设备分布图（支持点击图表下钻筛选）与活跃热力图，支持筛选条件 URL 同步、中英文切换及深浅主题。
- **个人/团队视图与权限控制**：支持按 `team_group` 与 `share_team_view` 共享团队汇总视图；管理员可管理全局设备与自定义模型定价，普通成员管理自有设备并只读查看定价。
- **自动定价与自定义覆盖**：Hub 定时同步 LiteLLM 模型定价清单（含内置兜底费率），并支持管理员在界面中配置自定义单价覆盖。
- **版本检查与远程自更新**：支持 Hub 与 Agent 的版本更新检测及单二进制/Webhook 触发升级。
- **一键部署引导**：Docker 镜像版 Hub 预打包了 `/install.sh`、`/install.ps1` 与 `/downloads/{file}`（单二进制部署需在工作目录放置对应 `scripts/` 与 `downloads/` 目录）；网页端「添加设备」弹窗填写设备名、分组与标签后，可直接复制带 Token 的一键安装命令或 Docker Compose 片段。

---

## 目录结构

```text
tokenpulse/
├── hub/                  # Go + PocketBase 服务端（SQLite WAL + 鉴权 + 定价同步 + 更新管理 + go:embed 前端）
│   └── updates/          # Hub/Agent 版本检查、自更新与 Webhook 触发
├── agent/                # 纯 Go 探针（零依赖单二进制）
│   ├── adapters/         # 插件化 AI 工具日志只读适配器 + 自定义 YAML/JSON 规则
│   ├── receiver/         # 可选本地被动接收器（OTLP /v1/metrics 与轻量 /hook）
│   ├── store/            # 本地断点续传 Offset 与断网缓存补传队列
│   ├── config/           # 0600 权限配置文件与 AGENT_HOST_HOME / AGENT_SCAN_ROOTS 容器路径映射
│   ├── updater/          # 探针安全自更新与失败回滚
│   └── client/           # Hub 心跳与批量幂等上报客户端
├── shared/               # Hub 与 Agent 共享的协议 DTO 与脱敏校验逻辑
├── web/                  # React + Vite + TypeScript + Tailwind CSS + ECharts 看板
├── docker/               # Dockerfile.hub & Dockerfile.agent（多阶段构建极简镜像）
├── scripts/              # install.sh & install.ps1（自动识别架构并注册系统服务）
└── .github/workflows/    # ci.yml、pr-lint.yml、security.yml 与 release.yml（多架构镜像 + GoReleaser）
```

---

## 支持的 AI 工具与扩展

内置 **26 个**纯只读本地适配器（覆盖 **27 款** AI 编程工具，均只读取脱敏后的精确 Token 元数据，绝不读取 Prompt 或回复正文）：

### 1. CLI 与终端编程助手

| 工具标识 | 默认日志 / 数据库路径 | 说明 |
|---|---|---|
| `claude-code` | `~/.claude/projects/**/*.jsonl`、Claude Desktop Cowork | 含 `cache_read` / `cache_creation` |
| `codex` | `~/.codex/sessions`、`~/.codex/archived_sessions` | 支持 `.jsonl` 与 `.jsonl.zst` |
| `gemini-cli` | `~/.gemini/tmp/**/chats/*.{json,jsonl}` | 会话 JSON / 追加式 JSONL（支持 `GEMINI_CLI_HOME`） |
| `opencode` | `~/.local/share/opencode/opencode.db` | SQLite 与历史 JSON 日志 |
| `openclaw` | `~/.openclaw/agents/*/sessions/*.jsonl` | 跳过 `.checkpoint.`，含日志成本 |
| `copilot` | `~/.copilot/session-state/*/events.jsonl`、`~/.copilot/otel/*.jsonl` | 会话用量事件与 OTel GenAI 指标（含 `COPILOT_OTEL_FILE_EXPORTER_PATH`） |
| `kimi` | `~/.kimi-code/sessions/**/wire.jsonl`、`~/.kimi/sessions/**/wire.jsonl` | 支持 `KIMI_CODE_HOME` / `KIMI_HOME` |
| `codebuddy` | `~/.codebuddy/projects/**/*.jsonl` | 兼容 `rawUsage` 与 `message.usage` |
| `workbuddy` | `~/.workbuddy/projects/**/*.jsonl` | 兼容 `providerData.rawUsage` 与 `message.usage` |
| `deepseek-harness` | `~/.dsh/sessions/**/session*.jsonl[.zstd]`、`session_projcache` | 逐次调用流（`DSH_HOME`），回退累计缓存 |
| `codefuse` | `~/.codefuse/{projects,engine/cc,engine/codex}` | 兼容原生与内嵌 CC / Codex 引擎 |
| `qoder` | `~/.{qoder,qoder-cn}/{logs/sessions,projects}` | 支持 `QODER_CONFIG_DIR`；自有模型需 `QODER_EXPOSE_TOKEN_USAGE` |
| `grok` | `~/.grok/sessions/**/updates.jsonl` | 按轮次计算增量 Token |
| `goose` | `~/.local/share/goose/sessions/sessions.db` | 跨平台 SQLite 只读增量采集 |
| `zcode` | `~/.zcode/cli/db/db.sqlite` | `model_usage` 已完成请求采集 |
| `pi` | `~/.pi/agent/sessions/**/*.jsonl` | 含非对话 `usage`/`model_usage` 与 `--fork` 去重 |
| `omp` | `~/.omp/agent/sessions/**/*.jsonl` | oh-my-pi 会话日志 |
| `craft` | `~/.craft-agent/**/*.jsonl` | 支持 `CRAFT_CONFIG_DIR` |
| `droid` | `~/.factory/sessions/**/*.settings.json`、`~/.droid/sessions` | 支持 `FACTORY_HOME_OVERRIDE` |
| `hermes` | `~/.hermes/cron/usage_audit.jsonl`、`~/.hermes/state.db` | 审计日志与状态库增量采集 |

### 2. IDE、桌面端与编辑器扩展

| 工具标识 | 默认日志 / 数据库路径 | 说明 |
|---|---|---|
| `cursor` | `Cursor/User/globalStorage/state.vscdb` | 仅读取 `cursorDiskKV` 的 `tokenCount` / `usageData`（新版 / Grok Build 实测本地计数均为 0，仅在本地写入非零计数时生效） |
| `cline` / `roo-code` | IDE `globalStorage`、`~/.cline/data/sessions` | 支持 VS Code 等扩展与 Cline CLI 3（`*.messages.json`） |
| `kilocode` | `globalStorage/kilocode.kilo-code`、`~/.local/share/kilo/kilo.db` | 同时支持 IDE 扩展与 CLI SQLite |
| `zed` | `~/.local/share/zed/threads/threads.db` | 支持 `json` 与 `zstd` 压缩会话数据 |
| `kiro` | `Kiro/.../kiro.kiroagent/dev_data/{devdata.sqlite,tokens_generated.jsonl}` | 仅采集精确 Token 记录 |
| `antigravity` | `~/.gemini/antigravity/brain`、`~/.gemini/antigravity-cli/brain` | 会话元数据采集 |
| `codebuddy` / `qoder` | `CodeBuddyExtension/Data`、`Qoder` 桌面端数据库 | 与 CLI 端自动汇总 |

### 3. 扩展与被动接收能力

- **自定义声明式规则**：支持通过 YAML/JSON 配置路径 Glob 与字段映射规则解析本地日志。
- **本地被动接收器**：可选监听 `--listen 127.0.0.1:4318`，接收标准 OTLP JSON（`/v1/metrics`）或轻量 JSON Hook（`/hook`）（同样执行脱敏与长度校验）。

> 各平台（Windows / Linux / macOS）真机实测与适配差异汇总见 [docs/ADAPTER_COMPATIBILITY.md](./docs/ADAPTER_COMPATIBILITY.md)。

---

## 快速开始

### 1. 启动 Hub 服务端（Docker Compose）

```bash
# 方式 1：同时启动 Hub 与 Watchtower（支持 Web 面板一键更新，需先设置随机令牌）
echo "TOKENPULSE_UPDATER_WEBHOOK_TOKEN=$(openssl rand -hex 32)" >> .env
docker compose pull && docker compose up -d

# 方式 2：仅启动 Hub（最小权限，后续手动更新，无需配置令牌）
docker compose pull tokenpulse-hub && docker compose up -d tokenpulse-hub
```

默认直接从 GHCR 拉取预构建多架构镜像，避免在低配 VPS 上本地编译导致 CPU 占满；如需从本地源码构建，可取消 `docker-compose.yml` 中 `build:` 的注释并执行 `docker compose up -d --build`。

默认监听 `http://localhost:8090`，数据持久化在 `pb_data` 卷中。`watchtower` 伴生服务仅在 Docker 内网通信（挂载 `/var/run/docker.sock`），无默认硬编码令牌，启用时必须在 `.env` 中配置 `TOKENPULSE_UPDATER_WEBHOOK_TOKEN`（也可通过 `TOKENPULSE_UPDATER_WEBHOOK_URL` 对接自定义更新器）。其他常用环境变量：`TOKENPULSE_PUBLIC_READONLY`（公开只读看板）、`TOKENPULSE_UPDATE_CHECK`（版本检查开关）、`TOKENPULSE_GITHUB_TOKEN`（GitHub API 版本检查令牌，提高限流配额）、`TOKENPULSE_DEPLOY_MODE`。首次访问登录面板后，在「添加设备」弹窗填写设备信息即可复制带 Token 的 **Docker Compose** 或 **一键安装命令**。

### 2. 部署探针（Agent）

**方式 A：一键脚本安装（Linux / macOS）**

```bash
curl -fsSL https://raw.githubusercontent.com/TJRedwolf/tokenpulse/main/scripts/install.sh | bash -s -- \
  --url http://your-hub:8090 \
  --token <DEVICE_TOKEN> \
  --name my-macbook
```

Windows PowerShell 可使用 [scripts/install.ps1](./scripts/install.ps1)。

**方式 B：Docker 只读挂载模式**

通过 `AGENT_HOST_HOME` 将宿主机用户目录以 `:ro` 只读挂载进容器，即可自动发现所有内置 AI 工具日志；并挂载 `agent_state:/var/lib/tokenpulse` 持久化断点续传与离线队列（如需按工具最小权限挂载，也可改用 `AGENT_SCAN_ROOTS`）：

```yaml
environment:
  TOKENPULSE_URL: http://tokenpulse-hub:8090
  TOKENPULSE_TOKEN: <DEVICE_TOKEN>
  TOKENPULSE_NAME: my-linux-box
  AGENT_HOST_HOME: /host-home
volumes:
  - ~:/host-home:ro
  - agent_state:/var/lib/tokenpulse
```

**探针常用子命令**

```bash
tokenpulse-agent detect   # 检测本机已安装的 AI 工具与日志可读状态
tokenpulse-agent run      # 启动常驻采集与上报
tokenpulse-agent status   # 查看连接状态、今日上报数与离线队列
tokenpulse-agent version  # 查看探针版本
```

---

## 本地开发与测试

```bash
# Go 代码格式化、静态检查与竞态单元测试（shared / hub / agent）
gofmt -w ./shared ./hub ./agent
go vet ./...
go test -race -count=1 ./shared/... ./hub/... ./agent/...

# 前端类型检查与生产构建
cd web && npm ci && npm run typecheck && npm run build && cd ..

# 编译内嵌前端的 Hub 单二进制与 Agent 二进制（build-hub 已自动触发 build-web）
make build-hub
make build-agent
./bin/tokenpulse-hub serve --http=0.0.0.0:8090
```

---

## 版本发布

推送 `v*` 标签即可触发 [.github/workflows/release.yml](./.github/workflows/release.yml)，自动通过 Buildx 构建 `linux/amd64` + `linux/arm64` 多架构镜像推送至 GHCR，并使用 GoReleaser 发布各平台二进制到 GitHub Releases：

```bash
git tag v0.1.0 && git push origin v0.1.0
```

---

## 参与贡献与开发文档

- 贡献流程与提交规范：[CONTRIBUTING.md](./CONTRIBUTING.md)
- AI 编程代理与开发约束指南：[AGENTS.md](./AGENTS.md)
- 安全漏洞报告规范：[SECURITY.md](./SECURITY.md)

---

## 开源协议

本项目基于 [MIT License](./LICENSE) 开源。
