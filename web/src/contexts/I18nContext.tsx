import * as React from 'react';

export type Locale = 'zh' | 'en';

const LOCALE_STORAGE_KEY = 'tokenpulse_locale';

const zh = {
  // Common
  'common.cancel': '取消',
  'common.save': '保存',
  'common.delete': '删除',
  'common.deleting': '删除中...',
  'common.saving': '保存中...',
  'common.refresh': '刷新',
  'common.copy': '复制',
  'common.copied': '已复制',
  'common.done': '完成',
  'common.total': '总计',
  'common.menu': '菜单',
  'common.toggleTheme': '切换明暗主题',
  'common.toggleLanguage': '切换语言 (中/EN)',
  'common.tokens': 'Token 数',
  'common.cost': '费用',
  'common.never': '从未',
  'common.unknown': '未知',

  // Roles
  'role.admin': '管理员',
  'role.member': '成员',
  'role.guest': '游客',

  // Header & App
  'app.title': 'TokenPulse — AI 用量监控平台',
  'app.pricing': '模型定价',
  'app.updates': '更新',
  'app.adminLogin': '管理员登录',
  'app.signOut': '退出登录',
  'app.accountSettings': '账户与设置',
  'app.themeDark': '深色',
  'app.themeLight': '浅色',
  'app.loadFailed': '加载统计数据失败',
  'app.deleteFailed': '删除设备失败',
  'app.deleteDeviceTitle': '删除设备',
  'app.deleteDeviceConfirmPrefix': '确定要移除设备 ',
  'app.deleteDeviceConfirmSuffix': ' 吗？该设备的历史用量记录将被一并清空，探针 Token 也将立即失效。',
  'app.deleteDeviceDoneTitle': '设备已删除',
  'app.deleteDeviceDoneDesc': '设备「{name}」及其历史用量记录已清空，探针 Token 已失效。由于探针为单向上报，如需停止目标机器上的残留进程，可复制下方命令卸载：',
  'app.uninstallDocker': 'Docker 卸载',
  'app.uninstallBinary': '二进制卸载',

  // Login
  'login.subtitle': '登录以查看 AI 编程工具 Token 用量监控',
  'login.modalTitle': '管理员登录',
  'login.modalDesc': '登录后可管理设备、修改模型定价或切换成员视角。',
  'login.identity': '邮箱或用户名',
  'login.identityPlaceholder': 'admin@example.com',
  'login.password': '密码',
  'login.submit': '登录',
  'login.submitting': '登录中...',
  'login.invalidCredentials': '账号或密码错误',

  // FilterBar
  'filter.range.24h': '24小时',
  'filter.range.7d': '7天',
  'filter.range.30d': '30天',
  'filter.range.90d': '90天',
  'filter.range.365d': '365天',
  'filter.range.all': '全部',
  'filter.label': '筛选',
  'filter.groupAria': '按分组筛选',
  'filter.allGroups': '全部分组',
  'filter.memberAria': '按成员筛选',
  'filter.allMembers': '全部成员',
  'filter.deviceAria': '按设备筛选',
  'filter.allDevices': '全部设备',
  'filter.toolAria': '按 AI 工具筛选',
  'filter.allTools': '全部 AI 工具',
  'filter.modelAria': '按模型筛选',
  'filter.allModels': '全部模型',
  'filter.reset': '重置',
  'filter.apply': '完成',
  'filter.drawerTitle': '筛选条件',

  // KPI Cards
  'kpi.totalTokens': '总 Token 消耗',
  'kpi.inOut': '输入 {in} · 输出 {out}',
  'kpi.regularCache': '常规 {regular} · 缓存 {cache}',
  'kpi.tokenBreakdown': 'Token 明细',
  'kpi.apiCost': 'API 等效费用',
  'kpi.recordsCount': '{count} 条用量记录',
  'kpi.cacheHitRate': '缓存命中率',
  'kpi.estSavings': '预计节省 {amount}',
  'kpi.onlineDevicesBurn': '在线设备 / 消耗速率',
  'kpi.burnRate': '{rate} tok/小时',
  'kpi.burnRateAvg': '区间均值 {rate} tok/小时',

  // TrendChart
  'chart.trendTitle': 'Token 与费用趋势',
  'chart.trendEmpty': '当前筛选条件下暂无时序数据。',
  'chart.axisTokens': 'Tokens',
  'chart.axisUSD': '费用 (USD)',
  'chart.series.input': '输入',
  'chart.series.output': '输出',
  'chart.series.cacheRead': '缓存读取',
  'chart.series.cacheWrite': '缓存写入',
  'chart.series.cost': '费用 (USD)',
  'chart.hideCache': '隐藏缓存',
  'chart.showCache': '显示缓存',

  // BreakdownCharts
  'chart.toolTitle': 'AI 工具占比',
  'chart.toolEmpty': '暂无工具使用记录。',
  'chart.otherTools': '其他',
  'chart.otherToolsCount': '其他 ({count})',
  'chart.modelTitle': '热门模型排行',
  'chart.modelEmpty': '暂无模型使用记录。',

  // ActivityHeatmap
  'chart.heatmapTitle': '365 天活跃热力图',
  'chart.heatmapScope': '近 365 天',
  'chart.heatmapSummary': '活跃 {active} 天 · 连续 {streak} 天 · 峰值 {peak}',
  'chart.records': '记录',

  // DeviceGrid
  'device.title': '已接入设备',
  'device.summary': '{online} 台在线 · 共 {total} 台',
  'device.addDevice': '添加设备',
  'device.emptyTitle': '暂未接入任何设备',
  'device.emptyDesc': '添加你的工作站或服务器，开始采集并上报 AI Token 用量。',
  'device.addFirst': '添加第一台设备',
  'device.online': '在线',
  'device.offline': '离线',
  'device.edit': '编辑设备',
  'device.delete': '删除设备',
  'device.today': '今日消耗',
  'device.rangeTotal': '当前区间总计',
  'device.awaitingHeartbeat': '等待探针心跳',
  'device.moreActions': '更多操作',
  'device.heartbeat': '心跳 {time}',
  'device.offlineSince': '离线 · {time}',
  'device.usageShare': '占当前区间总用量 {pct}',
  'device.allToolsTitle': '全部活跃工具',
  'device.deployDocker': 'Docker',
  'device.deployBinary': '二进制',
  'device.deployUnknown': '未知',
  'device.updateStatus.pending': '等待更新',
  'device.updateStatus.downloading': '下载中',
  'device.updateStatus.applying': '应用中',
  'device.updateStatus.restarting': '重启中',
  'device.updateStatus.succeeded': '已更新',
  'device.updateStatus.failed': '更新失败',

  // AddDeviceModal
  'addDevice.title': '添加新设备',
  'addDevice.createdTitle': '设备注册成功',
  'addDevice.desc': '生成设备凭证，用于连接工作站、笔记本或服务器上的探针。',
  'addDevice.createdDesc': '请立即保存此一次性设备 Token，关闭窗口后将无法再次查看。',
  'addDevice.name': '设备名称',
  'addDevice.namePlaceholder': '例如：MacBook Pro M3、开发服务器',
  'addDevice.group': '所属分组（可选）',
  'addDevice.groupPlaceholder': '例如：engineering',
  'addDevice.tags': '标签（可选，逗号分隔）',
  'addDevice.tagsPlaceholder': '例如：macos, primary',
  'addDevice.generating': '生成中...',
  'addDevice.generate': '生成设备 Token',
  'addDevice.createFailed': '创建设备失败',
  'addDevice.oneTimeToken': '一次性设备 Token（{id}）',
  'addDevice.tabDocker': '一键 Docker 安装',
  'addDevice.tabBinary': '一键二进制安装',
  'addDevice.dockerHint': '直接复制到终端运行，将自动生成 ~/tokenpulse-agent/docker-compose.yml 并启动容器：',
  'addDevice.includeWatchtower': '附带 Watchtower Webhook（支持面板一键推送更新）',
  'addDevice.includeWatchtowerPros': '优点：支持在 Hub 面板一键推送更新 Docker 探针，无需 SSH 登录设备；仅在容器内网通信，不暴露宿主机端口。',
  'addDevice.includeWatchtowerCons': '缺点：会多运行一个 Watchtower 伴生容器，且需挂载宿主机 /var/run/docker.sock；如追求最小权限可取消勾选，后续手动更新。',
  'addDevice.linuxMac': 'Linux / macOS（systemd / launchd）：',
  'addDevice.windows': 'Windows（PowerShell）：',

  // EditDeviceModal
  'editDevice.title': '编辑设备',
  'editDevice.desc': '可随时修改设备名称、分组或标签，不影响历史用量统计数据。',
  'editDevice.name': '设备名称',
  'editDevice.namePlaceholder': '例如：MacBook Pro M3',
  'editDevice.group': '所属分组',
  'editDevice.groupPlaceholder': '例如：engineering, personal',
  'editDevice.tags': '标签（逗号分隔）',
  'editDevice.tagsPlaceholder': '例如：macos, laptop, work',
  'editDevice.save': '保存修改',
  'editDevice.updateFailed': '更新设备失败',

  // PricingModal
  'pricing.title': '模型定价与手动覆盖',
  'pricing.desc': '自动同步 LiteLLM 开源定价表（单位：美元 / 百万 Token）。手动覆盖的价格在后续同步时会被保留。',
  'pricing.searchPlaceholder': '搜索模型（如 claude-3-7-sonnet、gpt-4o、gemini-2.5）...',
  'pricing.colModel': '模型名称',
  'pricing.colInput': '输入 ($/1M)',
  'pricing.colOutput': '输出 ($/1M)',
  'pricing.cacheEstimate': '按输入价的 25% 估算',
  'pricing.colCacheRead': '缓存读取 ($/1M)',
  'pricing.colCacheWrite': '缓存写入 ($/1M)',
  'pricing.colSource': '来源',
  'pricing.colAction': '操作',
  'pricing.loading': '正在加载定价目录...',
  'pricing.empty': '未找到匹配的模型。',
  'pricing.override': '手动覆盖',
  'pricing.overrideRate': '覆盖单价',
  'pricing.loadFailed': '加载定价失败',
  'pricing.saveFailed': '保存覆盖单价失败',
  'pricing.invalidPrice': '请输入有效的非负数字单价',

  // UpdatesModal
  'updates.title': '更新中心',
  'updates.desc': '查看 Hub 与探针版本状态、更新日志，并下发远程自更新。',
  'updates.loading': '正在加载更新信息...',
  'updates.loadFailed': '加载更新信息失败',
  'updates.checkFailed': '检查更新失败',
  'updates.checkNow': '检查更新',
  'updates.checking': '检查中...',
  'updates.checkDisabled': '服务端已禁用自动版本检查 (TOKENPULSE_UPDATE_CHECK=false)',
  'updates.lastChecked': '上次检查：{time}',
  'updates.hubSection': 'Hub 服务端',
  'updates.currentVersion': '当前版本',
  'updates.latestVersion': '最新版本',
  'updates.upToDate': '已是最新',
  'updates.updateAvailable': '有新版本可用',
  'updates.updateHub': '更新 Hub',
  'updates.updatingHub': '正在触发更新...',
  'updates.confirmHubTitle': '确认将 Hub 更新至 {version}？',
  'updates.confirmHubDesc': 'Hub 将下载新版本并短暂重启，期间页面会尝试自动重连。',
  'updates.confirmAction': '确认更新',
  'updates.reconnecting': 'Hub 正在重启，等待重新连接...',
  'updates.reconnected': 'Hub 已重新连接，即将刷新页面...',
  'updates.reconnectTimeout': '重连超时，请稍后手动刷新页面。',
  'updates.hubTriggerFailed': '触发 Hub 更新失败',
  'updates.hubDockerHint': '当前 Hub 运行在 Docker 容器中且未配置 Webhook，请在宿主机运行以下命令升级：',
  'updates.webhookEnabled': 'Webhook 已启用',
  'updates.changelogSection': '更新日志',
  'updates.noChangelog': '暂无更新日志。',
  'updates.viewOnGithub': '在 GitHub 查看',
  'updates.agentsSection': '探针设备',
  'updates.updateAllAgents': '一键更新所有探针',
  'updates.updatingAllAgents': '正在下发...',
  'updates.pushUpdate': '推送更新',
  'updates.pushing': '下发中...',
  'updates.noDevices': '暂无已注册的探针设备。',
  'updates.dockerNoSelfUpdate': 'Docker 部署不支持远程自更新，请在设备端执行：',
  'updates.selfUpdateDisabled': '不支持自更新',
  'updates.agentTriggerFailed': '下发探针更新失败',
  'updates.agentsBatchResult': '已下发 {triggered} 台设备，跳过 {skipped} 台',
  'updates.outdatedCount': '{count} 台待更新',
  'updates.allUpToDate': '全部最新',
  'updates.checkResultUpToDate': '当前已是最新版本 ({version})',
  'updates.checkResultAvailable': '发现新版本 {version}，可点击更新',
  'updates.binaryOfflineHint': '设备当前离线，待设备上线后可推送远程更新',
  'updates.binaryUnwritableHint': '探针二进制所在目录不可写，无法远程自更新（请检查权限或手动升级）',
  'updates.showOlderReleases': '展开其余 {count} 个历史版本',
  'updates.hideOlderReleases': '收起历史版本',

  // ErrorBoundary
  'errorBoundary.title': '页面渲染出现异常',
  'errorBoundary.desc': '渲染面板时发生意外错误，请重试或刷新页面。',
  'errorBoundary.retry': '重试',

  // Footer
  'footer.autoRefresh': '自动刷新 30s',
  'footer.lastSync': '最后同步 {time}',
} as const;

