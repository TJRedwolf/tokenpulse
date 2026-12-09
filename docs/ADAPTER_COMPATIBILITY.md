# AI 工具多平台适配与实测情况汇总

> **图例**：`✅` 已实测确认（含真实用量数据且已通过 `agent detect` / 单元测试）｜`⚙️` 本机仅见配置或空目录（暂无用量数据）｜`🔧` 已按本机实测结构修复待复测｜`⏳` 该系统暂未实测

| 工具标识 | 类别 | Windows | Linux | macOS | 实测结构（精简） |
|---|---|---|---|---|---|
| `codex` | CLI / 桌面 | ✅ | ⏳ | ⏳ | `~/.codex/{sessions,archived_sessions}/*.jsonl.zst`（133 份） |
| `antigravity` | IDE / Agent | ✅ | ⏳ | ⏳ | `~/.gemini/antigravity/brain/*/.system_generated/logs/transcript.jsonl`（19 份） |
| `opencode` | CLI / 桌面 | ✅ | ⏳ | ⏳ | `~/.local/share/opencode/opencode.db`（`session_message.data` JSON） |
| `qoder` | CLI / IDE | ✅ | ⏳ | ⏳ | `~/.qoder-cn/{projects/**/*.jsonl,logs/sessions/**/segments/*.jsonl}`（13 份） |
| `workbuddy` | 桌面 / Agent | ✅ | ⏳ | ⏳ | `~/.workbuddy/projects/**/*.jsonl`（`providerData.rawUsage` / `message.usage`，4 份） |
| `deepseek-harness` | 桌面 / Agent | ✅ | ⏳ | ⏳ | `~/.dsh/storages/session_projcache/sessions/*.json`（`tokenUsage.val.totals`，17 份） |
| `codebuddy` | CLI / IDE | ⚙️ | ⏳ | ⏳ | `%LOCALAPPDATA%\CodeBuddyExtension\Data`（已适配路径，暂无日志） |
| `claude-code` | CLI | ⚙️ | ⏳ | ⏳ | `~/.claude/settings.json`、`%LOCALAPPDATA%\Claude\logs\` |
| `copilot` | CLI / IDE | ⚙️ | ⏳ | ⏳ | `~/.copilot/{config.json,hooks/,logs/}`、空 `session-store.db` |
| `cursor` | IDE | ⚙️ | ⏳ | ⏳ | `~/.cursor/hooks.json` |
| `hermes` | CLI / Agent | ⚙️ | ⏳ | ⏳ | `~/.hermes/{config.yaml,plugins/}` |
| `grok` | CLI | ⚙️ | ⏳ | ⏳ | `~/.grok/hooks/orca-status.json` |
| `droid` | CLI | ⚙️ | ⏳ | ⏳ | `~/.factory/settings.json` |
