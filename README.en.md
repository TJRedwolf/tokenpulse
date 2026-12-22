# TokenPulse

[简体中文](./README.md) | English

**TokenPulse** is a lightweight, self-hosted AI usage monitoring platform (inspired by Beszel's Hub + Agent architecture) that collects token consumption across multiple devices via 100% read-only agents, supporting both personal multi-device tracking and team-wide aggregation.

> [!NOTE]
> This project is still in its early stages and may have bugs or rough edges. Issues and PRs are very welcome!

<table>
  <tr>
    <td width="50%" align="center">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./docs/screenshots/en/overview-dark.png">
        <source media="(prefers-color-scheme: light)" srcset="./docs/screenshots/en/overview-light.png">
        <img src="./docs/screenshots/en/overview-dark.png" alt="TokenPulse Overview Dashboard" width="100%">
      </picture>
      <sub>Overview Dashboard (auto dark / light theme, budget progress &amp; 24h burn sparkline)</sub>
    </td>
    <td width="50%" align="center">
      <img src="./docs/screenshots/en/analytics-dark.png" alt="TokenPulse Cache & Cost Analytics" width="100%">
      <sub>Cache &amp; Cost Efficiency + 7×24 Usage Rhythm</sub>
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
      <sub>Connected Devices, 24h Sparklines &amp; Redacted Health Status</sub>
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

## Core Principles

- **100% Read-Only & Non-Intrusive**: The agent never proxies or intercepts traffic and never modifies any AI tool configuration files.
- **Privacy-First Anonymization**: Prompts, AI responses, source code, and API keys are never read or transmitted. Only anonymized metadata (timestamps, device ID, tool, model, token counts, and one-way SHA-256 project/session hashes) is reported.
- **Simple Self-Hosting**: The Hub runs as a single static binary (with an embedded React UI) or a single container; the Agent supports single-binary (Linux / macOS / Windows) and read-only Docker deployment.

---

## Key Features

- **Multi-Dimensional SQL Dashboard**: Collapsible sidebar navigation, sticky command bar with active filter chips, `⌘K` / `Ctrl+K` quick-jump command palette, 12-column Bento layout, and mobile bottom navigation; includes KPI cards with period deltas and sparklines, token/cost trend charts (switchable across token split, by-tool, by-model, and by-family views with Tokens / estimated Cost toggles and one-click Hide Cache), token split donut (defaults to estimated cost breakdown to surface real billing drivers, with Tokens toggle and Hide Cache Read), interactive tool/model/device/member breakdown charts (click-to-drill-down + Shift multi-select filtering), cache & cost efficiency insights (5-tier semantic cache hit color scale and non-cached vs. total input:output ratios), 7×24 weekday & hour-of-day usage rhythm analysis, Tool × Model cross-attribution (Matrix / Ranking views, Model / Family granularity, 5-tier heat scales across Cost / Tokens / Cache Hit Rate, noise thresholds, and hover token/cost breakdown popovers), an upgraded Devices view (summary strip, status filters, grid/list toggle, 24h per-device sparklines, and owner/admin-only redacted collection health summaries), 365-day activity heatmap with streak stats (accelerated by hourly rollups), local timezone aggregation, multi-currency display conversion (USD/CNY/EUR/JPY/GBP/HKD/TWD with live FX sync), CSV/JSON report export, URL-synced filters and pages, English/Chinese localization, and dark/light themes.
- **Personal/Team Views & RBAC**: Supports team aggregation via `team_group` and `share_team_view` (toggleable from the sidebar account menu); supports device token rotation and disable/enable without losing historical usage; public self-registration is locked by default (`TOKENPULSE_ALLOW_SIGNUP=false`).
- **[Budget Alerts & Scheduled Reports](#budget-alerts--scheduled-reports)**: Configure daily, weekly, or monthly token or USD cost budgets for personal, team, or global (admin-only) scopes with live dashboard progress bars and deduplicated threshold alerts, plus automated daily/weekly usage digests via Generic JSON Webhook (optional HMAC-SHA256), Telegram Bot, or Feishu / Lark bots with SSRF protection enabled by default.
- **[Public profiles and dynamic cards](#public-profiles-and-dynamic-cards)**: Embed personal usage stats or a yearly activity map in a GitHub profile or blog, or download static SVGs. Sharing is off by default.
- **Automatic Pricing & Overrides**: Periodically syncs LiteLLM's model pricing manifest via ETag (with built-in fallback rates and manual sync trigger), and supports admin-configured custom models, overrides, and reset-to-default.
- **Version Checks & Remote Self-Update**: Supports Hub and Agent version checks as well as binary self-update and webhook-triggered upgrades.
- **One-Click Device Onboarding**: The Docker Hub image pre-packages `/install.sh`, `/install.ps1`, and `/downloads/{version}/{file}` (standalone binary deployments require `scripts/` and `downloads/` in the working directory); the dashboard's **Add Device** modal generates ready-to-run one-line install commands and Docker Compose snippets with the device token pre-filled.

---

## Repository Layout

```text
tokenpulse/
├── hub/                  # Go + PocketBase server (SQLite WAL, auth, pricing sync, notifications, updates, go:embed UI)
│   ├── notify/           # Safe notification sender for Webhook (HMAC), Telegram, and Feishu (SSRF-protected)
│   └── updates/          # Hub/Agent version check, self-update, and webhook triggers
├── agent/                # Pure Go read-only agent (zero-dependency single binary)
│   ├── adapters/         # Pluggable read-only AI tool log adapters + declarative YAML/JSON rules
│   ├── receiver/         # Optional passive local receiver (OTLP /v1/metrics and lightweight /hook)
│   ├── store/            # Persistent resume offsets and offline retry queue
│   ├── config/           # 0600-permission config & AGENT_HOST_HOME / AGENT_SCAN_ROOTS path mapping
│   ├── updater/          # Safe agent self-update with rollback on restart failure
│   └── client/           # Hub heartbeat & idempotent batch ingest client
├── shared/               # Shared protocol DTOs and privacy validation
├── web/                  # React + Vite + TypeScript + Tailwind CSS + ECharts dashboard
├── docker/               # Multi-stage Dockerfiles (Dockerfile.hub & Dockerfile.agent)
├── scripts/              # Cross-platform installers (install.sh & install.ps1)
└── .github/workflows/    # ci.yml, pr-lint.yml, security.yml, and release.yml (GHCR + GoReleaser)
```

---

## Supported AI Tools & Extensions

**36 built-in** read-only local adapters covering **37 AI coding tools** (never reading prompts or assistant responses):

- **CLI & Terminal Agents**: `claude-code`, `codex`, `gemini-cli`, `opencode`, `openclaw`, `copilot`, `kimi`, `codebuddy`, `workbuddy`, `deepseek-harness`, `codefuse`, `qoder`, `grok`, `goose`, `zcode`, `pi`, `omp`, `craft`, `droid`, `devin`, `minimax-code`, `stepcode`, `dim`, `liveagent`, `openmausbot`, `hermes`
- **IDEs, Desktop Apps & Extensions**: `cursor`, `cline`, `roo-code`, `kilocode`, `zed`, `kiro`, `antigravity`, `raft`, `cindy`, `alma`, `catpaw`
- **Custom Rules & Passive Receiver**: Declarative YAML/JSON log rules and an optional passive local HTTP receiver (`--listen 127.0.0.1:4318`) supporting OTLP `/v1/metrics` (JSON & Protobuf), `/v1/traces`, `/v1/logs`, batch `/hook`, gzip, `/healthz`, and optional `TOKENPULSE_RECEIVER_TOKEN` auth.

> [!NOTE]
> **Accuracy Disclaimer**: Because TokenPulse uses **100% read-only local log collection** (never proxying or intercepting API traffic), **collected totals may have minor discrepancies compared with actual API usage or tool-internal aggregates — an inherent trade-off of this collection method**:
> - **Calls omitted from message-level logs**: Background or auxiliary requests in some tools (such as auto-titling, compaction/summarization, or failed retries) may only be reflected in internal counters rather than per-message log entries;
> - **Anti-double-counting & log pruning**: When forked sessions or subagents inherit parent cumulative totals, the agent favors incremental deduplication to avoid double-counting; similarly, if a tool deletes or trims older local logs, missing history cannot be reconstructed from read-only files alone;
> - **Tool schema & version differences**: Local log formats and completeness vary across tools, OSes, and versions, and some versions may not persist usable counts locally (e.g., newer Cursor / Grok Build writes zero counts locally, Qoder built-in models require `QODER_EXPOSE_TOKEN_USAGE`, and some tools only persist cumulative session totals).
>
> Treat provider billing as the source of truth; for tools without local token logs, use the OTLP / Hook receiver instead. Selected log path conventions and field semantics reference [`yetone/magpie`](https://github.com/yetone/magpie).

---

## Quick Start

### 1. Start the Hub Server (Docker Compose)

```bash
# Option 1: Hub + Watchtower sidecar (enables one-click Web updates; requires a random token)
echo "TOKENPULSE_UPDATER_WEBHOOK_TOKEN=$(openssl rand -hex 32)" >> .env
docker compose -f docker-compose.yml -f docker-compose.watchtower.yml pull
docker compose -f docker-compose.yml -f docker-compose.watchtower.yml up -d

# Option 2: Hub only (least privilege; update manually, no token needed)
docker compose pull tokenpulse-hub && docker compose up -d tokenpulse-hub
```

Pulls the prebuilt multi-arch image from GHCR by default to avoid heavy local compilation on small VPSes. To build from local source instead, uncomment `build:` in `docker-compose.yml` and run `docker compose up -d --build`.

Compose publishes port 8090 via `${TOKENPULSE_BIND_ADDR:-0.0.0.0}:8090:8090` (set `TOKENPULSE_BIND_ADDR=127.0.0.1` behind a reverse proxy). Open `http://localhost:8090` on the host. Data persists in `pb_data`; see [.env.example](./.env.example) for the full list of environment variables.

> [!IMPORTANT]
> **First-Time Admin Setup**: Public self-registration is locked by default (`TOKENPULSE_ALLOW_SIGNUP=false`). After the first start, open the PocketBase Admin UI at `http://localhost:8090/_/` to create a superuser, then create an admin record (`role=admin`) in the `users` collection. You can then sign in at `http://localhost:8090` and use **Add Device** to copy pre-filled install commands.

The `watchtower` sidecar communicates only over the internal Docker network (mounts `/var/run/docker.sock`) and requires `TOKENPULSE_UPDATER_WEBHOOK_TOKEN` in `.env` (no hardcoded default token; custom updaters can override `TOKENPULSE_UPDATER_WEBHOOK_URL`). Other common env vars: `TOKENPULSE_PUBLIC_READONLY`, `TOKENPULSE_RETENTION_DAYS` (raw record retention in days while keeping hourly rollups), `TOKENPULSE_PRICING_URL` / `TOKENPULSE_PRICING_SYNC`, `TOKENPULSE_UPDATE_CHECK`, `TOKENPULSE_GITHUB_TOKEN`, and `TOKENPULSE_RATE_LIMIT`.

### 2. Deploy the Agent

**Rotating a device token**: Upgrade both the Hub and Agent, then wait for one successful heartbeat with the original token before rotating it and updating the configuration. The same device on the same Hub keeps its checkpoints and offline queue. If the Agent cannot confirm the original device after a credential change, it preserves its state and pauses uploads. Use a separate `TOKENPULSE_STATE_PATH` when switching devices or Hubs.

**Option A: One-line Installer (Linux / macOS)**

```bash
curl -fsSL https://raw.githubusercontent.com/TJRedwolf/tokenpulse/main/scripts/install.sh | bash -s -- \
  --url https://your-hub.example \
  --token <DEVICE_TOKEN> \
  --name my-macbook
```

Agent self-updates require an HTTPS Hub or a loopback HTTP address. Remote HTTP Hubs still receive usage reports.

For Windows PowerShell, use [scripts/install.ps1](./scripts/install.ps1) (supports `-Uninstall` for removal):

```powershell
irm https://raw.githubusercontent.com/TJRedwolf/tokenpulse/main/scripts/install.ps1 | iex
Install-TokenPulseAgent -Url "https://your-hub.example" -Token "<DEVICE_TOKEN>" -Name "my-windows-pc"
```

On Linux / macOS, run `install.sh --uninstall` to remove the agent and service files.

**Option B: Read-Only Docker Mount**

Mount the host home directory as `:ro` via `AGENT_HOST_HOME` so all built-in AI tool logs are discovered automatically, and persist state in `agent_state:/var/lib/tokenpulse` (`AGENT_SCAN_ROOTS` remains supported if you prefer per-tool least-privilege mounts):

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

For shared `AGENT_SCAN_ROOTS`, the first built-in adapter to extract usage owns that log. Use `scan_roots.by_tool` to assign compatible formats to a known tool.

**Agent CLI Subcommands**

```bash
tokenpulse-agent detect [--verbose] [--json] [--tool <name>]   # Detect installed AI tools and readable log files
tokenpulse-agent diagnose --dry-run [--tool <name>]            # Read-only collection preview (no state written, no uploads)
tokenpulse-agent diagnose --sample <log-file>                  # Print strictly redacted JSON/JSONL key schema (zero raw strings)
tokenpulse-agent run                                           # Start continuous collection and reporting
tokenpulse-agent status                                        # Show connectivity, today's uploads, and offline queue
tokenpulse-agent version                                       # Print agent version
```

**Common Environment Variables** (see [.env.example](./.env.example) for the complete reference):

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
| Agent | `TOKENPULSE_DISABLED_TOOLS` | Comma-separated built-in adapter names to disable |
| Agent | `TOKENPULSE_LISTEN` / `TOKENPULSE_RECEIVER_TOKEN` | Passive OTLP/Hook receiver address and optional auth token |
| Agent | `TOKENPULSE_TLS_CA_FILE` / `TOKENPULSE_PROXY_URL` | Custom CA certificate bundle or explicit HTTP proxy URL |
| Agent | `TOKENPULSE_LOG_LEVEL` | Log level: `debug`, `info`, `warn`, `error` |

**Usage accounting and retention**

- With retention enabled, All Time and the heatmap include hourly archives. Project rankings use only retained records. Archived entries use the start of the UTC hour, so usage near midnight may shift by a day in time zones with fractional-hour offsets. Manual price changes recalculate only the Hub's estimates for retained records, leaving archived and device-reported costs unchanged.
- When pruning records, the Hub keeps per-device deduplication keys until the device is deleted. Retries do not count twice, and late arrivals still count. Hourly totals cannot reconstruct keys pruned before the upgrade.
- OTLP `/v1/metrics` records each sample by metric stream and token category. When input, output or other categories arrive separately, record counts represent samples, not requests.

---

## Public profiles and dynamic cards

Sign in and open **Profile & cards** under the **Manage** section of the left sidebar (or via the bottom **More** menu on mobile). If your Hub is private, use **Static cards** to preview and **Export SVG**, **Export 2x PNG**, or **Copy SVG** source, then upload the image to your profile repository. Static images do not update automatically or require a public profile.

**For cards that update with your usage:**

1. Open **Public profile**, choose an address (3–32 lowercase letters, digits, `_` or `-`, starting with a letter or digit), and set your reporting time zone. Optional display name, bio, and `https://` website / GitHub link will be public.
2. Select any combination of cards: **Overview** (`overview.svg`, an all-in-one Bento card combining KPIs, 30d trend, token composition, top tools, and a 365-day activity strip), **Stats** (`stats.svg`, with token composition and cache hit rate), **Activity map** (`heatmap.svg`), **30d trend** (`trend.svg`, with Y-axis ticks and 7-day moving average), **Top tools** (`tools.svg`), **Top models** (`models.svg`), and **Badge** (`badge.svg`, with multi-select metrics for all-time tokens / 30d / streak / active days). You can pick a fixed period (`All time` / `Last 365 days` / `Last 30 days`) for overview/tools/models, and optionally opt in to showing estimated USD cost on the Stats and Overview cards (off by default, requires explicit confirmation). Your chosen theme, skin, accent color, compact mode, border, and background settings are saved as your public profile defaults. Check the visitor preview, then choose **Publish profile → Confirm publication**. Profiles are independent of team sharing and the public dashboard. **You do not need to enable `TOKENPULSE_PUBLIC_READONLY`.**
3. Copy the profile link or paste the Markdown or HTML for a card into a GitHub profile README or blog. Use a publicly reachable HTTPS domain. A reverse proxy only needs to expose the pages and images under `/u/` to visitors, not management endpoints; configure PocketBase Trusted Proxy headers (`Settings -> Application -> User IP proxy headers`) behind a reverse proxy so `/u/` visitors do not share the proxy's loopback IP rate-limit bucket. Replace any internal hostname in copied links.

For example, with the address `demo` and the domain `pulse.example.com`:

```markdown
[![TokenPulse badge](https://pulse.example.com/u/demo/badge.svg?locale=en&metric=tokens)](https://pulse.example.com/u/demo?locale=en)
[![Usage overview](https://pulse.example.com/u/demo/overview.svg?locale=en&skin=github)](https://pulse.example.com/u/demo?locale=en&skin=github)
[![Top tools](https://pulse.example.com/u/demo/tools.svg?locale=en&hide_border=1&bg=transparent)](https://pulse.example.com/u/demo?locale=en)
```

To follow GitHub's own light/dark theme setting and adapt cleanly to container width in a GitHub profile README, copy the **GitHub / HTML** snippet from the panel:

```html
<a href="https://pulse.example.com/u/demo?locale=en&amp;skin=github">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://pulse.example.com/u/demo/overview.svg?locale=en&amp;theme=dark&amp;skin=github">
    <source media="(prefers-color-scheme: light)" srcset="https://pulse.example.com/u/demo/overview.svg?locale=en&amp;theme=light&amp;skin=github">
    <img src="https://pulse.example.com/u/demo/overview.svg?locale=en&amp;skin=github" alt="TokenPulse overview" width="100%">
  </picture>
</a>
```

Pages and images accept `locale=zh|en`, `theme=auto|light|dark`, and 6 dual-mode skins `skin=default|github|tokyo|dracula|nord|catppuccin` (defaults: Chinese, system auto theme, and `default` emerald skin). Cards additionally accept `accent=<6-hex>` (custom accent color with derived intensity scale), `compact=1`, `hide_border=1`, and `bg=transparent`; `badge.svg` also accepts `metric=tokens|30d|streak|active`. Full cards share a unified `760px` base width and scale proportionally (tools/models adapt height to item count), while badges size naturally to their label. Anyone with the URL can view published content. Cards use only your data and your chosen time zone/period, regardless of dashboard filters or visitor location. They exclude account email, devices, projects, sessions, and team data (estimated cost is hidden by default unless explicitly opted in).

- **Card metrics**: **Overview / Stats** show all-time tokens, token composition, and cache hit rate plus active days and current/longest streaks for the last 365 calendar days (any day with tokens counts; if today is empty, the current streak starts yesterday). **Activity map** and **30d trend** show daily usage patterns; **Top tools** and **Top models** show top shares for your chosen period; **Badge** exposes only non-sensitive token or activity metrics.
- **Update or unpublish**: Deselect a card and choose **Update profile → Confirm publication**, or choose **Unpublish** to withdraw the entire profile while keeping your settings and address. The Hub checks permissions on each request and returns `404` for disabled links. After a rename, someone else may claim the old address, so update existing embeds. GitHub and other services may cache old images. Downloaded copies cannot be revoked.

---

## Budget Alerts, Device Health Alerts & Scheduled Reports

Sign in and open **Budgets & Alerts** under the **Manage** section of the left sidebar (or via the bottom **More** menu on mobile) to manage notification channels, budget threshold alerts, scheduled usage digests, and device health alerts on a dedicated management page (inaccessible to unauthenticated guests).

### 1. Notification Channels

Create a channel under the **Channels** tab and click **Test** to verify delivery:

- **Generic JSON Webhook**: Sends `POST application/json` events (`test`, `budget.threshold`, `report.daily`, `report.weekly`, `report.monthly`, `device.offline`, `device.recovered`, `device.health_error`, `device.health_recovered`) with `X-TokenPulse-Event` and `X-TokenPulse-Timestamp` (Unix seconds) headers. When an HMAC secret is set, `X-TokenPulse-Signature: sha256=<hex>` is computed over `<timestamp>.<raw_body>`.
- **Telegram Bot**: Uses Bot Token and Chat ID against the fixed `https://api.telegram.org` endpoint with strictly HTML-escaped rich formatting (status icons, budget progress bar, monospace metrics, ranked lists, and clickable dashboard link without formatting injection).
- **Feishu / Lark Custom Bot**: Restricted to `https://open.feishu.cn/open-apis/bot/v2/hook/...` or `https://open.larksuite.com/open-apis/bot/v2/hook/...`, rendered as a color-coded interactive card (`interactive`) with two-column metrics and an optional dashboard button, with optional signing secret verification.
- **WeCom (Enterprise WeChat) Bot**: Restricted to `https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=<token>`, formatted as structured Markdown with severity color accents.
- **DingTalk Custom Bot**: Restricted to `https://oapi.dingtalk.com/robot/send?access_token=<token>`, supporting optional HMAC-SHA256 signing (`SEC...` over `<timestamp_ms>\n<secret>`) and structured Markdown payloads.
- **Discord Webhook**: Restricted to `https://discord.com/api/webhooks/<id>/<token>` (or `discordapp.com`), rendered as rich native Embed cards with severity color bars, inline metric fields, and footers.

Channel secrets and raw webhook URLs are stored in hidden PocketBase fields, never returned by APIs (only masked URLs and a `secret_set` flag are exposed), and stripped from sanitized delivery errors.

### 2. Budget & Threshold Alerts

- **Scopes & permissions**: Supports **Personal**, **Team** (admins, or members with `share_team_view` enabled for their own `team_group`), and **Global** (admins only). Permissions are re-checked on every evaluation pass.
- **Periods & accounting**: Tracks **Daily / Weekly (Monday start) / Monthly** **Total Tokens** or **Estimated Cost (USD)** in your chosen IANA timezone (the UI displays a converted reference in your active currency). Calculations reuse the exact dashboard KPI pipeline, including hourly rollups and zero-cost fallback pricing.
- **Thresholds & dashboard progress**: Configure up to 5 percentage thresholds (`1–200%`, default `80%, 100%`) and alert language (`zh` / `en`). Each threshold fires at most once per period; crossing multiple thresholds in a single pass sends only the highest level, and failed deliveries retry on the next tick. Enabled budgets visible to you render as live progress bars directly below the Overview KPI cards (`<80%` emerald, `80%–99%` amber, `≥100%` red).

### 3. Scheduled Usage Reports

- Sends **Daily (yesterday)**, **Weekly (last week)**, or **Monthly (last month, configurable send day `1–28`)** digests at your chosen local hour and timezone in Chinese or English. Reports include total tokens + period-over-period delta, optional estimated USD cost + delta, record count, cache hit rate, Top 3 tools, and Top 3 merged models. Click **Send Now** anytime to preview without affecting scheduled deduplication.
- Missed runs due to Hub downtime backfill once within the same period and are skipped once the next period begins. The optional dashboard link is read from PocketBase `Settings -> Application -> Application URL` (PocketBase's default `http://localhost:8090`, loopback addresses, and single-label hostnames are omitted so Telegram does not strip them into unclickable plain text; configure a real domain or LAN IP to include a clickable link).

### 4. Device Health Alerts

- **Scopes & permissions**: Restricted to **Personal** (your own devices only) and **Global** (admins only); `team` scope is disallowed so hostnames are never exposed across team members. Optionally pick specific target devices, or leave empty to monitor all activated, non-disabled devices in scope.
- **Offline/recovery & persistent collection errors**: Configure offline timeout (`5–1440` minutes, default `15`), recovery notifications, and persistent collection health monitoring (`shared_root_error`, `upload_failures >= 3`, or detected tools in `read_error` / `parse_error`). Collection anomalies require **2 consecutive** evaluation cycles before alerting (preventing transient file-lock flaps), and state only advances when at least one channel succeeds.

### 5. Privacy & Security Boundaries

- **Redacted payloads & scope isolation**: Notifications never include prompts, assistant responses, project hashes, session hashes, member names, emails, local file paths, or raw error stacks. Budget and usage reports contain aggregate metrics only (team reports exclude per-member rankings); explicitly configured personal/admin device health alerts include only the monitored `device_name` visible to the rule owner, offline duration, and redacted status codes.
- **SSRF protection & interval**: Dial-time IP checks block loopback, private, link-local, multicast, CGNAT, and metadata addresses, require HTTPS, and disable redirects by default. Set `TOKENPULSE_NOTIFY_ALLOW_PRIVATE=true` only when sending to a trusted LAN/private endpoint. Adjust the background evaluation interval via `TOKENPULSE_NOTIFY_INTERVAL` (default `5m`, clamped to `1m–60m`).

---

## Local Development & Testing

```bash
# Format, vet, and run Go tests with race detector (shared / hub / agent)
gofmt -w ./shared ./hub ./agent
go vet ./...
go test -race -count=1 ./shared/... ./hub/... ./agent/...

# Frontend typecheck, unit tests, and production build
cd web && npm ci && npm run typecheck && npm test && npm run build && cd ..

# Build Hub (with embedded frontend; build-hub runs build-web automatically) and Agent binaries
make build-hub
make build-agent
./bin/tokenpulse-hub serve --http=0.0.0.0:8090
```

---

## Releases

Pushing a `v*` tag triggers [.github/workflows/release.yml](./.github/workflows/release.yml) to build `linux/amd64` + `linux/arm64` Docker images for GHCR and publish cross-platform binaries via GoReleaser:

```bash
git tag v0.1.0 && git push origin v0.1.0
```

---

## Contributing & Documentation

- Contribution guidelines & commit conventions: [CONTRIBUTING.md](./CONTRIBUTING.md)
- AI coding agent & architecture guide: [AGENTS.md](./AGENTS.md)
- Security policy: [SECURITY.md](./SECURITY.md)

---

## License

This project is open-sourced under the [MIT License](./LICENSE).
