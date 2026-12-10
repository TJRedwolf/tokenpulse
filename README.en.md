# TokenPulse

[简体中文](./README.md) | English

**TokenPulse** is a lightweight, self-hosted AI usage monitoring platform (inspired by Beszel's Hub + Agent architecture) that collects token consumption across multiple devices via 100% read-only agents, supporting both personal multi-device tracking and team-wide aggregation.

> [!NOTE]
> This project is still in its early stages and may have bugs or rough edges. Issues and PRs are very welcome!

---

## Core Principles

- **100% Read-Only & Non-Intrusive**: The agent never proxies or intercepts traffic and never modifies any AI tool configuration files.
- **Privacy-First Anonymization**: Prompts, AI responses, source code, and API keys are never read or transmitted. Only anonymized metadata (timestamps, device ID, tool, model, token counts, and one-way SHA-256 project/session hashes) is reported.
- **Simple Self-Hosting**: The Hub runs as a single static binary (with an embedded React UI) or a single container; the Agent supports single-binary (Linux / macOS / Windows) and read-only Docker deployment.

---

## Key Features

- **Multi-Dimensional SQL Dashboard**: KPI cards, token/cost trend charts, interactive tool/model/device breakdown charts (click-to-drill-down filtering), activity heatmap, URL-synced filters, English/Chinese localization, and dark/light themes.
- **Personal/Team Views & RBAC**: Supports team aggregation via `team_group` and `share_team_view`; admins can manage all devices and custom pricing overrides, while members manage their own devices with read-only pricing access.
- **Automatic Pricing & Overrides**: Periodically syncs LiteLLM's model pricing manifest (with built-in fallback rates) and supports admin-configured per-model price overrides.
- **Version Checks & Remote Self-Update**: Supports Hub and Agent version checks as well as binary self-update and webhook-triggered upgrades.
- **One-Click Device Onboarding**: The Docker Hub image pre-packages `/install.sh`, `/install.ps1`, and `/downloads/{file}` (standalone binary deployments require `scripts/` and `downloads/` in the working directory); the dashboard's **Add Device** modal generates ready-to-run one-line install commands and Docker Compose snippets with the device token pre-filled.

---

## Repository Layout

```text
tokenpulse/
├── hub/                  # Go + PocketBase server (SQLite WAL, auth, pricing sync, updates, go:embed UI)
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

**26 built-in** read-only local adapters covering **27 AI coding tools** (reading only anonymized, exact token metadata — never prompts or assistant responses):

### 1. CLI & Terminal Coding Agents

| Tool ID | Default Log / Database Path | Notes |
|---|---|---|
| `claude-code` | `~/.claude/projects/**/*.jsonl`, Claude Desktop Cowork | Includes `cache_read` / `cache_creation` |
| `codex` | `~/.codex/sessions`, `~/.codex/archived_sessions` | Supports `.jsonl` and `.jsonl.zst` |
| `gemini-cli` | `~/.gemini/tmp/**/chats/*.{json,jsonl}` | Session JSON & append-only JSONL (`GEMINI_CLI_HOME`) |
| `opencode` | `~/.local/share/opencode/opencode.db` | SQLite & legacy JSON logs |
| `openclaw` | `~/.openclaw/agents/*/sessions/*.jsonl` | Skips `.checkpoint.`, includes logged cost |
| `copilot` | `~/.copilot/session-state/*/events.jsonl`, `~/.copilot/otel/*.jsonl` | Session usage events & OTel GenAI semantics (`COPILOT_OTEL_FILE_EXPORTER_PATH`) |
| `kimi` | `~/.kimi-code/sessions/**/wire.jsonl`, `~/.kimi/sessions/**/wire.jsonl` | Respects `KIMI_CODE_HOME` / `KIMI_HOME` |
| `codebuddy` | `~/.codebuddy/projects/**/*.jsonl` | Supports `rawUsage` and `message.usage` |
| `workbuddy` | `~/.workbuddy/projects/**/*.jsonl` | Supports `providerData.rawUsage` and `message.usage` |
| `deepseek-harness` | `~/.dsh/sessions/**/session*.jsonl[.zstd]`, `session_projcache` | Per-call stream (`DSH_HOME`) with cache fallback |
| `codefuse` | `~/.codefuse/{projects,engine/cc,engine/codex}` | Native + embedded CC / Codex engines |
| `qoder` | `~/.{qoder,qoder-cn}/{logs/sessions,projects}` | Respects `QODER_CONFIG_DIR`; built-in models need `QODER_EXPOSE_TOKEN_USAGE` |
| `grok` | `~/.grok/sessions/**/updates.jsonl` | Per-turn token delta tracking |
| `goose` | `~/.local/share/goose/sessions/sessions.db` | Cross-platform SQLite read-only delta |
| `zcode` | `~/.zcode/cli/db/db.sqlite` | Completed `model_usage` records |
| `pi` | `~/.pi/agent/sessions/**/*.jsonl` | Includes `usage`/`model_usage` & `--fork` dedup |
| `omp` | `~/.omp/agent/sessions/**/*.jsonl` | oh-my-pi session logs |
| `craft` | `~/.craft-agent/**/*.jsonl` | Respects `CRAFT_CONFIG_DIR` |
| `droid` | `~/.factory/sessions/**/*.settings.json`, `~/.droid/sessions` | Respects `FACTORY_HOME_OVERRIDE` |
| `hermes` | `~/.hermes/cron/usage_audit.jsonl`, `~/.hermes/state.db` | Audit JSONL & state DB delta |

### 2. IDEs, Desktop Apps & Editor Extensions

| Tool ID | Default Log / Database Path | Notes |
|---|---|---|
| `cursor` | `Cursor/User/globalStorage/state.vscdb` | Reads `cursorDiskKV` `tokenCount` / `usageData` (newer Cursor / Grok Build writes zero counts locally; only works when non-zero counts are logged) |
| `cline` / `roo-code` | IDE `globalStorage`, `~/.cline/data/sessions` | Supports IDE extensions & Cline CLI 3 (`*.messages.json`) |
| `kilocode` | `globalStorage/kilocode.kilo-code`, `~/.local/share/kilo/kilo.db` | Supports both IDE extension & CLI SQLite |
| `zed` | `~/.local/share/zed/threads/threads.db` | Supports `json` and `zstd`-compressed threads |
| `kiro` | `Kiro/.../kiro.kiroagent/dev_data/{devdata.sqlite,tokens_generated.jsonl}` | Exact token counters only |
| `antigravity` | `~/.gemini/antigravity/brain`, `~/.gemini/antigravity-cli/brain` | Session metadata |
| `codebuddy` / `qoder` | `CodeBuddyExtension/Data`, `Qoder` desktop DB | Aggregated with CLI logs |

### 3. Extensions & Passive Receivers

- **Declarative Custom Rules**: Parse custom local logs via YAML/JSON path globs and field mappings.
- **Passive Local HTTP Receiver**: Optionally listen on `--listen 127.0.0.1:4318` to accept OTLP JSON (`/v1/metrics`) or lightweight JSON hooks (`/hook`), subject to the same anonymization and length validation.

> For platform-by-platform live verification status (Windows / Linux / macOS), see [docs/ADAPTER_COMPATIBILITY.md](./docs/ADAPTER_COMPATIBILITY.md).

---

## Quick Start

### 1. Start the Hub Server (Docker Compose)

```bash
# Option 1: Hub + Watchtower sidecar (enables one-click Web updates; requires a random token)
echo "TOKENPULSE_UPDATER_WEBHOOK_TOKEN=$(openssl rand -hex 32)" >> .env
docker compose pull && docker compose up -d

# Option 2: Hub only (least privilege; update manually, no token needed)
docker compose pull tokenpulse-hub && docker compose up -d tokenpulse-hub
```

Pulls the prebuilt multi-arch image from GHCR by default to avoid heavy local compilation on small VPSes. To build from local source instead, uncomment `build:` in `docker-compose.yml` and run `docker compose up -d --build`.

The Hub listens on `http://localhost:8090` by default with data persisted in `pb_data`. The `watchtower` sidecar communicates only over the internal Docker network (mounts `/var/run/docker.sock`) and requires `TOKENPULSE_UPDATER_WEBHOOK_TOKEN` in `.env` (no hardcoded default token; custom updaters can override `TOKENPULSE_UPDATER_WEBHOOK_URL`). Other common env vars: `TOKENPULSE_PUBLIC_READONLY`, `TOKENPULSE_UPDATE_CHECK`, `TOKENPULSE_GITHUB_TOKEN` (GitHub API token for release checks), and `TOKENPULSE_DEPLOY_MODE`. Log in to the dashboard and use **Add Device** to copy a pre-filled **Docker Compose** snippet or **one-line install command**.

### 2. Deploy the Agent

**Option A: One-line Installer (Linux / macOS)**

```bash
curl -fsSL https://raw.githubusercontent.com/TJRedwolf/tokenpulse/main/scripts/install.sh | bash -s -- \
  --url http://your-hub:8090 \
  --token <DEVICE_TOKEN> \
  --name my-macbook
```

For Windows PowerShell, use [scripts/install.ps1](./scripts/install.ps1).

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

**Agent CLI Subcommands**

```bash
tokenpulse-agent detect   # Detect installed AI tools and readable log files
tokenpulse-agent run      # Start continuous collection and reporting
tokenpulse-agent status   # Show connectivity, today's uploads, and offline queue
tokenpulse-agent version  # Print agent version
```

---

## Local Development & Testing

```bash
# Format, vet, and run Go tests with race detector (shared / hub / agent)
gofmt -w ./shared ./hub ./agent
go vet ./...
go test -race -count=1 ./shared/... ./hub/... ./agent/...

# Frontend typecheck and production build
cd web && npm ci && npm run typecheck && npm run build && cd ..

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
