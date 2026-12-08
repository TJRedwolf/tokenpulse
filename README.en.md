# TokenPulse

[简体中文](./README.md) | English

**TokenPulse** is a lightweight, self-hosted AI usage monitoring platform (inspired by Beszel's Hub + Agent architecture) for tracking token consumption across multiple devices and team members.

---

## Core Principles

- **100% Read-Only & Non-Intrusive**: The agent never proxies traffic or modifies AI tool configurations.
- **Privacy-First Anonymization**: Prompts, responses, source code, and API keys are never read or transmitted. Only anonymized metadata (timestamps, device ID, tool, model, token counts, and one-way SHA-256 project/session hashes) is reported.
- **Simple Self-Hosting**: Single-binary or single-container Hub with an embedded React dashboard; Agent supports single-binary (Linux/macOS/Windows) and read-only Docker deployment.

---

## Repository Layout

```text
tokenpulse/
├── hub/                  # Go + PocketBase server (SQLite WAL, auth, LiteLLM pricing sync, go:embed UI)
├── agent/                # Pure Go read-only agent (adapters, OTLP/hook receiver, offline store, CLI)
├── shared/               # Shared protocol DTOs and privacy validation
├── web/                  # React + Vite + TypeScript + Tailwind CSS + ECharts dashboard
├── docker/               # Multi-stage Dockerfiles (Dockerfile.hub & Dockerfile.agent)
├── scripts/              # Cross-platform installers (install.sh & install.ps1)
└── .github/workflows/    # GitHub Actions release workflow (GHCR multi-arch + GoReleaser)
```

---

## Supported Tools & Extensions

- Built-in read-only adapters: `claude-code`, `codex`, `gemini-cli`, `opencode`, `cline` / `roo-code`.
- Declarative YAML/JSON custom log rules.
- Optional passive local HTTP receiver (`--listen 127.0.0.1:4318`) for OTLP JSON (`/v1/metrics`) and lightweight JSON hooks (`/hook`).

---

## Quick Start

```bash
# Start Hub via Docker Compose
docker compose up -d tokenpulse-hub

# Local development & tests
go test -count=1 ./shared/... ./hub/... ./agent/...
make build-hub
./bin/tokenpulse-hub serve --http=0.0.0.0:8090
```

Agent CLI commands:

```bash
tokenpulse-agent detect
tokenpulse-agent run --url http://127.0.0.1:8090 --token <DEVICE_TOKEN> --name my-device
tokenpulse-agent status
```
