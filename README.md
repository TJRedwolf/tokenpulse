# TokenPulse

Privacy-preserving AI coding token usage tracker and analytics dashboard.

## Structure

- `shared/protocol/` — Shared DTOs, tool constants, one-way hashing, deduplication keys, and record validation.
- `agent/` — Local collection agent (adapters, OTLP/hook receiver, local store, config, hub client).
- `hub/` — Central aggregation hub and analytics API.
- `web/` — Analytics dashboard frontend.
- `docker/`, `scripts/`, `.github/workflows/` — Deployment, tooling, and CI.

## Development

```bash
make test-shared
```
