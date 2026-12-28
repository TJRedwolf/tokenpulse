<div align="center">

<img src="./web/public/icon-192.png" alt="TokenPulse" width="76" height="76" />

# TokenPulse

**轻量级自建 AI 编程用量监控平台**

纯只读采集多台设备、**37 款 AI 编程工具**的 Token 消耗、API 等效成本与缓存效率，<br>
零流量劫持、零隐私上报，单二进制 / 单容器即可部署。

简体中文 | [English](./README.en.md)

[![Live Demo](https://img.shields.io/badge/Live%20Demo-%E5%9C%A8%E7%BA%BF%E4%BD%93%E9%AA%8C-10b981?style=flat&logo=githubpages&logoColor=white)](https://tjredwolf.github.io/tokenpulse/)
[![Release](https://img.shields.io/github/v/release/TJRedwolf/tokenpulse?style=flat&color=0ea5e9)](https://github.com/TJRedwolf/tokenpulse/releases)
[![Tools](https://img.shields.io/badge/AI%20Tools-37%20Built--in-8b5cf6?style=flat)](#支持-37-款-ai-工具与扩展)
[![License](https://img.shields.io/github/license/TJRedwolf/tokenpulse?style=flat&color=64748b)](./LICENSE)

[预览截图](#预览) · [核心亮点](#为什么选-tokenpulse) · [3 分钟部署](#3-分钟快速开始) · [支持工具](#支持-37-款-ai-工具与扩展) · [动态卡片](#个人主页与动态卡片) · [预算与告警](#预算告警设备健康告警与定期报告)

</div>

---

## 预览

> 想先上手试试？直接体验 [在线交互演示](https://tjredwolf.github.io/tokenpulse/)（纯前端模拟数据，默认已登录管理员，侧边栏退出可切换游客模式；账号 `demo` / `demo`）。

<table>
  <tr>
    <td width="50%" align="center">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./docs/screenshots/overview-dark.png">
        <source media="(prefers-color-scheme: light)" srcset="./docs/screenshots/overview-light.png">
        <img src="./docs/screenshots/overview-dark.png" alt="TokenPulse 总览看板" width="100%">
      </picture>
      <sub><b>总览看板</b>（自动适配深 / 浅色模式 · 费用拆解 · 预算进度 · 24h 实时速率）</sub>
    </td>
    <td width="50%" align="center">
      <img src="./docs/screenshots/analytics-dark.png" alt="TokenPulse 深度分析" width="100%">
      <sub><b>深度分析</b>（缓存与成本效率剖析 · 7×24 使用节奏 · 工具×模型交叉归因）</sub>
    </td>
  </tr>
</table>

<details>
<summary>展开更多截图（浅色模式总览 / 多设备采集健康 / ⌘K 全局跳转与独立管理页）</summary>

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

## 为什么选 TokenPulse

同时在 MacBook、Linux 开发机、VPS 上切换 Claude Code、Codex、Cursor、Antigravity、OpenCode 等多款 AI 工具，却不知道**每天烧了多少 Token、实际等效花了多少钱、Prompt 缓存到底省了多少**？

TokenPulse 采用类似 Beszel 的 **Hub + 纯只读探针** 架构，不接管网络、不改任何工具配置，把多设备与多工具的用量汇总到一个私有可控的看板：

| 核心特性 | 说明 |
| --- | --- |
| **100% 纯只读、零侵入** | 不做本地代理或流量劫持，不修改任何 AI 工具配置文件；读取第三方 SQLite 全程只读（`mode=ro`）。 |
| **严格隐私脱敏** | 绝不读取或上报 Prompt 正文、AI 回复、源码或 API Key；仅在本地解析后上报时间戳、工具/模型名、各类型 Token 数及项目/会话的单向 SHA-256 哈希。 |
| **37 款工具开箱即用** | 内置 36 个纯只读本地适配器覆盖 37 款主流 CLI / IDE 工具，同时支持自定义 YAML/JSON 规则与本地 OTLP / Hook 被动接收器。 |
| **看清真实账单重心** | 自动同步 LiteLLM 定价（支持手动覆盖与 7 种币种实时换算），默认按**估算费用**拆解输入 / 输出 / 缓存读取 / 缓存写入，一眼定位高成本模型与缓存节省金额。 |
| **极简自建、轻量无感** | Hub 为单一静态二进制（内嵌前端 + SQLite WAL）或单容器；Agent 零依赖单二进制支持 Linux / macOS / Windows 与 Docker 只读挂载，支持面板远程自更新。 |

---

## 核心能力一览

- **多维交互式看板**：可折叠侧边栏 + 吸顶命令栏 + `⌘K` / `Ctrl+K` 全局快速跳转 + 12 栅格 Bento 布局（移动端自动切换底部导航）；支持带环比与迷你趋势的 KPI 卡、Token/费用双视角趋势图（按构成 / 工具 / 模型 / 家族切换，一键隐藏缓存）、点击下钻与 Shift 多选筛选、URL 筛选同步、本地时区聚合、多币种汇率切换（USD/CNY/EUR/JPY/GBP/HKD/TWD）、CSV/JSON 导出与中英/深浅主题。
- **深度效率与节奏剖析**：缓存命中率 5 档语义色阶与常规/含缓存输入输出比双行对照、7×24 时段与星期使用节奏热力图、工具 × 模型交叉归因（矩阵 / 排行双视图、模型 / 家族粒度、费用 / Token / 缓存率热力阶梯、微量过滤与悬浮费用构成卡），以及按小时预聚合加速的 365 天活跃热力图与连续活跃统计。
- **多设备管理与团队协同**：提供设备统计条、状态筛选、网格/列表双视图、近 24 小时迷你趋势、脱敏采集健康摘要、设备 Token 轮换与停用/启用（不丢历史数据）；支持个人视图与按 `team_group` + `share_team_view` 共享的团队汇总视图；默认锁定匿名注册（`TOKENPULSE_ALLOW_SIGNUP=false`），支持管理员定价覆盖与设备管理，并可按需开启脱敏公开只读看板（`TOKENPULSE_PUBLIC_READONLY=true`）。
- **[预算告警、设备健康与定期报告](#预算告警设备健康告警与定期报告)**：支持个人 / 团队 / 全站日周月 Token 或成本预算（含看板实时进度条与阈值去重告警）、设备离线与持续采集异常告警、每日/周/月定时用量报告；内置 Webhook（HMAC）、Telegram、飞书 / Lark、企业微信、钉钉与 Discord 6 类通知渠道，默认开启 SSRF 防护。
- **[个人主页与动态卡片](#个人主页与动态卡片)**：内置 7 种 SVG 卡片与 6 套浅/深双模皮肤，可纯内网静态导出 SVG / 2x PNG，或按需发布公开主页嵌入 GitHub README 与个人博客（默认不公开）。
- **自动定价与一键自更新**：Hub 定时通过 ETag 增量同步 LiteLLM 定价并内置主流/国产模型兜底费率；支持 Hub 与 Agent 版本检查、单二进制安全自更新（失败回滚）及 Watchtower / Webhook 远程触发升级。

---

## 3 分钟快速开始

### 第 1 步：启动 Hub 服务端（Docker Compose）

```bash
# 方式 1：同时启动 Hub 与 Watchtower（支持 Web 面板一键更新，需先生成随机令牌）
echo "TOKENPULSE_UPDATER_WEBHOOK_TOKEN=$(openssl rand -hex 32)" >> .env
docker compose -f docker-compose.yml -f docker-compose.watchtower.yml pull
docker compose -f docker-compose.yml -f docker-compose.watchtower.yml up -d

# 方式 2：仅启动 Hub（最小权限，后续手动更新，无需配置令牌）
docker compose pull tokenpulse-hub && docker compose up -d tokenpulse-hub
```

默认直接从 GHCR 拉取预构建多架构镜像（`linux/amd64` + `linux/arm64`），避免低配 VPS 本地编译占满 CPU；如需从源码构建，取消 `docker-compose.yml` 中 `build:` 注释并运行 `docker compose up -d --build`。

默认映射 `${TOKENPULSE_BIND_ADDR:-0.0.0.0}:8090:8090`（反向代理部署可设为 `127.0.0.1`），本机访问 `http://localhost:8090`，数据持久化在 `pb_data` 卷。

> [!IMPORTANT]
> **首次初始化管理员账号**：为保障默认安全，Hub 默认关闭公开注册（`TOKENPULSE_ALLOW_SIGNUP=false`）。首次启动后，请打开 PocketBase 管理后台 `http://localhost:8090/_/` 创建超级管理员（或在首次启动日志中查看初始化链接），随后在 `users` 集合新建一个 `role=admin` 的用户，再返回 `http://localhost:8090` 登录看板并在「添加设备」弹窗复制带 Token 的一键安装命令。

### 第 2 步：部署纯只读探针（Agent）

在网页端点击 **添加设备** 填写设备名后，可直接复制带 Token 的安装命令（Docker 版 Hub 已内置 `/install.sh`、`/install.ps1` 与 `/downloads/{version}/{file}`；单二进制 Hub 需在工作目录放置对应 `scripts/` 与 `downloads/` 目录），也可使用下方命令：

**方式 A：一键脚本安装（Linux / macOS / Windows）**

```bash
# Linux / macOS（自动识别架构并注册 systemd / launchd 服务；加 --uninstall 卸载）
curl -fsSL https://raw.githubusercontent.com/TJRedwolf/tokenpulse/main/scripts/install.sh | bash -s -- \
  --url https://your-hub.example \
  --token <DEVICE_TOKEN> \
  --name my-macbook
```

```powershell
# Windows PowerShell（支持 -Uninstall 卸载）
irm https://raw.githubusercontent.com/TJRedwolf/tokenpulse/main/scripts/install.ps1 | iex
Install-TokenPulseAgent -Url "https://your-hub.example" -Token "<DEVICE_TOKEN>" -Name "my-windows-pc"
```

> 提示：Agent 自更新要求 Hub 使用 HTTPS 或本机回环 HTTP 地址；远程 HTTP Hub 仍可正常上报用量。

**方式 B：Docker 只读挂载模式**

通过 `AGENT_HOST_HOME` 将宿主机用户目录以 `:ro` 只读挂载进容器，即可自动发现所有内置 AI 工具日志，并挂载 `agent_state:/var/lib/tokenpulse` 持久化断点续传与离线队列（按工具最小权限挂载可使用 `AGENT_SCAN_ROOTS`）：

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

<details>
<summary>展开：探针 CLI 命令、Token 轮换、常用环境变量与留存口径说明</summary>

#### 探针常用子命令

```bash
tokenpulse-agent detect [--verbose] [--json] [--tool <name>]   # 检测本机已安装的 AI 工具与日志可读状态
tokenpulse-agent diagnose --dry-run [--tool <name>]            # 纯只读试跑采集并输出脱敏统计（不写状态、不上报）
tokenpulse-agent diagnose --sample <log-file>                  # 输出严格脱敏的 JSON/JSONL 结构树（不含任何原文字符串）
tokenpulse-agent run                                           # 启动常驻采集与上报
tokenpulse-agent status                                        # 查看连接状态、今日上报数与离线队列
tokenpulse-agent version                                       # 查看探针版本
```

#### 轮换设备 Token 与多适配器扫描

- **轮换设备 Token**：先升级 Hub 和 Agent，让 Agent 使用原 Token 成功发送一次心跳，再轮换并更新配置。同一 Hub、同一设备会沿用采集断点和离线队列；凭据变更后若无法确认是原设备，Agent 会保留状态并暂停补传。切换到其他设备或 Hub 时，请设置独立的 `TOKENPULSE_STATE_PATH`。
- **共享扫描目录**：全局 `AGENT_SCAN_ROOTS` 下，多个内置适配器能识别同一格式时，由最先提取到用量的适配器负责该日志；已知来源的兼容格式可单独配置 `scan_roots.by_tool`。

#### 常用环境变量速查（完整清单见 [.env.example](./.env.example)）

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
| Hub | `TOKENPULSE_UPDATER_WEBHOOK_URL` / `TOKENPULSE_UPDATER_WEBHOOK_TOKEN` | Watchtower 或自定义容器更新器配置（仅 Docker 内网通信，无硬编码默认令牌） |
| Hub | `TOKENPULSE_UPDATE_CHECK` / `TOKENPULSE_GITHUB_TOKEN` | 版本更新检查开关及可选 GitHub API 令牌 |
| Agent | `TOKENPULSE_DISABLED_TOOLS` | 逗号分隔禁用指定内置适配器（降低资源开销） |
| Agent | `TOKENPULSE_LISTEN` / `TOKENPULSE_RECEIVER_TOKEN` | 启用 OTLP/Hook 本地接收器及可选鉴权令牌 |
| Agent | `TOKENPULSE_TLS_CA_FILE` / `TOKENPULSE_PROXY_URL` | 自定义企业内网 CA 证书或 HTTP 代理 |
| Agent | `TOKENPULSE_LOG_LEVEL` | 日志级别：`debug` / `info` / `warn` / `error` |

#### 统计与留存口径

- 开启明细清理后，「全部时间」和热力图包含小时归档，项目排行只统计留存明细。已归档数据按 UTC 小时起点折算本地日期，非整点时区的午夜附近可能有跨日偏差。所有留存明细费用统一按 Hub 定价表（手动覆盖 > LiteLLM > 内置兜底）计算，设备上报的原始价格单独保留不参与计费；手动改价或 LiteLLM 同步变价会重算受影响的留存明细，不改动已归档小时汇总；同步中断或取消后，下次同步会继续补算未完成的待重算明细。
- 清理明细时，Hub 保留设备级去重键直到设备删除。已处理的记录重传不会重复计数，首次迟到的记录仍可补传。升级前已清理的去重键无法从小时汇总还原。
- OTLP `/v1/metrics` 按指标流和 Token 类别分别记录采样点。输入、输出等分开上报时，记录数表示采样点数，不是请求数。

</details>

---

## 支持 37 款 AI 工具与扩展

内置 **36 个**纯只读本地适配器，覆盖 **37 款**主流 AI 编程工具，绝不读取 Prompt 或回复正文：

| 分类 | 支持工具 |
| --- | --- |
| **CLI / 终端助手（26）** | `claude-code`、`codex`、`gemini-cli`、`opencode`、`openclaw`、`copilot`、`kimi`、`codebuddy`、`workbuddy`、`deepseek-harness`、`codefuse`、`qoder`、`grok`、`goose`、`zcode`、`pi`、`omp`、`craft`、`droid`、`devin`、`minimax-code`、`stepcode`、`dim`、`liveagent`、`openmausbot`、`hermes` |
| **IDE / 桌面端 / 扩展（11）** | `cursor`、`cline`、`roo-code`、`kilocode`、`zed`、`kiro`、`antigravity`、`raft`、`cindy`、`alma`、`catpaw` |
| **自定义扩展 & 被动接收** | 支持声明式 YAML/JSON 自定义日志规则，以及可选本地 HTTP 被动接收器（`--listen 127.0.0.1:4318`，支持 OTLP `/v1/metrics` JSON/Protobuf、`/v1/traces`、`/v1/logs`、批量 `/hook`、gzip、`/healthz` 与可选 `TOKENPULSE_RECEIVER_TOKEN` 鉴权） |

<details>
<summary>数据准确性说明（纯只读本地采集口径）</summary>

TokenPulse 坚持 **100% 纯只读本地日志采集**（不做流量代理、不接管网络请求），因此**采集结果与真实 API 消耗或工具内部汇总之间可能存在微小误差，这源于采集方式本身**：

- **未写入明细日志的调用**：部分工具的后台辅助请求（如会话自动命名、摘要/压缩等）及网关单独计费但客户端不落盘的极短/空输出请求（如部分 WebSocket 探活/空响应），可能仅计入内部汇总或网关账单；
- **断流超时后的客户端重试**：网络抖动或断流时，上游网关可能已完成首次生成、计费并写入缓存，但客户端未收到完整响应而未落盘；恢复后自动重发并命中缓存时，本地日志通常仅记录重发成功的那一次，而网关账单会同时计入首次与重试（TokenPulse 自身的 `ingest` 失败会进入离线队列补传，不影响本地已落盘数据）；
- **防双计与日志裁剪**：针对分支/子代理继承父会话累计值的场景，探针按增量口径去重以避免重复计数；若工具清理或压缩裁剪了早期本地日志，已丢失的历史明细也无法仅靠只读扫描回溯；
- **工具版本与口径差异**：各工具的本地日志格式与落盘完整性随版本和平台变化较大，部分版本可能无法采到用量（例如新版 Cursor / Grok Build 本地计数器恒为 0，Qoder 自有模型需配置 `QODER_EXPOSE_TOKEN_USAGE` 才会写入 Token，部分工具仅落盘会话累计值）。

实际费用与结算请以各模型服务商账单为准；对本地不落盘精确 Token 的工具，可配合 OTLP / Hook 被动接收器补齐。部分路径与日志字段口径参考了 [`yetone/magpie`](https://github.com/yetone/magpie)。

</details>

---

## 个人主页与动态卡片

把你的 AI 编程用量总览、30 天趋势、常用工具/模型或 365 天活跃热力图嵌入 GitHub 个人主页或博客。**默认完全不公开**，支持纯内网静态导出（SVG / 2x PNG / 复制源码），也支持按需发布动态更新主页（**无需开启 `TOKENPULSE_PUBLIC_READONLY`**）。

登录后在左侧边栏 **管理 → 个人主页与卡片**（移动端位于底部「更多」菜单）中即可实时预览外观并一键复制代码片段：

```html
<!-- 自动跟随 GitHub 深浅色主题的自适应嵌入示例 -->
<a href="https://pulse.example.com/u/demo?locale=zh&amp;skin=github">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://pulse.example.com/u/demo/overview.svg?locale=zh&amp;theme=dark&amp;skin=github">
    <source media="(prefers-color-scheme: light)" srcset="https://pulse.example.com/u/demo/overview.svg?locale=zh&amp;theme=light&amp;skin=github">
    <img src="https://pulse.example.com/u/demo/overview.svg?locale=zh&amp;skin=github" alt="TokenPulse overview" width="100%">
  </picture>
</a>
```

```markdown
<!-- Markdown 简洁嵌入示例 -->
[![TokenPulse badge](https://pulse.example.com/u/demo/badge.svg?locale=zh&metric=tokens)](https://pulse.example.com/u/demo)
[![综合用量总览](https://pulse.example.com/u/demo/overview.svg?locale=zh&skin=github)](https://pulse.example.com/u/demo)
[![常用工具](https://pulse.example.com/u/demo/tools.svg?locale=zh&hide_border=1&bg=transparent)](https://pulse.example.com/u/demo)
```

<details>
<summary>展开：7 种卡片清单、外观参数、发布步骤与统计口径</summary>

1. **配置公开主页**：切换到「公开主页」，填写公开地址（3–32 位小写字母、数字、`_` 或 `-`，以字母或数字开头），设置统计时区；昵称、简介和个人网站 / GitHub 链接（仅支持 `https://`）选填。
2. **按需勾选动态卡片**：
   - `overview.svg`（**综合总览**，一图整合核心指标、30 天趋势、Token 构成、常用工具与年度热力图）
   - `stats.svg`（**综合统计**，含 Token 构成与缓存命中率）
   - `heatmap.svg`（**年度热力图**） / `trend.svg`（**30 天趋势**，含 7 日均线与刻度）
   - `tools.svg`（**常用工具**） / `models.svg`（**常用模型**）
   - `badge.svg`（**轻量徽章**，支持 `metric=tokens|30d|streak|active`）
   - 总览/工具/模型支持固定周期（全部时间 / 近 365 天 / 近 30 天）；统计与总览可按需开启「公开估算费用」（默认关闭，开启需二次确认）。检查访客预览后点击「发布主页」→「确认公开」。
3. **外观参数**：支持 `locale=zh|en`、`theme=auto|light|dark`、6 套浅/深双模皮肤 `skin=default|github|tokyo|dracula|nord|catppuccin`、`accent=<6位hex>`、`compact=1`、`hide_border=1` 与 `bg=transparent`。常规卡片统一 `760px` 基准宽度并自适应缩放，徽章按内容计算自然宽度。
4. **反向代理与隐私说明**：反向代理只需对访客开放 `/u/` 下的主页与图片，不要公开管理接口，并在 PocketBase 后台配置可信代理头（`Settings -> Application -> User IP proxy headers`），避免 `/u/` 访客共享回环 IP 限流配额。卡片只统计本人用量，不包含账号邮箱、设备、项目、会话或团队数据。
5. **统计口径与撤回**：综合总览/统计的累计 Token 与缓存命中率覆盖全部历史，活跃天数与连续天数按指定时区近 365 个自然日计算（今天尚未活跃时从昨天起算当前连续天数）。随时可取消勾选或点击「撤回主页」，已关闭链接立即返回 `404`（GitHub 等第三方可能缓存旧图，已下载副本无法远程撤回）。

</details>

---

## 预算告警、设备健康告警与定期报告

在左侧边栏 **管理 → 预算与通知**（未登录游客不可访问）中统一管理告警与定时推送：

- **6 类安全通知渠道**：通用 JSON Webhook（可选 HMAC-SHA256 签名）、Telegram Bot、飞书 / Lark 交互式卡片、企业微信群机器人、钉钉加签机器人、Discord 原生 Embeds。
- **预算进度条与阈值告警**：按个人 / 团队 / 全站配置日/周/月 Token 或 USD 成本预算（最多 5 档百分比阈值），在总览页实时渲染绿/琥珀/红进度条，同周期同档位去重推送。
- **定期用量摘要**：支持每日 / 每周 / 每月按本地时区定时推送汇总报告（含环比、缓存命中率、Top 3 工具与模型），支持随时点击「立即发送」预览。
- **设备健康监控**：支持个人与全站范围的设备离线/恢复通知，以及连续 2 轮采集异常告警（防瞬时文件锁抖动）。

<details>
<summary>展开：各通知渠道约束、告警规则与 SSRF / 隐私边界</summary>

#### 1. 通知渠道细节

- **通用 JSON Webhook**：以 `POST application/json` 推送事件（`test` / `budget.threshold` / `report.daily` / `report.weekly` / `report.monthly` / `device.offline` / `device.recovered` / `device.health_error` / `device.health_recovered`），附带 `X-TokenPulse-Event` 与 `X-TokenPulse-Timestamp`；配置 HMAC 密钥时附带 `X-TokenPulse-Signature: sha256=<hex>`（签名原文 `<timestamp>.<原始请求体>`）。
- **Telegram Bot**：固定通过官方 `https://api.telegram.org` 发送严格 HTML 转义后的结构化消息。
- **飞书 / Lark 自定义机器人**：仅允许官方 `open.feishu.cn` / `open.larksuite.com` 的 `/open-apis/bot/v2/hook/` 地址，支持可选签名校验密钥。
- **企业微信（WeCom）群机器人**：仅允许官方 `https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=<token>` 地址。
- **钉钉（DingTalk）自定义机器人**：仅允许官方 `https://oapi.dingtalk.com/robot/send?access_token=<token>` 地址，支持可选 `SEC...` HmacSHA256 加签。
- **Discord Webhook**：仅允许官方 `https://discord.com/api/webhooks/<id>/<token>`（或 `discordapp.com`）地址。
- 所有渠道密钥与原始 URL 均以隐藏字段存储，接口仅返回掩码地址与「已设密钥」标记，错误提示同样会剥离敏感信息。

#### 2. 预算、定期报告与设备健康规则

- **预算**：周期为每日 / 每周（周一起算）/ 每月，阈值须为 `1–200` 的整数（最多 5 档，默认 `80%, 100%`），单次跃过多档只推送最高档，全部发送失败时不推进水位并在下一轮自动重试。看板进度条按 `<80%` 绿色、`80%–99%` 琥珀色、`≥100%` 红色渲染。
- **定期报告**：支持汇总昨日 / 上周 / 上月（可选每月 `1–28` 日发送）；若 Hub 停机错过推送时刻，会在当前周期内下一轮自动补发，跨周期不再补发。消息中附带的看板链接取自 PocketBase `Settings -> Application -> Application URL`（回环地址、单标签主机名及 `127.1` 等非标准数字 IPv4 形式会自动省略）。
- **设备健康告警**：仅支持个人与全站（不开放团队作用域，避免跨成员暴露设备名），离线超时 `5–1440` 分钟（默认 `15` 分钟），持续采集异常（`shared_root_error`、连续上报失败 `>= 3` 次或工具 `read_error`/`parse_error`）需连续 2 轮存在才触发；超出允许时钟偏差的未来健康快照按未知处理，异常签名变化不会清除已激活告警的恢复状态。

#### 3. 隐私与 SSRF 防护

- 所有通知绝不包含 Prompt、AI 回复、项目哈希、会话哈希、成员姓名、邮箱、本地文件路径或原始堆栈；团队报告不列出成员排行。
- 默认在建连阶段按 DNS 解析后的真实 IP 拦截回环、内网、链路本地与云元数据地址，仅允许 HTTPS 且禁止重定向；推送到受信任内网（如内网 n8n）需显式设置 `TOKENPULSE_NOTIFY_ALLOW_PRIVATE=true`。后台评估间隔默认 `5m`（`TOKENPULSE_NOTIFY_INTERVAL`，范围 `1m–60m`）。

</details>

---

## 项目结构与本地开发

<details>
<summary>查看仓库目录结构</summary>

```text
tokenpulse/
├── hub/                  # Go + PocketBase 服务端（SQLite WAL + 鉴权 + 定价同步 + 通知告警 + 更新管理 + go:embed 前端）
│   ├── notify/           # 通用 Webhook（HMAC）、Telegram、飞书、企微、钉钉与 Discord 安全通知发送（SSRF 防护）
│   └── updates/          # Hub/Agent 版本检查、自更新与 Webhook 触发
├── agent/                # 纯 Go 探针（零依赖单二进制）
│   ├── adapters/         # 36 个插件化 AI 工具日志只读适配器 + 自定义 YAML/JSON 规则
│   ├── receiver/         # 可选本地被动接收器（OTLP /v1/metrics、/v1/traces、/v1/logs 与 /hook）
│   ├── store/            # 本地断点续传 Offset、文件指纹与断网缓存补传队列
│   ├── config/           # 仅当前用户可读写（POSIX 0600 / Windows 受保护 DACL）的配置文件与 AGENT_HOST_HOME / AGENT_SCAN_ROOTS 容器路径映射
│   ├── updater/          # 探针安全自更新与失败回滚
│   └── client/           # Hub 心跳与批量幂等上报客户端
├── shared/               # Hub 与 Agent 共享的协议 DTO 与脱敏校验逻辑
├── web/                  # React 19 + Vite 8 + TypeScript + Tailwind CSS v4 + ECharts 6 看板
├── docker/               # Dockerfile.hub & Dockerfile.agent（多阶段构建极简镜像）
├── scripts/              # install.sh & install.ps1（自动识别架构并注册系统服务）
└── .github/workflows/    # ci.yml、pr-lint.yml、security.yml、pages.yml 与 release.yml（多架构镜像 + GoReleaser）
```

</details>

```bash
# Go 代码格式化、静态检查与竞态单元测试（shared / hub / agent）
gofmt -w ./shared ./hub ./agent
go vet ./...
go test -race -count=1 ./shared/... ./hub/... ./agent/...

# 前端类型检查、单元测试与生产构建
cd web && npm ci && npm run typecheck && npm test && npm run build && npm run build:demo && cd ..

# 编译内嵌前端的 Hub 单二进制与 Agent 二进制（build-hub 已自动触发 build-web）
make build-hub
make build-agent
./bin/tokenpulse-hub serve --http=0.0.0.0:8090
```

推送 `v*` 标签即可触发 [.github/workflows/release.yml](./.github/workflows/release.yml)，自动构建 `linux/amd64` + `linux/arm64` 镜像至 GHCR 并通过 GoReleaser 发布各平台二进制：

```bash
git tag v0.5.4 && git push origin v0.5.4
```

---

## 参与贡献与反馈

TokenPulse 仍在快速演进中，欢迎提交 Issue 反馈问题、补充新工具适配器或参与 PR 共建：

- 贡献流程与提交规范：[CONTRIBUTING.md](./CONTRIBUTING.md)
- AI 编程代理与开发约束指南：[AGENTS.md](./AGENTS.md)
- 安全漏洞报告规范：[SECURITY.md](./SECURITY.md)

## 开源协议

本项目基于 [MIT License](./LICENSE) 开源。