export type TranslationKey = keyof typeof zh;

const en: Record<TranslationKey, string> = {
  'common.cancel': 'Cancel',
  'common.save': 'Save',
  'common.delete': 'Delete',
  'common.deleting': 'Deleting...',
  'common.saving': 'Saving...',
  'common.refresh': 'Refresh',
  'common.copy': 'Copy',
  'common.copied': 'Copied',
  'common.done': 'Done',
  'common.total': 'Total',
  'common.menu': 'Menu',
  'common.toggleTheme': 'Toggle theme',
  'common.toggleLanguage': 'Switch language (中/EN)',
  'common.tokens': 'Tokens',
  'common.cost': 'Cost',
  'common.never': 'Never',
  'common.unknown': 'Unknown',

  'role.admin': 'admin',
  'role.member': 'member',
  'role.guest': 'guest',

  'app.title': 'TokenPulse — AI Token Telemetry',
  'app.pricing': 'Pricing',
  'app.updates': 'Updates',
  'app.adminLogin': 'Admin Login',
  'app.signOut': 'Sign out',
  'app.accountSettings': 'Account & Settings',
  'app.themeDark': 'Dark',
  'app.themeLight': 'Light',
  'app.loadFailed': 'Failed to load analytics',
  'app.deleteFailed': 'Failed to delete device',
  'app.deleteDeviceTitle': 'Delete Device',
  'app.deleteDeviceConfirmPrefix': 'Are you sure you want to remove ',
  'app.deleteDeviceConfirmSuffix': '? All historical usage records for this device will also be deleted, and its agent token will be revoked immediately.',
  'app.deleteDeviceDoneTitle': 'Device Removed',
  'app.deleteDeviceDoneDesc': 'Device "{name}" and its historical usage records have been cleared, and its agent token is revoked. Since agents push one-way, run the command below on the target machine to stop and remove the agent:',
  'app.uninstallDocker': 'Docker Uninstall',
  'app.uninstallBinary': 'Binary Uninstall',

  'login.subtitle': 'Sign in to view AI coding token telemetry',
  'login.modalTitle': 'Admin Sign In',
  'login.modalDesc': 'Sign in to manage devices, override model pricing, or switch account view.',
  'login.identity': 'Email or Username',
  'login.identityPlaceholder': 'admin@example.com',
  'login.password': 'Password',
  'login.submit': 'Sign In',
  'login.submitting': 'Signing in...',
  'login.invalidCredentials': 'Invalid credentials',

  'filter.range.24h': '24h',
  'filter.range.7d': '7d',
  'filter.range.30d': '30d',
  'filter.range.90d': '90d',
  'filter.range.365d': '365d',
  'filter.range.all': 'All',
  'filter.label': 'Filters',
  'filter.groupAria': 'Filter by Group',
  'filter.allGroups': 'All Groups',
  'filter.memberAria': 'Filter by Member',
  'filter.allMembers': 'All Members',
  'filter.deviceAria': 'Filter by Device',
  'filter.allDevices': 'All Devices',
  'filter.toolAria': 'Filter by AI Tool',
  'filter.allTools': 'All AI Tools',
  'filter.modelAria': 'Filter by Model',
  'filter.allModels': 'All Models',
  'filter.reset': 'Reset',
  'filter.apply': 'Done',
  'filter.drawerTitle': 'Filters',

  'kpi.totalTokens': 'Total Tokens',
  'kpi.inOut': 'In {in} · Out {out}',
  'kpi.regularCache': 'Regular {regular} · Cache {cache}',
  'kpi.tokenBreakdown': 'Token Breakdown',
  'kpi.apiCost': 'API Equivalent Cost',
  'kpi.recordsCount': '{count} usage records',
  'kpi.cacheHitRate': 'Cache Hit Rate',
  'kpi.estSavings': 'Est. savings {amount}',
  'kpi.onlineDevicesBurn': 'Online Devices / Burn',
  'kpi.burnRate': '{rate} tok/hr',
  'kpi.burnRateAvg': 'Range avg {rate} tok/hr',

  'chart.trendTitle': 'Token & Cost Trend',
  'chart.trendEmpty': 'No timeseries data for the selected filters.',
  'chart.axisTokens': 'Tokens',
  'chart.axisUSD': 'USD',
  'chart.series.input': 'Input',
  'chart.series.output': 'Output',
  'chart.series.cacheRead': 'Cache Read',
  'chart.series.cacheWrite': 'Cache Write',
  'chart.series.cost': 'Cost (USD)',
  'chart.hideCache': 'Hide Cache',
  'chart.showCache': 'Show Cache',

  'chart.toolTitle': 'AI Tool Distribution',
  'chart.toolEmpty': 'No tool usage recorded yet.',
  'chart.otherTools': 'Other',
  'chart.otherToolsCount': 'Other ({count})',
  'chart.modelTitle': 'Top Models',
  'chart.modelEmpty': 'No model usage recorded yet.',

  'chart.heatmapTitle': '365-Day Activity Heatmap',
  'chart.heatmapScope': 'Last 365d',
  'chart.heatmapSummary': '{active} active · {streak}d streak · Peak {peak}',
  'chart.records': 'Records',

  'device.title': 'Connected Devices',
  'device.summary': '{online} online · {total} total',
  'device.addDevice': 'Add Device',
  'device.emptyTitle': 'No devices registered',
  'device.emptyDesc': 'Add your workstation or server to start streaming AI token telemetry.',
  'device.addFirst': 'Add First Device',
  'device.online': 'Online',
  'device.offline': 'Offline',
  'device.edit': 'Edit device',
  'device.delete': 'Delete device',
  'device.today': 'Today',
  'device.rangeTotal': 'Range Total',
  'device.awaitingHeartbeat': 'Awaiting heartbeat',
  'device.moreActions': 'More actions',
  'device.heartbeat': 'Heartbeat {time}',
  'device.offlineSince': 'Offline · {time}',
  'device.usageShare': '{pct} of range total',
  'device.allToolsTitle': 'All active tools',
  'device.deployDocker': 'Docker',
  'device.deployBinary': 'Binary',
  'device.deployUnknown': 'Unknown',
  'device.updateStatus.pending': 'Pending',
  'device.updateStatus.downloading': 'Downloading',
  'device.updateStatus.applying': 'Applying',
  'device.updateStatus.restarting': 'Restarting',
  'device.updateStatus.succeeded': 'Updated',
  'device.updateStatus.failed': 'Update failed',

  'addDevice.title': 'Add New Device',
  'addDevice.createdTitle': 'Device Registered',
  'addDevice.desc': 'Create a device credential to connect a workstation, laptop, or server agent.',
  'addDevice.createdDesc': 'Save this one-time device token now — it will not be shown again.',
  'addDevice.name': 'Device Name',
  'addDevice.namePlaceholder': 'e.g. MacBook Pro M3, Dev Server',
  'addDevice.group': 'Group (optional)',
  'addDevice.groupPlaceholder': 'e.g. engineering',
  'addDevice.tags': 'Tags (optional)',
  'addDevice.tagsPlaceholder': 'e.g. macos, primary',
  'addDevice.generating': 'Generating...',
  'addDevice.generate': 'Generate Device Token',
  'addDevice.createFailed': 'Failed to create device',
  'addDevice.oneTimeToken': 'One-time Device Token ({id})',
  'addDevice.tabDocker': 'One-Line Docker Install',
  'addDevice.tabBinary': 'One-Line Binary Install',
  'addDevice.dockerHint': 'Paste directly into your terminal to generate ~/tokenpulse-agent/docker-compose.yml and start the container:',
  'addDevice.includeWatchtower': 'Include Watchtower Webhook (enable panel one-click updates)',
  'addDevice.includeWatchtowerPros': 'Pros: Enables one-click Docker agent updates from the Hub panel without SSH; internal Docker network only with no host ports exposed.',
  'addDevice.includeWatchtowerCons': 'Cons: Runs an extra Watchtower sidecar mounting /var/run/docker.sock; uncheck for least privilege and update manually.',
  'addDevice.linuxMac': 'Linux / macOS (systemd / launchd):',
  'addDevice.windows': 'Windows (PowerShell):',

  'editDevice.title': 'Edit Device',
  'editDevice.desc': 'Rename or re-categorize this device without affecting its historical usage records.',
  'editDevice.name': 'Device Name',
  'editDevice.namePlaceholder': 'e.g. MacBook Pro M3',
  'editDevice.group': 'Group',
  'editDevice.groupPlaceholder': 'e.g. engineering, personal',
  'editDevice.tags': 'Tags (comma-separated)',
  'editDevice.tagsPlaceholder': 'e.g. macos, laptop, work',
  'editDevice.save': 'Save Changes',
  'editDevice.updateFailed': 'Failed to update device',

  'pricing.title': 'Model Pricing & Overrides',
  'pricing.desc': 'Rates synced from LiteLLM (shown in USD per 1M tokens). Manual overrides are preserved across syncs.',
  'pricing.searchPlaceholder': 'Search model (e.g. claude-3-7-sonnet, gpt-4o, gemini-2.5)...',
  'pricing.colModel': 'Model',
  'pricing.colInput': 'Input ($/1M)',
  'pricing.colOutput': 'Output ($/1M)',
  'pricing.cacheEstimate': 'Estimated at 25% of the input rate',
  'pricing.colCacheRead': 'Cache Read ($/1M)',
  'pricing.colCacheWrite': 'Cache Write ($/1M)',
  'pricing.colSource': 'Source',
  'pricing.colAction': 'Action',
  'pricing.loading': 'Loading pricing catalog...',
  'pricing.empty': 'No matching models found.',
  'pricing.override': 'override',
  'pricing.overrideRate': 'Override rate',
  'pricing.loadFailed': 'Failed to load pricing',
  'pricing.saveFailed': 'Failed to save override',
  'pricing.invalidPrice': 'Please enter valid non-negative numbers for all price fields',

  'updates.title': 'Update Center',
  'updates.desc': 'Check Hub and agent versions, review release notes, and trigger remote self-updates.',
  'updates.loading': 'Loading update status...',
  'updates.loadFailed': 'Failed to load updates',
  'updates.checkFailed': 'Failed to check for updates',
  'updates.checkNow': 'Check for Updates',
  'updates.checking': 'Checking...',
  'updates.checkDisabled': 'Automatic update check is disabled on the server (TOKENPULSE_UPDATE_CHECK=false)',
  'updates.lastChecked': 'Last checked: {time}',
  'updates.hubSection': 'Hub Server',
  'updates.currentVersion': 'Current',
  'updates.latestVersion': 'Latest',
  'updates.upToDate': 'Up to date',
  'updates.updateAvailable': 'Update available',
  'updates.updateHub': 'Update Hub',
  'updates.updatingHub': 'Triggering update...',
  'updates.confirmHubTitle': 'Confirm updating Hub to {version}?',
  'updates.confirmHubDesc': 'Hub will download the new release and briefly restart. This page will poll until it reconnects.',
  'updates.confirmAction': 'Confirm Update',
  'updates.reconnecting': 'Hub is restarting, waiting to reconnect...',
  'updates.reconnected': 'Hub reconnected! Reloading page...',
  'updates.reconnectTimeout': 'Reconnect timed out. Please refresh the page manually.',
  'updates.hubTriggerFailed': 'Failed to trigger Hub update',
  'updates.hubDockerHint': 'Hub is running in Docker without a webhook configured. Run on the host to upgrade:',
  'updates.webhookEnabled': 'Webhook Enabled',
  'updates.changelogSection': 'Changelog',
  'updates.noChangelog': 'No release notes available.',
  'updates.viewOnGithub': 'View on GitHub',
  'updates.agentsSection': 'Connected Agents',
  'updates.updateAllAgents': 'Update All Agents',
  'updates.updatingAllAgents': 'Dispatching...',
  'updates.pushUpdate': 'Push Update',
  'updates.pushing': 'Pushing...',
  'updates.noDevices': 'No devices registered yet.',
  'updates.dockerNoSelfUpdate': 'Docker agents do not support remote self-update. Run on the device:',
  'updates.selfUpdateDisabled': 'Self-update unavailable',
  'updates.agentTriggerFailed': 'Failed to trigger agent update',
  'updates.agentsBatchResult': 'Triggered {triggered} device(s), skipped {skipped}',
  'updates.outdatedCount': '{count} outdated',
  'updates.allUpToDate': 'All up to date',
  'updates.checkResultUpToDate': 'Already up to date ({version})',
  'updates.checkResultAvailable': 'New version {version} is available',
  'updates.binaryOfflineHint': 'Device is offline; remote update can be pushed once online',
  'updates.binaryUnwritableHint': 'Binary directory is not writable; remote self-update is unavailable (check permissions or upgrade manually)',
  'updates.showOlderReleases': 'Show {count} older release(s)',
  'updates.hideOlderReleases': 'Hide older releases',

  'errorBoundary.title': 'Something went wrong',
  'errorBoundary.desc': 'An unexpected error occurred while rendering the dashboard.',
  'errorBoundary.retry': 'Retry',

  'footer.autoRefresh': 'Auto-refresh 30s',
  'footer.lastSync': 'Last synced {time}',
};

