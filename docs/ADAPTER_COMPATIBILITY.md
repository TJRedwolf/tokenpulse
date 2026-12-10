# AI 工具多平台适配与实测情况汇总

> **图例**：`✅` 已实测采集｜`⚠️` 实测有出入（暂未采到）｜`⚙️` 仅见配置/暂无用量日志｜`⏳` 暂未实测

| 工具标识 | 类别 | Windows | Linux | macOS | 实测路径 / 结构 |
|---|---|---|---|---|---|
| `codex` | CLI / 桌面 | ✅ | ✅ | ⏳ | `~/.codex/{sessions,archived_sessions}/**/*.{jsonl,jsonl.zst}` |
| `antigravity` | IDE / Agent | ✅ | ✅ | ⏳ | `~/.gemini/{antigravity,antigravity-cli}/brain/*/.system_generated/logs/transcript.jsonl` |
| `opencode` | CLI / 桌面 | ✅ | ✅ | ⏳ | `~/.local/share/opencode/opencode.db`（`session_message.data`） |
| `deepseek-harness` | 桌面 / Agent | ✅ | ✅ | ⏳ | `~/.dsh/storages/session_projcache/sessions/*.json`（`tokenUsage.val.totals`） |
| `workbuddy` | 桌面 / Agent | ✅ | ✅ | ⏳ | `~/.workbuddy/projects/**/*.jsonl`（`providerData.rawUsage` / `message.usage`） |
| `claude-code` | CLI | ⚙️ | ✅ | ⏳ | `~/.claude/projects/**/*.jsonl` |
| `hermes` | CLI / Agent | ⚙️ | ✅ | ⏳ | `~/.hermes/state.db`（`sessions`） |
| `copilot` | CLI / IDE | ⚙️ | ✅ | ⏳ | `~/.copilot/session-state/*/events.jsonl`（`session.usage_record`） |
| `pi` | CLI | ⏳ | ✅ | ⏳ | `~/.pi/agent/sessions/**/*.jsonl` |
| `qoder` | CLI / IDE | ✅ | ⏳ | ⏳ | `~/.qoder-cn/{projects/**/*.jsonl,logs/sessions/**/segments/*.jsonl}` |
| `cursor` | IDE | ⚙️ | ⚠️ | ⏳ | `Cursor/User/globalStorage/state.vscdb`（见下方说明） |
| `codebuddy` | CLI / IDE | ⚙️ | ⏳ | ⏳ | `%LOCALAPPDATA%\CodeBuddyExtension\Data` |
| `grok` | CLI | ⚙️ | ⏳ | ⏳ | `~/.grok/hooks/` |
| `droid` | CLI | ⚙️ | ⏳ | ⏳ | `~/.factory/settings.json` |

## 实测异常说明

- **`cursor`（更名 Grok Build 后的新版）**：Linux 实测 `/usr/bin/grok-build` 与 `/usr/bin/cursor` 仍共用 `Cursor/User/globalStorage/state.vscdb`，并非路径变更导致无法采集；实际原因是新版本地 `cursorDiskKV` 中的 `bubbleId.*.tokenCount` 恒为 `{inputTokens: 0, outputTokens: 0}`、`composerData.*.usageData` 为空 `{}`，`agent-transcripts/*.jsonl` 与 `ai-code-tracking.db` 亦无精确 Token 记录（仅保留 `contextTokensUsed` / `promptTokenBreakdown` 估算值）。因此目前仅在仍写入 `tokenCount` 的旧版 Cursor 上可采集。
