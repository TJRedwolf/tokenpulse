# TokenPulse

简体中文 | [English](./README.en.md)

**TokenPulse** 是一个轻量级的自建 AI 用量监控平台（类似 Beszel 的 Hub + 探针架构），通过纯只读探针采集多台设备上的 AI 编程工具 Token 消耗，同时支持个人多设备与团队汇总视图。

> [!NOTE]
> 项目刚起步，可能存在不少问题或不完善之处，欢迎提 Issue 反馈或提交 PR 一起改进。

<table>
  <tr>
    <td width="50%" align="center">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./docs/screenshots/overview-dark.png">
        <source media="(prefers-color-scheme: light)" srcset="./docs/screenshots/overview-light.png">
        <img src="./docs/screenshots/overview-dark.png" alt="TokenPulse 总览看板" width="100%">
      </picture>
      <sub>总览看板（自动适配深 / 浅色模式，含预算进度与实时 24h 速率）</sub>
    </td>
    <td width="50%" align="center">
      <img src="./docs/screenshots/analytics-dark.png" alt="TokenPulse 深度分析" width="100%">
      <sub>缓存与成本效率剖析 &amp; 7×24 使用节奏</sub>
    </td>
  </tr>
</table>

<details>
<summary>更多预览（浅色总览 / 多设备卡片 / ⌘K 与独立管理页拼接）</summary>

<table>
  <tr>
    <td width="50%" align="center">
      <img src="./docs/screenshots/overview-light.png" alt="TokenPulse 浅色模式总览" width="100%">
      <sub>浅色模式总览</sub>
    </td>
    <td width="50%" align="center">
      <img src="./docs/screenshots/devices-dark.png" alt="TokenPulse 多设备卡片" width="100%">
      <sub>多设备状态、24h 迷你趋势与脱敏采集健康</sub>
    </td>
  </tr>
  <tr>
    <td colspan="2" align="center">
      <img src="./docs/screenshots/manage-dark.png" alt="TokenPulse ⌘K 快速跳转与独立管理页" width="100%">
      <sub>⌘K / Ctrl+K 全局快速跳转 · 预算与通知 · 模型定价 · 个人主页与动态卡片</sub>
    </td>
  </tr>
</table>

</details>

---

## 核心设计原则

- **100% 纯只读、零侵入**：探针不做本地流量代理或劫持，不修改任何 AI 工具配置文件。
- **严格隐私脱敏**：绝不上报 Prompt 正文、AI 回复、源码或 API Key；仅在本地解析后上报脱敏元数据（时间戳、设备 ID、工具名、模型名、各类型 Token 数、项目/会话单向 SHA-256 哈希）。
- **极简自建体验**：Hub 服务端以单一静态二进制（内嵌前端）或单容器运行；探针支持单二进制（Linux / macOS / Windows）与 Docker 只读挂载双模式部署。

---

## 核心功能