const DICTS: Record<Locale, Record<TranslationKey, string>> = { zh, en };

interface I18nContextValue {
  locale: Locale;
  setLocale: (next: Locale) => void;
  toggleLocale: () => void;
  t: (key: TranslationKey, vars?: Record<string, string | number>) => string;
}

const I18nContext = React.createContext<I18nContextValue | null>(null);

function getInitialLocale(): Locale {
  if (typeof window !== 'undefined') {
    const stored = window.localStorage.getItem(LOCALE_STORAGE_KEY);
    if (stored === 'zh' || stored === 'en') return stored;
  }
  return 'zh';
}

export function I18nProvider({ children }: { children: React.ReactNode }) {
  const [locale, setLocaleState] = React.useState<Locale>(getInitialLocale);

  React.useEffect(() => {
    document.documentElement.lang = locale === 'zh' ? 'zh-CN' : 'en';
    document.title = DICTS[locale]['app.title'];
    window.localStorage.setItem(LOCALE_STORAGE_KEY, locale);
  }, [locale]);

  const setLocale = React.useCallback((next: Locale) => setLocaleState(next), []);
  const toggleLocale = React.useCallback(
    () => setLocaleState((prev) => (prev === 'zh' ? 'en' : 'zh')),
    []
  );

  const t = React.useCallback(
    (key: TranslationKey, vars?: Record<string, string | number>) => {
      let text = DICTS[locale][key] ?? DICTS.en[key] ?? key;
      if (vars) {
        for (const [k, v] of Object.entries(vars)) {
          text = text.split(`{${k}}`).join(String(v));
        }
      }
      return text;
    },
    [locale]
  );

  return (
    <I18nContext.Provider value={{ locale, setLocale, toggleLocale, t }}>
      {children}
    </I18nContext.Provider>
  );
}

export function useI18n() {
  const ctx = React.useContext(I18nContext);
  if (!ctx) {
    throw new Error('useI18n must be used within I18nProvider');
  }
  return ctx;
}
