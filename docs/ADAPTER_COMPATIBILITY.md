# AI 工具多平台适配与实测情况汇总

> **图例**：`✅` 已实测采集｜`⚠️` 实测有出入（暂未采到）｜`⚙️` 仅见配置/暂无用量日志｜`⏳` 暂未实测

| 工具标识 | 类别 | Windows | Linux | macOS | 实测路径 / 结构 |
|---|---|---|---|---|---|
| `codex` | CLI / 桌面 | ✅ | ✅ | ⏳ | `~/.codex/{sessions,archived_sessions}/**/*.{jsonl,jsonl.zst}` |
| `antigravity` | IDE / Agent | ✅ | ✅ | ⏳ | `~/.gemini/{antigravity,antigravity-cli}/brain/*/.system_generated/logs/transcript.jsonl` |
| `opencode` | CLI / 桌面 | ✅ | ✅ | ⏳ | `~/.local/share/opencode/opencode.db`（`session_message.data`） |
| `deepseek-harness` | 桌面 / Agent | ✅ | ✅ | ⏳ | `~/.dsh/sessions/**/session*.jsonl[.zstd]`（逐次调用，回退 `session_projcache`） |
| `workbuddy` | 桌面 / Agent | ✅ | ✅ | ⏳ | `~/.workbuddy/projects/**/*.jsonl`（`providerData.rawUsage` / `message.usage`） |
| `qoder` | CLI / IDE | ✅ | ✅ | ⏳ | `~/.{qoder,qoder-cn}/{projects/**/*.jsonl,logs/sessions/**/segments/*.jsonl}` |
| `claude-code` | CLI | ⚙️ | ✅ | ⏳ | `~/.claude/projects/**/*.jsonl` |
| `hermes` | CLI / Agent | ⚙️ | ✅ | ⏳ | `~/.hermes/state.db`（`sessions`） |
| `copilot` | CLI / IDE | ⚙️ | ✅ | ⏳ | `~/.copilot/session-state/*/events.jsonl`（`session.usage_record`） |
| `pi` | CLI | ⏳ | ✅ | ⏳ | `~/.pi/agent/sessions/**/*.jsonl` |
| `zcode` | CLI | ⏳ | ✅ | ⏳ | `~/.zcode/cli/db/db.sqlite`（`model_usage`） |
| `cursor` | IDE | ⚙️ | ⚠️ | ⏳ | `Cursor/User/globalStorage/state.vscdb`（见下方说明） |
| `codebuddy` | CLI / IDE | ⚙️ | ⏳ | ⏳ | `%LOCALAPPDATA%\CodeBuddyExtension\Data` |
| `grok` | CLI | ⚙️ | ⏳ | ⏳ | `~/.grok/sessions/**/updates.jsonl` |
| `droid` | CLI | ⚙️ | ⏳ | ⏳ | `~/.factory/sessions/**/*.settings.json` |
| `gemini-cli` | CLI | ⏳ | ⏳ | ⏳ | `~/.gemini/tmp/**/chats/*.{json,jsonl}` |
| `cline` / `roo-code` | IDE / CLI | ⏳ | ⏳ | ⏳ | IDE `globalStorage`、`~/.cline/data/sessions` |
| `kilocode` | IDE / CLI | ⏳ | ⏳ | ⏳ | `globalStorage/kilocode.kilo-code`、`~/.local/share/kilo/kilo.db` |
| `openclaw` | CLI | ⏳ | ⏳ | ⏳ | `~/.openclaw/agents/*/sessions/*.jsonl` |
| `kimi` | CLI | ⏳ | ⏳ | ⏳ | `~/.kimi-code/sessions/**/wire.jsonl`、`~/.kimi/sessions/**/wire.jsonl` |
| `codefuse` | CLI | ⏳ | ⏳ | ⏳ | `~/.codefuse/{projects,engine/cc,engine/codex}` |
| `zed` | IDE | ⏳ | ⏳ | ⏳ | `~/.local/share/zed/threads/threads.db` |
| `goose` | CLI | ⏳ | ⏳ | ⏳ | `~/.local/share/goose/sessions/sessions.db` |
| `kiro` | IDE / CLI | ⏳ | ⏳ | ⏳ | `Kiro/.../kiro.kiroagent/dev_data/{devdata.sqlite,tokens_generated.jsonl}` |
| `omp` | CLI | ⏳ | ⏳ | ⏳ | `~/.omp/agent/sessions/**/*.jsonl` |
| `craft` | CLI | ⏳ | ⏳ | ⏳ | `~/.craft-agent/**/*.jsonl` |

## 实测异常与纯只读边界说明

- **`cursor`（更名 Grok Build 后的新版）**：Linux 实测 `/usr/bin/grok-build` 与 `/usr/bin/cursor` 仍共用 `Cursor/User/globalStorage/state.vscdb`，并非路径变更导致无法采集；实际原因是新版本地 `cursorDiskKV` 中的 `bubbleId.*.tokenCount` 恒为 `{inputTokens: 0, outputTokens: 0}`、`composerData.*.usageData` 为空 `{}`，`agent-transcripts/*.jsonl` 与 `ai-code-tracking.db` 亦无精确 Token 记录（仅保留 `contextTokensUsed` / `promptTokenBreakdown` 估算值）。因此目前适配器仅在本地写入非零 `tokenCount` 时生效，且尚未实测验证旧版数值准确性。
- **`qoder` 自有模型**：使用 `auto` 等 Qoder 自有模型时，默认本地 JSONL 仅记录 `credits` 点数而不写 Token，需设置 `QODER_EXPOSE_TOKEN_USAGE`（`qodercli >= 1.1.0`）才会写入真实 Token。
- **纯只读架构边界**：TokenPulse 坚持 100% 纯只读、零侵入（不做本地网关代理劫持，不读取 Prompt 或回复正文），因此无法获取 HTTP 状态码、上游账号/重试链路等网关侧信息；对于本地不落盘精确 Token 的客户端，需配合 `tokenpulse-agent run --listen` 的 OTLP `/v1/metrics` 或 `/hook` 被动接收器补齐。
- **参考致谢**：部分路径发现机制与本地日志字段口径参考了开源项目 [`yetone/magpie`](https://github.com/yetone/magpie)（MIT License，Copyright (c) 2026 yetone）。
