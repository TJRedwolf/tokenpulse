# AI 工具多平台适配与实测情况汇总

> **图例说明**：
> - `✅`：**真机实测确认**（存在真实本地用量数据，且适配器路径与格式已验证匹配）
> - `🔧`：**已按实测结构完成适配改进**（已依据本机实测目录与字段结构补齐代码，待有 Go 环境的机器补跑测试）
> - `⚙️`：**本机仅见配置 / 运行日志**（目录存在但暂无本地 Token 用量记录，待产生真实用量后复测）
> - `⏳`：**待真机实测**（当前平台未安装或尚未开展真机实测，已通过 Go 单元测试与跨平台路径约定）

| 工具标识 | 类别 | Windows | Linux | macOS | 实测依据与备注 |
|---|---|---|---|---|---|
| `codex` | CLI / 桌面 | ✅ | ⏳ | ⏳ | Windows 实测 `~/.codex/{sessions,archived_sessions}` 含 118 + 15 个 `.jsonl.zst` |
| `antigravity` | IDE / Agent | ✅ | ⏳ | ⏳ | Windows 实测 `~/.gemini/antigravity/brain/*/.system_generated/logs/transcript.jsonl`（19 份） |
| `opencode` | CLI / 桌面 | ✅ | ⏳ | ⏳ | Windows 实测 `~/.local/share/opencode/opencode.db`（`session_message` 785 行） |
| `qoder` | CLI / IDE | 🔧 | ⏳ | ⏳ | Windows 实测国内版 `~/.qoder-cn/projects/**/*.jsonl` 含 `message.usage`；已补齐国内版路径与解析 |
| `codebuddy` | CLI / IDE | 🔧 | ⏳ | ⏳ | Windows 实测桌面端位于 `%LOCALAPPDATA%\CodeBuddyExtension\Data`；已补齐该路径 |
| `workbuddy` | 桌面 / Agent | 🔧 | ⏳ | ⏳ | Windows 实测 `~/.workbuddy/projects/**/*.jsonl` 含 `rawUsage` / `message.usage`；已新增适配器 |
| `claude-code` | CLI | ⚙️ | ⏳ | ⏳ | Windows 本机仅见 `~/.claude/settings.json` 与 `%LOCALAPPDATA%\Claude\logs\`，暂无用量日志 |
| `copilot` | CLI / IDE | ⚙️ | ⏳ | ⏳ | Windows 本机仅见 `~/.copilot/{config.json,hooks/,logs/}` 及空 `session-store.db` |
| `cursor` | IDE | ⚙️ | ⏳ | ⏳ | Windows 本机仅见 `~/.cursor/hooks.json` |
| `hermes` | CLI / Agent | ⚙️ | ⏳ | ⏳ | Windows 本机仅见 `~/.hermes/config.yaml` 与插件目录 |
| `grok` | CLI | ⚙️ | ⏳ | ⏳ | Windows 本机仅见 `~/.grok/hooks/` |
| `droid` | CLI | ⚙️ | ⏳ | ⏳ | Windows 本机仅见 `~/.factory/settings.json` |
| `gemini-cli` | CLI | ⏳ | ⏳ | ⏳ | Windows 本机未产生 `~/.gemini/tmp/**/chats/*.json` |
| `openclaw` | CLI | ⏳ | ⏳ | ⏳ | Windows 本机未安装 |
| `kimi` | CLI | ⏳ | ⏳ | ⏳ | Windows 本机未安装 |
| `codefuse` | CLI | ⏳ | ⏳ | ⏳ | Windows 本机未安装 |
| `goose` | CLI | ⏳ | ⏳ | ⏳ | Windows 本机未安装 |
| `zcode` | CLI | ⏳ | ⏳ | ⏳ | Windows 本机未安装 |
| `pi` | CLI | ⏳ | ⏳ | ⏳ | Windows 本机未安装 |
| `omp` | CLI | ⏳ | ⏳ | ⏳ | Windows 本机未安装 |
| `craft` | CLI | ⏳ | ⏳ | ⏳ | Windows 本机未安装 |
| `cline` | IDE 扩展 | ⏳ | ⏳ | ⏳ | Windows 本机未安装 |
| `roo-code` | IDE 扩展 | ⏳ | ⏳ | ⏳ | Windows 本机未安装 |
| `kilocode` | CLI / IDE | ⏳ | ⏳ | ⏳ | Windows 本机未安装 |
| `zed` | IDE | ⏳ | ⏳ | ⏳ | Windows 本机未安装 |
| `kiro` | IDE | ⏳ | ⏳ | ⏳ | Windows 本机未安装 |