- **多维 SQL 聚合看板**：采用可折叠侧边栏 + 吸顶命令栏 + `⌘K` / `Ctrl+K` 全局快速跳转与 12 栅格 Bento 布局（移动端自动切换底部导航栏）；提供带环比与迷你趋势图的 KPI 指标卡、Token 与成本趋势图（支持按 Token 构成 / 工具 / 模型 / 家族切换及 Token 数 / 估算费用双视角，构成模式支持一键隐藏缓存）、Token 构成环图（默认按估算费用拆解还原真实账单重心，支持切回 Token 数与一键隐藏缓存读取）、工具/模型/设备/团队成员分布图（支持点击图表下钻与 Shift 多选组合筛选）、缓存与成本效率剖析（5 档语义缓存命中率色阶与常规/含缓存输入输出比双行对照）、7×24 时段与星期使用节奏分析、工具 × 模型交叉归因（支持矩阵 / 排行双视图、模型 / 家族粒度、费用 / Token / 缓存率 5 档语义热力阶梯、按 Token 数或记录数过滤微量噪声及悬浮 Token / 费用构成详情卡）、设备页顶部统计条 / 状态筛选 / 网格与列表双视图 / 近 24 小时迷你趋势与脱敏采集健康摘要、365 天活跃热力图与连续天数统计（按小时预聚合加速）、本地时区聚合、多币种汇率切换（USD/CNY/EUR/JPY/GBP/HKD/TWD，支持实时同步）与 CSV/JSON 报表导出，支持筛选与页面 URL 同步、中英文切换及深浅主题。
- **个人/团队视图与权限控制**：支持按 `team_group` 与 `share_team_view`（可在侧边栏底部用户菜单一键开关）共享团队汇总视图；支持设备 Token 轮换与停用/启用（不丢失历史数据）；默认锁定匿名注册（`TOKENPULSE_ALLOW_SIGNUP=false`），管理员可管理全局设备与自定义模型定价，普通成员管理自有设备并只读查看定价。
- **[预算告警与定期报告](#预算告警与定期报告)**：支持按个人、团队或全站（仅管理员）设置日/周/月 Token 或 USD 成本预算（含看板实时进度条与阈值去重告警），以及每日/每周用量摘要定时推送；支持通用 JSON Webhook（可选 HMAC-SHA256 签名）、Telegram Bot 与飞书 / Lark 机器人，默认启用 SSRF 防护。
- **[个人主页与动态卡片](#个人主页与动态卡片)**：把个人用量统计或年度热力图嵌入 GitHub 个人主页、博客，也可只下载静态 SVG。默认不公开。
- **自动定价与自定义覆盖**：Hub 定时增量同步 LiteLLM 模型定价清单（支持 ETag、内置国产/主流模型兜底费率与手动同步），管理员可在界面新增自定义模型、覆盖单价或恢复默认。
- **版本检查与远程自更新**：支持 Hub 与 Agent 的版本更新检测及单二进制/Webhook 触发升级。
- **一键部署引导**：Docker 镜像版 Hub 预打包了 `/install.sh`、`/install.ps1` 与 `/downloads/{version}/{file}`（单二进制部署需在工作目录放置对应 `scripts/` 与 `downloads/` 目录）；网页端「添加设备」弹窗填写设备名、分组与标签后，可直接复制带 Token 的一键安装命令或 Docker Compose 片段。

---

## 目录结构

```text
tokenpulse/
├── hub/                  # Go + PocketBase 服务端（SQLite WAL + 鉴权 + 定价同步 + 通知告警 + 更新管理 + go:embed 前端）
│   ├── notify/           # 通用 Webhook（HMAC）、Telegram 与飞书安全通知发送（SSRF 防护）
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

内置 **36 个**纯只读本地适配器（覆盖 **37 款** AI 工具，绝不读取 Prompt 或回复正文）：

- **CLI / 终端助手**：`claude-code`、`codex`、`gemini-cli`、`opencode`、`openclaw`、`copilot`、`kimi`、`codebuddy`、`workbuddy`、`deepseek-harness`、`codefuse`、`qoder`、`grok`、`goose`、`zcode`、`pi`、`omp`、`craft`、`droid`、`devin`、`minimax-code`、`stepcode`、`dim`、`liveagent`、`openmausbot`、`hermes`
- **IDE / 桌面端 / 扩展**：`cursor`、`cline`、`roo-code`、`kilocode`、`zed`、`kiro`、`antigravity`、`raft`、`cindy`、`alma`、`catpaw`
- **自定义扩展与被动接收**：支持 YAML/JSON 自定义声明式规则，以及可选本地 HTTP 被动接收器（`--listen 127.0.0.1:4318`，支持 OTLP `/v1/metrics` JSON/Protobuf、`/v1/traces`、`/v1/logs`、批量 `/hook`、gzip、`/healthz` 与可选 `TOKENPULSE_RECEIVER_TOKEN` 鉴权）。

> [!NOTE]
> **数据准确性说明**：TokenPulse 坚持 **100% 纯只读本地日志采集**（不做流量代理、不接管网络请求），因此**采集结果与真实 API 消耗或工具内部汇总之间可能存在微小误差，这源于采集方式本身**：
> - **未写入明细日志的调用**：部分工具的后台辅助请求（如会话自动命名、摘要/压缩、中途失败重试等）可能仅计入内部汇总或未落盘为逐条明细；
> - **防双计与日志裁剪**：针对分支/子代理继承父会话累计值的场景，探针按增量口径去重以避免重复计数；若工具清理或压缩裁剪了早期本地日志，已丢失的历史明细也无法仅靠只读扫描回溯；
> - **工具版本与口径差异**：各工具的本地日志格式与落盘完整性随版本和平台变化较大，部分版本可能无法采到用量（例如新版 Cursor / Grok Build 本地计数器恒为 0，Qoder 自有模型需配置 `QODER_EXPOSE_TOKEN_USAGE` 才会写入 Token，部分工具仅落盘会话累计值）。
>
> 实际费用与结算请以各模型服务商账单为准；对本地不落盘精确 Token 的工具，可配合 OTLP / Hook 被动接收器补齐。部分路径与日志字段口径参考了 [`yetone/magpie`](https://github.com/yetone/magpie)。

---

## 快速开始

### 1. 启动 Hub 服务端（Docker Compose）

```bash
# 方式 1：同时启动 Hub 与 Watchtower（支持 Web 面板一键更新，需先设置随机令牌）
echo "TOKENPULSE_UPDATER_WEBHOOK_TOKEN=$(openssl rand -hex 32)" >> .env
docker compose -f docker-compose.yml -f docker-compose.watchtower.yml pull
docker compose -f docker-compose.yml -f docker-compose.watchtower.yml up -d

# 方式 2：仅启动 Hub（最小权限，后续手动更新，无需配置令牌）
docker compose pull tokenpulse-hub && docker compose up -d tokenpulse-hub
```

默认直接从 GHCR 拉取预构建多架构镜像，避免在低配 VPS 上本地编译导致 CPU 占满；如需从本地源码构建，可取消 `docker-compose.yml` 中 `build:` 的注释并执行 `docker compose up -d --build`。

Compose 默认通过 `${TOKENPULSE_BIND_ADDR:-0.0.0.0}:8090:8090` 暴露 8090 端口（反向代理部署可设为 `127.0.0.1`），本机可通过 `http://localhost:8090` 访问，数据持久化在 `pb_data` 卷中，完整环境变量参考 [.env.example](./.env.example)。

> [!IMPORTANT]
> **首次初始化管理员账号**：为保障默认安全，Hub 默认锁定公开注册（`TOKENPULSE_ALLOW_SIGNUP=false`）。首次启动后，请先打开 PocketBase 管理后台 `http://localhost:8090/_/` 创建超级管理员（或在首次启动日志中查看初始化链接），随后在 `users` 集合新建一个 `role=admin` 的用户，即可返回 `http://localhost:8090` 登录看板并在「添加设备」弹窗获取带 Token 的安装命令。

`watchtower` 伴生服务仅在 Docker 内网通信（挂载 `/var/run/docker.sock`），无默认硬编码令牌，启用时必须在 `.env` 中配置 `TOKENPULSE_UPDATER_WEBHOOK_TOKEN`（也可通过 `TOKENPULSE_UPDATER_WEBHOOK_URL` 对接自定义更新器）。其他常用环境变量：`TOKENPULSE_PUBLIC_READONLY`（公开只读看板）、`TOKENPULSE_RETENTION_DAYS`（原始明细留存天数，保留按小时汇总）、`TOKENPULSE_PRICING_URL` / `TOKENPULSE_PRICING_SYNC`、`TOKENPULSE_UPDATE_CHECK`、`TOKENPULSE_GITHUB_TOKEN`、`TOKENPULSE_RATE_LIMIT`。

### 2. 部署探针（Agent）

**轮换设备 Token**：先升级 Hub 和 Agent，让 Agent 使用原 Token 成功发送一次心跳，再轮换并更新配置。同一 Hub、同一设备会沿用采集断点和离线队列。凭据变更后若无法确认是原设备，Agent 会保留状态并暂停补传。切换到其他设备或 Hub 时，请设置独立的 `TOKENPULSE_STATE_PATH`。

**方式 A：一键脚本安装（Linux / macOS）**

```bash
curl -fsSL https://raw.githubusercontent.com/TJRedwolf/tokenpulse/main/scripts/install.sh | bash -s -- \
  --url https://your-hub.example \
  --token <DEVICE_TOKEN> \
  --name my-macbook
```

Agent 自更新要求 Hub 使用 HTTPS 或本机回环 HTTP 地址。使用远程 HTTP Hub 时仍可正常上报用量。

Windows PowerShell 可使用 [scripts/install.ps1](./scripts/install.ps1) 一键安装（支持 `-Uninstall` 卸载）：

```powershell
irm https://raw.githubusercontent.com/TJRedwolf/tokenpulse/main/scripts/install.ps1 | iex
Install-TokenPulseAgent -Url "https://your-hub.example" -Token "<DEVICE_TOKEN>" -Name "my-windows-pc"
```

Linux / macOS 卸载同样可直接执行 `install.sh --uninstall`。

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

全局 `AGENT_SCAN_ROOTS` 下，多个内置适配器能识别同一格式时，由最先提取到用量的适配器负责该日志。已知来源的兼容格式可单独配置 `scan_roots.by_tool`。

**探针常用子命令**

```bash
tokenpulse-agent detect [--verbose] [--json] [--tool <name>]   # 检测本机已安装的 AI 工具与日志可读状态
tokenpulse-agent diagnose --dry-run [--tool <name>]            # 纯只读试跑采集并输出脱敏统计（不写状态、不上报）
tokenpulse-agent diagnose --sample <log-file>                  # 输出严格脱敏的 JSON/JSONL 结构树（不含任何原文字符串）
tokenpulse-agent run                                           # 启动常驻采集与上报
tokenpulse-agent status                                        # 查看连接状态、今日上报数与离线队列
tokenpulse-agent version                                       # 查看探针版本
```

**常用环境变量速查**（完整清单见 [.env.example](./.env.example)）：

| 作用域 | 变量名 | 说明 |
| --- | --- | --- |
| Hub | `TOKENPULSE_BIND_ADDR` | Compose 宿主绑定地址，默认 `0.0.0.0` |
| Hub | `TOKENPULSE_ALLOW_SIGNUP` | 是否开放 `users` 公开注册，默认 `false` |
| Hub | `TOKENPULSE_PUBLIC_READONLY` | 允许未登录游客只读访问脱敏看板，默认 `false` |
| Hub | `TOKENPULSE_RETENTION_DAYS` | 原始明细留存天数（`0` 为永久；按小时汇总表始终保留） |
| Hub | `TOKENPULSE_RATE_LIMIT` | 启用内置限流，默认 `true` |
| Hub | `TOKENPULSE_PRICING_URL` / `TOKENPULSE_PRICING_SYNC` | 自定义 LiteLLM 定价源或关闭自动同步 |
| Hub | `TOKENPULSE_FX_RATES` | 可选多币种默认参考汇率（如 `CNY=7.25,EUR=0.92`，仅影响看板展示） |
| Hub | `TOKENPULSE_NOTIFY_INTERVAL` | 预算告警与定期报告后台评估间隔（默认 `5m`，范围 `1m`–`60m`） |
| Hub | `TOKENPULSE_NOTIFY_ALLOW_PRIVATE` | 是否允许通知 Webhook 指向内网/回环地址或 HTTP（默认 `false`） |
| Agent | `TOKENPULSE_DISABLED_TOOLS` | 逗号分隔禁用指定内置适配器（降低资源开销） |
| Agent | `TOKENPULSE_LISTEN` / `TOKENPULSE_RECEIVER_TOKEN` | 启用 OTLP/Hook 本地接收器及可选鉴权令牌 |
| Agent | `TOKENPULSE_TLS_CA_FILE` / `TOKENPULSE_PROXY_URL` | 自定义企业内网 CA 证书或 HTTP 代理 |
| Agent | `TOKENPULSE_LOG_LEVEL` | 日志级别：`debug` / `info` / `warn` / `error` |

**统计与留存**

- 开启明细清理后，「全部时间」和热力图包含小时归档，项目排行只统计留存明细。已归档数据按 UTC 小时起点折算本地日期，非整点时区的午夜附近可能有跨日偏差。手动改价只重算留存明细中由 Hub 估算的费用，不改动归档或设备明确上报的费用。
- 清理明细时，Hub 保留设备级去重键直到设备删除。已处理的记录重传不会重复计数，首次迟到的记录仍可补传。升级前已清理的去重键无法从小时汇总还原。
- OTLP `/v1/metrics` 按指标流和 Token 类别分别记录采样点。输入、输出等分开上报时，记录数表示采样点数，不是请求数。

---

## 个人主页与动态卡片

登录后在左侧边栏「管理」分组打开 **个人主页与卡片**（移动端位于底部「更多」菜单）。如果 Hub 只在内网使用，选「静态卡片」即可实时预览并一键 **导出 SVG**、**导出 2x PNG** 或 **复制 SVG 源码**，将图片上传至个人主页仓库即可。静态图片不会自动更新，无需发布主页。

**想让卡片随用量更新？**

1. 切换到「公开主页」，填写公开地址（3–32 位小写字母、数字、`_` 或 `-`，以字母或数字开头），设置统计时区。昵称、简介和个人网站 / GitHub 链接（仅支持 `https://`）选填，填写后会公开。
2. 按需勾选要公开的动态卡片：**综合总览**（`overview.svg`，一图整合核心指标、30 天趋势、Token 构成、常用工具与年度热力图）、**综合统计**（`stats.svg`，含 Token 构成与缓存命中率）、**年度热力图**（`heatmap.svg`）、**30 天趋势**（`trend.svg`，含 7 日均线与刻度）、**常用工具**（`tools.svg`）、**常用模型**（`models.svg`）以及 **轻量徽章**（`badge.svg`，可多选累计 Token / 近 30 天 / 连续天数 / 年度活跃）；勾选总览、工具或模型时可固定统计周期（全部时间 / 近 365 天 / 近 30 天），勾选统计或总览时可按需开启「公开估算费用」（默认关闭，开启需二次确认）。上方所选主题、皮肤、强调色、紧凑与无边框/透明背景配置会随主页一并保存为公开默认外观。检查访客预览，点击「发布主页」→「确认公开」。发布与团队共享、全站只读看板相互独立，**不需要开启 `TOKENPULSE_PUBLIC_READONLY`**。
3. 复制主页链接，或将卡片的 Markdown / HTML 粘贴到 GitHub 个人主页 README 或博客中。使用外部平台能访问的 HTTPS 域名；如果使用反向代理，只需对访客开放 `/u/` 下的主页和图片，不要公开管理接口，并在 PocketBase 后台配置可信代理头（`Settings -> Application -> User IP proxy headers`），避免所有 `/u/` 访客共享代理回环 IP 的限流配额。若从内网地址复制，请替换为对外域名。

例如，公开地址为 `demo`，Hub 域名为 `pulse.example.com`：

```markdown
[![TokenPulse badge](https://pulse.example.com/u/demo/badge.svg?locale=zh&metric=tokens)](https://pulse.example.com/u/demo)
[![综合用量总览](https://pulse.example.com/u/demo/overview.svg?locale=zh&skin=github)](https://pulse.example.com/u/demo)
[![常用工具](https://pulse.example.com/u/demo/tools.svg?locale=zh&hide_border=1&bg=transparent)](https://pulse.example.com/u/demo)
```

如果需要在 GitHub 个人主页同时跟随 GitHub 外观（浅色/深色）与页面宽度自适应，可直接复制面板中的 **GitHub / HTML** 片段：

```html
<a href="https://pulse.example.com/u/demo?locale=zh&amp;skin=github">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://pulse.example.com/u/demo/overview.svg?locale=zh&amp;theme=dark&amp;skin=github">
    <source media="(prefers-color-scheme: light)" srcset="https://pulse.example.com/u/demo/overview.svg?locale=zh&amp;theme=light&amp;skin=github">
    <img src="https://pulse.example.com/u/demo/overview.svg?locale=zh&amp;skin=github" alt="TokenPulse overview" width="100%">
  </picture>
</a>
```

主页和图片均支持 `locale=zh|en`、`theme=auto|light|dark` 与 6 套浅/深双模皮肤 `skin=default|github|tokyo|dracula|nord|catppuccin`（默认中文、自动跟随系统深浅色、`default` 翡翠皮肤）；图片还支持可选外观参数 `accent=<6位hex>`（自定义强调色并自动派生色阶）、`compact=1`（紧凑布局）、`hide_border=1`（无边框）与 `bg=transparent`（透明背景），`badge.svg` 额外支持 `metric=tokens|30d|streak|active`。所有常规卡片均统一为 `760px` 基准宽度并支持按比例自适应缩放（工具/模型卡片按条目数自适应高度），徽章按内容动态计算自然宽度。任何知道地址的人都能查看已发布的内容。卡片只统计本人用量，不随访客时区或看板筛选变化，不包含账号邮箱、设备、项目、会话或团队数据（估算费用默认不公开，仅在作者显式勾选后于综合统计与总览卡展示）。

- **统计口径**：**综合总览 / 综合统计**累计 Token 与 Token 构成/缓存命中率覆盖全部历史，活跃天数、当前和最长连续活跃天数按指定时区近 365 个自然日计算（当日 Token 大于 0 算活跃，今天尚未活跃时从昨天起算当前连续天数）；**年度热力图**与 **30 天趋势**按天展示用量节奏；**常用工具**与**常用模型**按作者固定的统计周期展示 Top 分布；**轻量徽章**仅展示非敏感用量或活跃指标。
- **更新与撤回**：取消勾选后点「更新主页」→「确认公开」，或点「撤回主页」关闭整个页面并保留设置和地址。Hub 每次请求都检查授权，已关闭的链接返回 `404`。改名后旧地址可被其他人使用，请及时更新嵌入链接。GitHub 等第三方可能缓存旧图，已下载的副本无法远程撤回。

---

## 预算告警、设备健康告警与定期报告

登录后在左侧边栏「管理」分组打开 **预算与通知**（移动端位于底部「更多」菜单），即可在独立管理页内统一配置通知渠道、预算告警、定期用量报告与设备健康告警（未登录游客不可访问，不会暴露任何配置）。

### 1. 配置通知渠道

在「通知渠道」页签新增并点击 **发送测试** 验证连通性：

- **通用 JSON Webhook**：以 `POST application/json` 推送事件（`test` / `budget.threshold` / `report.daily` / `report.weekly` / `report.monthly` / `device.offline` / `device.recovered` / `device.health_error` / `device.health_recovered`），附带请求头 `X-TokenPulse-Event` 与 `X-TokenPulse-Timestamp`（Unix 秒）。若填写 HMAC 密钥，还会附带 `X-TokenPulse-Signature: sha256=<hex>`，签名原文为 `<timestamp>.<原始请求体>`。
- **Telegram Bot**：填写 Bot Token 与 Chat ID，Hub 固定通过官方 `https://api.telegram.org` 发送严格 HTML 转义后的结构化消息（带状态图标、预算进度条、等宽数字、Top 榜单与看板跳转链接，避免特殊字符引发格式注入或报错）。
- **飞书 / Lark 自定义机器人**：仅允许官方 `open.feishu.cn` / `open.larksuite.com` 的 `/open-apis/bot/v2/hook/` 地址，自动以彩色标题栏与双列指标的交互式卡片（`interactive`）推送，可选配置飞书签名校验密钥。
- **企业微信（WeCom）群机器人**：仅允许官方 `https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=<token>` 地址，自动渲染带状态配色标签的结构化 Markdown 消息。
- **钉钉（DingTalk）自定义机器人**：仅允许官方 `https://oapi.dingtalk.com/robot/send?access_token=<token>` 地址，支持可选加签密钥（`SEC...`，发送时自动按 `timestamp + "\n" + secret` 计算 HmacSHA256 签名），推送结构化 Markdown 消息。
- **Discord Webhook**：仅允许官方 `https://discord.com/api/webhooks/<id>/<token>`（或 `discordapp.com`）地址，自动渲染带状态色条、双列指标与页脚的原生 Embeds 卡片。

渠道密钥与原始 Webhook URL 在数据库中以隐藏字段存储，接口永不返回明文（仅返回掩码地址与「已设密钥」标记），错误提示同样会剥离 URL 与令牌。

### 2. 预算与阈值告警

- **统计范围与权限**：支持 **个人**、**团队**（管理员，或已开启 `share_team_view` 的成员针对自身 `team_group`）与 **全站**（仅管理员）。每次后台评估都会重新校验权限。
- **周期与口径**：支持按指定 IANA 时区统计 **每日 / 每周（周一起算）/ 每月** 的 **Token 总量** 或 **估算费用（USD）**（前端按当前展示币种提供换算参考），统计口径与看板 KPI 一致（含按小时归档与零成本兜底计价）。
- **阈值与看板进度条**：最多可配置 5 档百分比阈值（1–200%，默认 `80%, 100%`）并选择告警语言（中文 / English）。同一周期内同一档阈值仅推送一次；单次跃过多档时只推送最高档位；发送全部失败时不推进水位，下一轮自动重试。已启用的可见预算会在看板总览页 KPI 下方实时显示进度条（`<80%` 绿色、`80%–99%` 琥珀色、`≥100%` 红色）。

### 3. 定期用量报告

- 支持按 **每日（汇总昨日）**、**每周（汇总上周）** 或 **每月（汇总上月，可选每月 `1`–`28` 日发送）** 在指定本地小时和时区自动推送，包含总 Token 与环比、可选估算费用（USD）与环比、记录数、缓存命中率、Top 3 工具及合并后的 Top 3 模型；支持选择中文或英文并随时点击 **立即发送** 预览（不影响定时去重）。
- 若 Hub 停机错过了推送时刻，会在当前周期内的下一轮自动补发，跨周期不再补发旧报告。消息中附带的看板跳转链接取自 PocketBase 后台 `Settings -> Application -> Application URL`（默认 `http://localhost:8090` 等回环地址或未配置有效域名 / 局域网 IP 时不附带，避免 Telegram 渲染为不可点击的纯文本）。

### 4. 设备健康告警

- **监控范围与权限**：仅支持 **个人**（仅限本人名下设备）与 **全站**（仅管理员），不开放团队作用域，避免向其他成员暴露设备名。可按需勾选特定设备，留空则监控范围内全部已激活且未停用的设备。
- **离线 / 恢复与持续采集异常**：可设置离线超时阈值（`5`–`1440` 分钟，默认 `15` 分钟）、是否推送恢复通知，以及是否监控持续采集异常（如共享根目录不可访问 `shared_root_error`、连续上报失败 `>= 3` 次或已检测工具处于 `read_error` / `parse_error`）。采集异常需连续 **2 轮** 评估仍存在才触发告警（防止瞬时文件锁抖动），且所有渠道发送均失败时不推进告警状态位，下一轮自动重试。

### 5. 隐私与安全边界

- **严格脱敏与作用域隔离**：所有通知绝不包含 Prompt、AI 回复、项目哈希、会话哈希、成员姓名、账号邮箱、本地文件路径或原始错误堆栈。预算与定期报告仅推送聚合统计（团队报告不列出成员排行）；个人或管理员显式配置的设备健康告警仅包含规则所属人有权查看的 `device_name`、离线时长及脱敏状态码。
- **SSRF 防护与调频**：默认在建连阶段按 DNS 解析后的真实 IP 拦截回环、内网、链路本地与云元数据地址，仅允许 HTTPS 且禁止跟随重定向。如需推送到受信任的内网接收端（如内网 n8n），需显式在 Hub 环境变量设置 `TOKENPULSE_NOTIFY_ALLOW_PRIVATE=true`。后台评估间隔默认 `5m`，可通过 `TOKENPULSE_NOTIFY_INTERVAL` 在 `1m`–`60m` 范围内调整。

---

## 本地开发与测试

```bash
# Go 代码格式化、静态检查与竞态单元测试（shared / hub / agent）
gofmt -w ./shared ./hub ./agent
go vet ./...
go test -race -count=1 ./shared/... ./hub/... ./agent/...

# 前端类型检查、单元测试与生产构建
cd web && npm ci && npm run typecheck && npm test && npm run build && cd ..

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
