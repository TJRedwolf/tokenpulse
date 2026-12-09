# AI 工具多平台适配与实测情况汇总

> **图例**：`✅` 已实测采集｜`⚙️` 仅见配置/暂无用量日志｜`⏳` 暂未实测

| 工具标识 | 类别 | Windows | Linux | macOS | 实测路径 / 结构 |
|---|---|---|---|---|---|
| `codex` | CLI / 桌面 | ✅ | ✅ | ⏳ | `~/.codex/{sessions,archived_sessions}/**/*.{jsonl,jsonl.zst}` |
| `antigravity` | IDE / Agent | ✅ | ✅ | ⏳ | `~/.gemini/{antigravity,antigravity-cli}/brain/*/.system_generated/logs/transcript.jsonl` |
| `opencode` | CLI / 桌面 | ✅ | ✅ | ⏳ | `~/.local/share/opencode/opencode.db`（`session_message.data`） |
| `deepseek-harness` | 桌面 / Agent | ✅ | ✅ | ⏳ | `~/.dsh/storages/session_projcache/sessions/*.json`（`tokenUsage.val.totals`） |
| `claude-code` | CLI | ⚙️ | ✅ | ⏳ | `~/.claude/projects/**/*.jsonl` |
| `pi` | CLI | ⏳ | ✅ | ⏳ | `~/.pi/agent/sessions/**/*.jsonl` |
| `qoder` | CLI / IDE | ✅ | ⏳ | ⏳ | `~/.qoder-cn/{projects/**/*.jsonl,logs/sessions/**/segments/*.jsonl}` |
| `workbuddy` | 桌面 / Agent | ✅ | ⏳ | ⏳ | `~/.workbuddy/projects/**/*.jsonl`（`providerData.rawUsage` / `message.usage`） |
| `copilot` | CLI / IDE | ⚙️ | ⚙️ | ⏳ | `~/.copilot/`、`github.copilot-chat` |
| `codebuddy` | CLI / IDE | ⚙️ | ⏳ | ⏳ | `%LOCALAPPDATA%\CodeBuddyExtension\Data` |
| `cursor` | IDE | ⚙️ | ⏳ | ⏳ | `~/.cursor/hooks.json` |
| `hermes` | CLI / Agent | ⚙️ | ⏳ | ⏳ | `~/.hermes/{config.yaml,plugins/}` |
| `grok` | CLI | ⚙️ | ⏳ | ⏳ | `~/.grok/hooks/` |
| `droid` | CLI | ⚙️ | ⏳ | ⏳ | `~/.factory/settings.json` |
