<div align="center">

<img src="./web/public/icon-192.png" alt="TokenPulse" width="76" height="76" />

# TokenPulse

**Lightweight, Self-Hosted AI Coding Token Telemetry Platform**

100% read-only collection across multiple devices and **37 AI coding tools** — unifying token usage, equivalent API cost, and cache efficiency in a single binary or container.

[简体中文](./README.md) | English

[![Live Demo](https://img.shields.io/badge/Live%20Demo-Try%20Now-10b981?style=flat&logo=githubpages&logoColor=white)](https://tjredwolf.github.io/tokenpulse/)
[![Release](https://img.shields.io/github/v/release/TJRedwolf/tokenpulse?style=flat&color=0ea5e9)](https://github.com/TJRedwolf/tokenpulse/releases)
[![Tools](https://img.shields.io/badge/AI%20Tools-37%20Built--in-8b5cf6?style=flat)](#supported-ai-tools--extensions)
[![License](https://img.shields.io/github/license/TJRedwolf/tokenpulse?style=flat&color=64748b)](./LICENSE)

[Preview](#preview) · [Why TokenPulse](#why-tokenpulse) · [Quick Start](#quick-start-in-3-minutes) · [37 Supported Tools](#supported-ai-tools--extensions) · [Dynamic Cards](#public-profiles-and-dynamic-cards) · [Alerts & Reports](#budget-alerts-device-health-alerts--scheduled-reports)

</div>

---

## Preview

> Want to try it first? Open the [interactive live demo](https://tjredwolf.github.io/tokenpulse/) (client-side mock data, auto-signed in as admin; sign out in the sidebar to preview guest mode — credentials `demo` / `demo`).

<table>
  <tr>
    <td width="50%" align="center">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./docs/screenshots/en/overview-dark.png">
        <source media="(prefers-color-scheme: light)" srcset="./docs/screenshots/en/overview-light.png">
        <img src="./docs/screenshots/en/overview-dark.png" alt="TokenPulse Overview Dashboard" width="100%">
      </picture>
      <sub><b>Overview Dashboard</b> (auto dark / light theme · cost breakdown · budget progress · 24h burn sparkline)</sub>
    </td>
    <td width="50%" align="center">
      <img src="./docs/screenshots/en/analytics-dark.png" alt="TokenPulse Cache & Cost Analytics" width="100%">
      <sub><b>Deep Analytics</b> (cache &amp; cost efficiency · 7×24 usage rhythm · Tool × Model attribution)</sub>
    </td>
  </tr>
</table>

<details>
<summary>More previews (Light theme / Connected devices / ⌘K &amp; Management pages)</summary>

<table>
  <tr>
    <td width="50%" align="center">
      <img src="./docs/screenshots/en/overview-light.png" alt="TokenPulse Light Theme Overview" width="100%">
      <sub>Light Theme Overview</sub>
    </td>
    <td width="50%" align="center">
      <img src="./docs/screenshots/en/devices-dark.png" alt="TokenPulse Connected Devices" width="100%">
      <sub>Connected Devices, 24h Sparklines &amp; Redacted Collection Health</sub>
    </td>
  </tr>
  <tr>
    <td colspan="2" align="center">
      <img src="./docs/screenshots/en/manage-dark.png" alt="TokenPulse Command Palette and Management Pages" width="100%">
      <sub>⌘K / Ctrl+K Quick Jump · Budgets &amp; Alerts · Model Pricing · Profile &amp; Dynamic Cards</sub>
    </td>
  </tr>
</table>

</details>

---

## Why TokenPulse

Switching between Claude Code, Codex, Cursor, Antigravity, and OpenCode across a MacBook, a Linux devbox, and cloud VPSes makes it hard to know **how many tokens you actually burned, what the equivalent API bill looks like, and how much prompt caching saved you**.

Inspired by Beszel's **Hub + Agent** architecture, TokenPulse aggregates everything into a single self-hosted dashboard without touching your network stack or tool configs:

| Pillar | What It Means |
| --- | --- |
| **100% Read-Only & Non-Intrusive** | Never proxies or intercepts API traffic and never modifies any AI tool config files; third-party SQLite logs are opened strictly read-only (`mode=ro`). |
| **Privacy-First Anonymization** | Prompts, assistant responses, source code, and API keys are never read or transmitted. Only timestamps, tool/model names, token counts, and one-way SHA-256 project/session hashes leave your machine. |
| **37 AI Tools Out of the Box** | 36 built-in read-only local adapters cover 37 CLI & IDE coding tools, plus declarative YAML/JSON rules and an optional passive local OTLP / Hook receiver. |
| **True Cost & Cache Attribution** | Automatically syncs LiteLLM pricing (with manual overrides & live 7-currency FX) and defaults Token Split to **estimated cost** across input / output / cache read / cache write so you immediately spot real bill drivers and cache savings. |
| **Effortless Self-Hosting** | Hub ships as a single static binary (embedded React UI + SQLite WAL) or single container; Agent runs as a zero-dependency binary (Linux / macOS / Windows) or read-only Docker container with remote self-updates. |

---

## Core Capabilities

- **Multi-Dimensional Interactive Dashboard**: Collapsible sidebar, sticky command bar, `⌘K` / `Ctrl+K` quick-jump palette, 12-column Bento grid (with mobile bottom nav), KPI cards with period deltas and sparklines, Token/Cost trend charts (by token split, tool, model, or family, with one-click Hide Cache), click-to-drill-down + Shift multi-select filters, URL-synced state, local timezone aggregation, live FX display conversion (USD/CNY/EUR/JPY/GBP/HKD/TWD), CSV/JSON export, EN/ZH localization, and dark/light themes.
- **Deep Efficiency & Usage Rhythm**: 5-tier semantic cache hit rate color scale, non-cached vs. total input:output ratio comparisons, 7×24 weekday & hour-of-day rhythm heatmap, Tool × Model cross-attribution (Matrix / Ranking views, Model / Family granularity, Cost / Tokens / Cache Hit heat scales, noise thresholds, and hover breakdown popovers), plus a 365-day activity heatmap & streak tracker accelerated by hourly rollups.
- **Multi-Device Fleet & Team Views**: Device summary strip, status filters, grid/list views, 24h per-device sparklines, redacted collection health summaries, device token rotation, and disable/enable without losing history. Supports personal views and opt-in team aggregation (`team_group` + `share_team_view`), locks public signup by default (`TOKENPULSE_ALLOW_SIGNUP=false`), and optionally offers a redacted public read-only dashboard (`TOKENPULSE_PUBLIC_READONLY=true`).
- **[Budget Alerts, Device Health & Scheduled Reports](#budget-alerts-device-health-alerts--scheduled-reports)**: Daily/weekly/monthly token or USD cost budgets across personal, team, or global scopes with live dashboard progress bars and deduplicated threshold alerts, device offline & persistent collection health alerts, and daily/weekly/monthly usage digests via 6 channels (Webhook+HMAC, Telegram, Feishu/Lark, WeCom, DingTalk, Discord) with SSRF protection enabled by default.
- **[Public Profiles & Dynamic SVG Cards](#public-profiles-and-dynamic-cards)**: 7 card types × 6 dual-mode skins for embedding in GitHub profile READMEs or blogs, or exporting static SVG / 2x PNG locally. Sharing is off by default.
- **Automatic Pricing & Remote Self-Updates**: Periodic ETag-based LiteLLM pricing sync with built-in fallback rates and admin overrides, plus Hub/Agent version checks, rollback-safe binary self-updates, and Watchtower/Webhook container upgrades.

---

## Quick Start in 3 Minutes

### Step 1: Launch the Hub Server (Docker Compose)

```bash
# Option 1: Hub + Watchtower sidecar (enables one-click Web updates; requires a random token)
echo "TOKENPULSE_UPDATER_WEBHOOK_TOKEN=$(openssl rand -hex 32)" >> .env
docker compose -f docker-compose.yml -f docker-compose.watchtower.yml pull
docker compose -f docker-compose.yml -f docker-compose.watchtower.yml up -d

# Option 2: Hub only (least privilege; update manually, no token needed)
docker compose pull tokenpulse-hub && docker compose up -d tokenpulse-hub
```

Pulls prebuilt multi-arch images (`linux/amd64` + `linux/arm64`) from GHCR by default to avoid heavy compilation on small VPSes. To build locally from source instead, uncomment `build:` in `docker-compose.yml` and run `docker compose up -d --build`.

Compose publishes port 8090 via `${TOKENPULSE_BIND_ADDR:-0.0.0.0}:8090:8090` (set `TOKENPULSE_BIND_ADDR=127.0.0.1` behind a reverse proxy). Visit `http://localhost:8090`; data persists in the `pb_data` volume.

> [!IMPORTANT]
> **First-Time Admin Setup**: Public self-registration is locked by default (`TOKENPULSE_ALLOW_SIGNUP=false`). After first start, open the PocketBase Admin UI at `http://localhost:8090/_/` to create a superuser (or check the startup logs for the setup link), then create an admin record (`role=admin`) in the `users` collection. Sign in at `http://localhost:8090` and click **Add Device** to copy pre-filled install commands.

### Step 2: Deploy the Read-Only Agent

Open **Add Device** in the dashboard to generate a ready-to-run command with your device token pre-filled (the Docker Hub image pre-packages `/install.sh`, `/install.ps1`, and `/downloads/{version}/{file}`; standalone binary Hubs require `scripts/` and `downloads/` in the working directory), or install directly:

**Option A: One-Line Installer (Linux / macOS / Windows)**

```bash
# Linux / macOS (auto-detects architecture and registers systemd / launchd; pass --uninstall to remove)
curl -fsSL https://raw.githubusercontent.com/TJRedwolf/tokenpulse/main/scripts/install.sh | bash -s -- \
  --url https://your-hub.example \
  --token <DEVICE_TOKEN> \
  --name my-macbook
```

```powershell
# Windows PowerShell (supports -Uninstall)
irm https://raw.githubusercontent.com/TJRedwolf/tokenpulse/main/scripts/install.ps1 | iex
Install-TokenPulseAgent -Url "https://your-hub.example" -Token "<DEVICE_TOKEN>" -Name "my-windows-pc"
```

> Note: Agent self-updates require an HTTPS Hub or a loopback HTTP address. Remote HTTP Hubs still receive usage reports normally.

**Option B: Read-Only Docker Mount**

Mount the host home directory as `:ro` via `AGENT_HOST_HOME` to auto-discover all built-in AI tool logs, and persist checkpoints/retry queue in `agent_state:/var/lib/tokenpulse` (use `AGENT_SCAN_ROOTS` if you prefer per-tool least-privilege mounts):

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
<summary>Expand: Agent CLI subcommands, token rotation, environment variables &amp; retention notes</summary>

#### Agent CLI Subcommands

```bash
tokenpulse-agent detect [--verbose] [--json] [--tool <name>]   # Detect installed AI tools and readable log files
tokenpulse-agent diagnose --dry-run [--tool <name>]            # Read-only collection preview (no state written, no uploads)
tokenpulse-agent diagnose --sample <log-file>                  # Print strictly redacted JSON/JSONL key schema (zero raw strings)
tokenpulse-agent run                                           # Start continuous collection and reporting
tokenpulse-agent status                                        # Show connectivity, today's uploads, and offline queue
tokenpulse-agent version                                       # Print agent version
```

#### Token Rotation & Shared Scan Roots

- **Rotating a device token**: Upgrade both Hub and Agent, wait for one successful heartbeat with the original token, then rotate and update config. The same device on the same Hub keeps its checkpoints and offline queue. If the Agent cannot confirm the original device after a credential change, it preserves state and pauses uploads. Use a separate `TOKENPULSE_STATE_PATH` when switching devices or Hubs.
- **Shared scan roots**: Under global `AGENT_SCAN_ROOTS`, the first built-in adapter to extract usage owns that log. Use `scan_roots.by_tool` to assign compatible formats to a known tool.

#### Common Environment Variables (see [.env.example](./.env.example) for the full reference)

| Scope | Variable | Description |
| --- | --- | --- |
| Hub | `TOKENPULSE_BIND_ADDR` | Compose host bind address (default `0.0.0.0`) |
| Hub | `TOKENPULSE_ALLOW_SIGNUP` | Enable public `users` self-registration (default `false`) |
| Hub | `TOKENPULSE_PUBLIC_READONLY` | Allow unauthenticated read-only dashboard access (default `false`) |
| Hub | `TOKENPULSE_RETENTION_DAYS` | Days to retain raw `usage_records` (`0` = keep forever; hourly rollups preserved) |
| Hub | `TOKENPULSE_RATE_LIMIT` | Enable built-in API rate limiting (default `true`) |
| Hub | `TOKENPULSE_PRICING_URL` / `TOKENPULSE_PRICING_SYNC` | Override LiteLLM pricing source or disable auto-sync |
| Hub | `TOKENPULSE_FX_RATES` | Optional display exchange rates (e.g. `CNY=7.25,EUR=0.92`, UI display only) |
| Hub | `TOKENPULSE_NOTIFY_INTERVAL` | Budget alert & scheduled report evaluation interval (default `5m`, range `1m`–`60m`) |
| Hub | `TOKENPULSE_NOTIFY_ALLOW_PRIVATE` | Allow private/loopback/HTTP webhook destinations (default `false`) |
| Hub | `TOKENPULSE_UPDATER_WEBHOOK_URL` / `TOKENPULSE_UPDATER_WEBHOOK_TOKEN` | Watchtower or custom updater settings (Docker internal network only; no hardcoded default token) |
| Hub | `TOKENPULSE_UPDATE_CHECK` / `TOKENPULSE_GITHUB_TOKEN` | Version check toggle and optional GitHub API token |
| Agent | `TOKENPULSE_DISABLED_TOOLS` | Comma-separated built-in adapter names to disable |
| Agent | `TOKENPULSE_LISTEN` / `TOKENPULSE_RECEIVER_TOKEN` | Passive OTLP/Hook receiver address and optional auth token |
| Agent | `TOKENPULSE_TLS_CA_FILE` / `TOKENPULSE_PROXY_URL` | Custom CA certificate bundle or explicit HTTP proxy URL |
| Agent | `TOKENPULSE_LOG_LEVEL` | Log level: `debug`, `info`, `warn`, `error` |

#### Usage Accounting & Retention

- With retention enabled, All Time and the heatmap include hourly archives, while project rankings use only retained records. Archived entries map to local dates from the start of the UTC hour, so fractional-hour time zones may see minor midnight boundary shifts. All retained usage costs are calculated uniformly from the Hub pricing table (manual overrides > LiteLLM > built-in fallback), while raw device-reported prices are preserved separately and excluded from billing; manual price edits and LiteLLM price updates recalculate affected retained records without altering archived hourly rollups; interrupted or cancelled recalculations resume on the next sync.
- When pruning records, the Hub retains per-device deduplication keys until the device is deleted. Retries never double-count and late arrivals still count; keys pruned prior to upgrading cannot be reconstructed from hourly rollups.
- OTLP `/v1/metrics` records each sample by metric stream and token category. When input, output, or other categories arrive separately, record counts reflect samples rather than requests.

</details>

---

## Supported AI Tools & Extensions

**36 built-in** read-only local adapters covering **37 AI coding tools** (never reading prompts or assistant responses):

| Category | Supported Tools |
| --- | --- |
| **CLI & Terminal Agents (26)** | `claude-code`, `codex`, `gemini-cli`, `opencode`, `openclaw`, `copilot`, `kimi`, `codebuddy`, `workbuddy`, `deepseek-harness`, `codefuse`, `qoder`, `grok`, `goose`, `zcode`, `pi`, `omp`, `craft`, `droid`, `devin`, `minimax-code`, `stepcode`, `dim`, `liveagent`, `openmausbot`, `hermes` |
| **IDEs, Desktop Apps & Extensions (11)** | `cursor`, `cline`, `roo-code`, `kilocode`, `zed`, `kiro`, `antigravity`, `raft`, `cindy`, `alma`, `catpaw` |
| **Custom Rules & Passive Receiver** | Declarative YAML/JSON log rules plus an optional passive local HTTP receiver (`--listen 127.0.0.1:4318`) supporting OTLP `/v1/metrics` (JSON & Protobuf), `/v1/traces`, `/v1/logs`, batch `/hook`, gzip, `/healthz`, and optional `TOKENPULSE_RECEIVER_TOKEN` auth |

<details>
<summary>Accuracy disclaimer (read-only local log collection trade-offs)</summary>

Because TokenPulse uses **100% read-only local log collection** (never proxying or intercepting API traffic), **collected totals may have minor discrepancies compared with actual API usage or tool-internal aggregates — an inherent trade-off of this collection method**:

- **Calls omitted from message-level logs**: Background or auxiliary requests in some tools (such as auto-titling or compaction/summarization) and tiny/empty-output protocol requests billed by the gateway without client logging (e.g., some WebSocket keepalive or empty responses) may only appear in internal counters or provider bills;
- **Client retries after disconnects/timeouts**: During network glitches or mid-stream drops, an upstream gateway may finish generating, bill, and cache the initial request while the client never receives a complete response or persists it locally; when the client retries and hits that cache, local logs typically record only the successful retry whereas the gateway bills both attempts (TokenPulse's own failed `ingest` batches are queued offline and retried without losing locally logged records);
- **Anti-double-counting & log pruning**: When forked sessions or subagents inherit parent cumulative totals, the agent favors incremental deduplication to avoid double-counting; similarly, if a tool deletes or trims older local logs, missing history cannot be reconstructed from read-only files alone;
- **Tool schema & version differences**: Local log formats and completeness vary across tools, OSes, and versions, and some versions may not persist usable counts locally (e.g., newer Cursor / Grok Build writes zero counts locally, Qoder built-in models require `QODER_EXPOSE_TOKEN_USAGE`, and some tools only persist cumulative session totals).

Treat provider billing as the source of truth; for tools without local token logs, use the OTLP / Hook receiver instead. Selected log path conventions and field semantics reference [`yetone/magpie`](https://github.com/yetone/magpie).

</details>

---

## Public Profiles and Dynamic Cards

Embed your AI coding overview, 30-day trend, top tools/models, or 365-day activity heatmap in a GitHub profile README or blog. **Sharing is off by default** — export static SVGs / 2x PNGs for private Hubs, or publish a live profile independently (**no need to enable `TOKENPULSE_PUBLIC_READONLY`**).

Sign in and open **Manage → Profile & cards** in the sidebar (or **More** on mobile) to customize themes and copy ready-to-paste snippets:

```html
<!-- Theme-adaptive embed that follows GitHub light/dark mode automatically -->
<a href="https://pulse.example.com/u/demo?locale=en&amp;skin=github">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://pulse.example.com/u/demo/overview.svg?locale=en&amp;theme=dark&amp;skin=github">
    <source media="(prefers-color-scheme: light)" srcset="https://pulse.example.com/u/demo/overview.svg?locale=en&amp;theme=light&amp;skin=github">
    <img src="https://pulse.example.com/u/demo/overview.svg?locale=en&amp;skin=github" alt="TokenPulse overview" width="100%">
  </picture>
</a>
```

```markdown
<!-- Compact Markdown embeds -->
[![TokenPulse badge](https://pulse.example.com/u/demo/badge.svg?locale=en&metric=tokens)](https://pulse.example.com/u/demo?locale=en)
[![Usage overview](https://pulse.example.com/u/demo/overview.svg?locale=en&skin=github)](https://pulse.example.com/u/demo?locale=en&skin=github)
[![Top tools](https://pulse.example.com/u/demo/tools.svg?locale=en&hide_border=1&bg=transparent)](https://pulse.example.com/u/demo?locale=en)
```

<details>
<summary>Expand: all 7 card types, appearance query params, publishing &amp; metric rules</summary>

1. **Configure Public Profile**: Open **Public profile**, choose a handle (3–32 lowercase letters, digits, `_` or `-`, starting with a letter or digit), and set your reporting timezone. Display name, bio, and `https://` website / GitHub link are optional.
2. **Choose Any Combination of Cards**:
   - `overview.svg` (**Overview** — all-in-one Bento card with KPIs, 30d trend, token composition, top tools, and 365-day activity strip)
   - `stats.svg` (**Stats** — all-time totals, composition, and cache hit rate)
   - `heatmap.svg` (**Activity map**) / `trend.svg` (**30d trend** with 7-day moving average)
   - `tools.svg` (**Top tools**) / `models.svg` (**Top models**)
   - `badge.svg` (**Badge** with `metric=tokens|30d|streak|active`)
   - Pick a fixed period (`All time` / `Last 365 days` / `Last 30 days`) for overview/tools/models, and optionally opt in to displaying estimated USD cost on Stats and Overview (off by default, requires confirmation). Review the visitor preview and click **Publish profile → Confirm publication**.
3. **Appearance Parameters**: Supports `locale=zh|en`, `theme=auto|light|dark`, 6 dual-mode skins `skin=default|github|tokyo|dracula|nord|catppuccin`, `accent=<6-hex>`, `compact=1`, `hide_border=1`, and `bg=transparent`. Full cards use a unified `760px` base width and scale proportionally; badges size to content.
4. **Reverse Proxy & Privacy**: Only expose `/u/` to public visitors (never management APIs), and configure PocketBase Trusted Proxy headers (`Settings -> Application -> User IP proxy headers`) so `/u/` visitors do not share a loopback rate-limit bucket. Cards include only your personal totals and exclude account email, devices, projects, sessions, and team data.
5. **Metrics & Unpublishing**: Overview/Stats cover all-time totals and last-365-day active/streak counts in your reporting timezone (if today has no usage yet, the current streak starts yesterday). Unpublish anytime to return `404` immediately while keeping your settings (third-party caches like GitHub Camo and downloaded files cannot be remotely revoked).

</details>

---

## Budget Alerts, Device Health Alerts & Scheduled Reports

Manage channels, budgets, reports, and device health alerts in **Manage → Budgets & Alerts** (inaccessible to unauthenticated guests):

- **6 Secure Notification Channels**: Generic JSON Webhook (optional HMAC-SHA256), Telegram Bot, Feishu / Lark interactive cards, WeCom Markdown bots, DingTalk signed bots, and Discord native Embeds.
- **Live Budget Progress & Threshold Alerts**: Daily/weekly/monthly token or USD cost budgets across personal, team, or global scopes (up to 5 thresholds), rendered as live emerald/amber/red progress bars below Overview KPIs with per-period deduplication.
- **Scheduled Usage Digests**: Daily, weekly, or monthly reports in your timezone with deltas, cache hit rate, and Top 3 tools/models — plus one-click **Send Now** previews.
- **Device Health Monitoring**: Personal and global offline/recovery alerts plus 2-cycle persistent collection error alerting (preventing transient file-lock noise).

<details>
<summary>Expand: channel restrictions, alert rules &amp; SSRF / privacy boundaries</summary>

#### 1. Notification Channels

- **Generic JSON Webhook**: Sends `POST application/json` events (`test`, `budget.threshold`, `report.daily`, `report.weekly`, `report.monthly`, `device.offline`, `device.recovered`, `device.health_error`, `device.health_recovered`) with `X-TokenPulse-Event` and `X-TokenPulse-Timestamp`; when an HMAC secret is set, `X-TokenPulse-Signature: sha256=<hex>` signs `<timestamp>.<raw_body>`.
- **Telegram Bot**: Uses the fixed `https://api.telegram.org` endpoint with strictly HTML-escaped rich formatting.
- **Feishu / Lark Custom Bot**: Restricted to official `open.feishu.cn` / `open.larksuite.com` `/open-apis/bot/v2/hook/` URLs with optional signing secret.
- **WeCom Bot**: Restricted to `https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=<token>`.
- **DingTalk Custom Bot**: Restricted to `https://oapi.dingtalk.com/robot/send?access_token=<token>` with optional `SEC...` HmacSHA256 signing.
- **Discord Webhook**: Restricted to `https://discord.com/api/webhooks/<id>/<token>` (or `discordapp.com`).
- Secrets and raw webhook URLs live in hidden PocketBase fields, never appear in API responses (only masked URLs + `secret_set`), and are stripped from error messages.

#### 2. Budgets, Reports & Device Health Rules

- **Budgets**: Track daily, weekly (Monday start), or monthly tokens or estimated USD cost with up to 5 integer thresholds (`1–200`, default `80%, 100%`). Crossing multiple thresholds in a single pass sends only the highest level; failed deliveries retry on the next evaluation tick.
- **Scheduled Reports**: Summarize yesterday, last week, or last month (configurable send day `1–28`). Missed runs backfill once within the same period and skip once the next period starts. Dashboard links read PocketBase `Settings -> Application -> Application URL` (loopback, single-label, and non-standard numeric IPv4 hostnames such as `127.1` are omitted).
- **Device Health Alerts**: Personal and global scopes only (`team` scope is disallowed so hostnames are never exposed across members). Configurable offline timeout (`5–1440` min, default `15`) and persistent collection error monitoring (`shared_root_error`, `upload_failures >= 3`, or tool `read_error`/`parse_error` across 2 consecutive ticks). Future health snapshots beyond the allowed clock skew are treated as unknown, and anomaly signature changes do not discard the recovery state of an active alert.

#### 3. Privacy & SSRF Protection

- Notifications never include prompts, assistant responses, project/session hashes, member names, emails, local file paths, or raw error stacks; team reports omit per-member rankings.
- Dial-time IP validation blocks loopback, private, link-local, multicast, CGNAT, and cloud metadata addresses, requires HTTPS, and disables redirects by default. Set `TOKENPULSE_NOTIFY_ALLOW_PRIVATE=true` only for trusted internal endpoints (e.g. LAN n8n). Evaluation interval defaults to `5m` (`TOKENPULSE_NOTIFY_INTERVAL`, range `1m–60m`).

</details>

---

## Project Layout & Local Development

<details>
<summary>View repository structure</summary>

```text
tokenpulse/
├── hub/                  # Go + PocketBase server (SQLite WAL, auth, pricing sync, notifications, updates, go:embed UI)
│   ├── notify/           # Safe notification sender for Webhook (HMAC), Telegram, Feishu, WeCom, DingTalk & Discord (SSRF-protected)
│   └── updates/          # Hub/Agent version check, self-update, and webhook triggers
├── agent/                # Pure Go read-only agent (zero-dependency single binary)
│   ├── adapters/         # 36 pluggable read-only AI tool log adapters + declarative YAML/JSON rules
│   ├── receiver/         # Optional passive local receiver (OTLP /v1/metrics, /v1/traces, /v1/logs, /hook)
│   ├── store/            # Persistent resume offsets, file fingerprints, and offline retry queue
│   ├── config/           # Owner-only config (POSIX 0600 / Windows protected DACL) & AGENT_HOST_HOME / AGENT_SCAN_ROOTS path mapping
│   ├── updater/          # Safe agent self-update with rollback on restart failure
│   └── client/           # Hub heartbeat & idempotent batch ingest client
├── shared/               # Shared protocol DTOs and privacy validation
├── web/                  # React 19 + Vite 8 + TypeScript + Tailwind CSS v4 + ECharts 6 dashboard
├── docker/               # Multi-stage Dockerfiles (Dockerfile.hub & Dockerfile.agent)
├── scripts/              # Cross-platform installers (install.sh & install.ps1)
└── .github/workflows/    # ci.yml, pr-lint.yml, security.yml, pages.yml, and release.yml (GHCR + GoReleaser)
```

</details>

```bash
# Format, vet, and run Go tests with race detector (shared / hub / agent)
gofmt -w ./shared ./hub ./agent
go vet ./...
go test -race -count=1 ./shared/... ./hub/... ./agent/...

# Frontend typecheck, unit tests, and production build
cd web && npm ci && npm run typecheck && npm test && npm run build && npm run build:demo && cd ..

# Build Hub (with embedded frontend; build-hub runs build-web automatically) and Agent binaries
make build-hub
make build-agent
./bin/tokenpulse-hub serve --http=0.0.0.0:8090
```

Push a `v*` tag to trigger [.github/workflows/release.yml](./.github/workflows/release.yml) for multi-arch GHCR Docker images (`linux/amd64` + `linux/arm64`) and GoReleaser cross-platform binaries:

```bash
git tag v0.5.4 && git push origin v0.5.4
```

---

## Contributing & Feedback

TokenPulse is actively evolving — bug reports, new AI tool adapters, and pull requests are very welcome:

- Contribution guidelines & commit conventions: [CONTRIBUTING.md](./CONTRIBUTING.md)
- AI coding agent & architecture guide: [AGENTS.md](./AGENTS.md)
- Security policy: [SECURITY.md](./SECURITY.md)

## License

This project is open-sourced under the [MIT License](./LICENSE).
