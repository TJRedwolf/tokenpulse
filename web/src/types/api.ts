export type TimeRange =
  | '24h' | '7d' | '30d' | '90d' | '365d' | 'all'
  | 'today' | 'yesterday' | 'this_week' | 'last_week' | 'this_month' | 'last_month' | 'custom';

export interface UserRecord {
  id: string;
  email: string;
  username?: string;
  name?: string;
  role?: 'admin' | 'member' | string;
  team_group?: string;
  share_team_view?: boolean;
}

export interface AuthResponse {
  token: string;
  record: UserRecord;
}

export interface PublicConfigResponse {
  public_readonly: boolean;
  hub_version?: string;
  versioned_downloads?: boolean;
  fx_rates?: Record<string, number>;
  fx_sources?: Record<string, string>;
  fx_updated_at?: string;
  fx_sync_enabled?: boolean;
}

export interface SyncFXResponse {
  fx_rates?: Record<string, number>;
  fx_sources?: Record<string, string>;
  fx_updated_at?: string;
  fx_sync_enabled: boolean;
}

export interface KPISummary {
  total_tokens: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  total_cost_usd: number;
  input_cost_usd?: number;
  output_cost_usd?: number;
  cache_read_cost_usd?: number;
  cache_write_cost_usd?: number;
  cost_unavailable?: boolean;
  partial_cost?: boolean;
  record_count: number;
  active_devices: number;
  cache_hit_rate?: number;
  cache_savings_usd?: number;
  burn_rate_tokens_per_hour?: number;
}

export interface TimeseriesPoint {
  timestamp: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  total_tokens: number;
  cost_usd: number;
  input_cost_usd?: number;
  output_cost_usd?: number;
  cache_read_cost_usd?: number;
  cache_write_cost_usd?: number;
  cost_unavailable?: boolean;
}

export interface BreakdownItem {
  key: string;
  label?: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  total_tokens: number;
  cost_usd: number;
  cost_unavailable?: boolean;
  partial_cost?: boolean;
  cache_savings_usd?: number;
  record_count: number;
}

export interface ToolModelBreakdown {
  tool: string;
  model: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  total_tokens: number;
  cost_usd: number;
  input_cost_usd?: number;
  output_cost_usd?: number;
  cache_read_cost_usd?: number;
  cache_write_cost_usd?: number;
  cost_unavailable?: boolean;
  partial_cost?: boolean;
  cache_savings_usd?: number;
  record_count: number;
}

export interface SeriesPoint {
  timestamp: string;
  total_tokens: number;
  cost_usd: number;
  cost_unavailable?: boolean;
}

export interface DimensionSeries {
  key: string;
  label?: string;
  points: SeriesPoint[];
}

export interface OwnerSummary {
  owner_id: string;
  owner_name: string;
  email?: string;
  team_group?: string;
  device_count: number;
  online_devices: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  total_tokens: number;
  cost_usd: number;
  cost_unavailable?: boolean;
  partial_cost?: boolean;
  cache_savings_usd?: number;
  record_count: number;
}

export interface DeviceHealthSummary {
  status: 'ok' | 'warning' | 'error' | 'historical' | 'unknown';
  issue_count?: number;
  issue_codes?: string[];
  shared_root_error?: boolean;
  upload_failures?: number;
  error_tools?: string[];
}

export interface DeviceSummary {
  device_id: string;
  device_name: string;
  os?: string;
  os_distro?: string;
  arch?: string;
  agent_version?: string;
  last_seen_at?: string;
  online: boolean;
  disabled?: boolean;
  total_tokens: number;
  cost_usd: number;
  cost_unavailable?: boolean;
  partial_cost?: boolean;
  today_tokens?: number;
  today_cost_usd?: number;
  today_cost_unavailable?: boolean;
  today_partial_cost?: boolean;
  active_tools?: string[];
  group_name?: string;
  tags?: string[];
  owner?: string;
  owner_name?: string;
  deploy_mode?: 'docker' | 'binary' | 'unknown' | string;
  can_self_update?: boolean;
  desired_version?: string;
  update_status?: string;
  update_error?: string;
  sparkline_24h?: number[];
  health_summary?: DeviceHealthSummary;
}

export interface HeatmapDay {
  date: string;
  total_tokens: number;
  cost_usd: number;
  cost_unavailable?: boolean;
  record_count: number;
}

export interface ActivitySlot {
  weekday: number; // 0=Mon .. 6=Sun
  hour: number; // 0..23
  total_tokens: number;
  cost_usd: number;
  cost_unavailable?: boolean;
  record_count: number;
}

export interface OwnerOption {
  id: string;
  label?: string;
  name?: string;
  email?: string;
  team_group?: string;
}

export interface FilterOptions {
  tools: string[];
  models: string[];
  devices: DeviceSummary[];
  groups?: string[];
  tags?: string[];
  owners?: Array<string | OwnerOption>;
}

export interface AnalyticsPeriod {
  from?: string;
  to: string;
  tz: string;
  bucket: 'day' | 'hour';
  approximate: boolean;
}

export interface AnalyticsPrevious {
  period: AnalyticsPeriod;
  kpi: KPISummary;
  timeseries: TimeseriesPoint[];
  available: boolean;
  pricing_coverage?: PricingCoverage;
}

export interface AnalyticsResponse {
  period?: AnalyticsPeriod;
  previous?: AnalyticsPrevious;
  kpi: KPISummary;
  timeseries: TimeseriesPoint[];
  tool_timeseries?: DimensionSeries[];
  model_timeseries?: DimensionSeries[];
  by_tool: BreakdownItem[];
  by_model: BreakdownItem[];
  by_tool_model?: ToolModelBreakdown[];
  by_owner?: OwnerSummary[];
  by_project?: BreakdownItem[];
  by_session?: SessionUsage[];
  detail?: UsageDetail;
  by_device: DeviceSummary[];
  heatmap: HeatmapDay[];
  activity_rhythm?: ActivitySlot[];
  filters: FilterOptions;
  pricing_coverage?: PricingCoverage;
}

export interface SessionUsage {
  key: string;
  device_id: string;
  tool: string;
  total_tokens: number;
  record_count: number;
  first_at: string;
  last_at: string;
}

export interface UsageDetail {
  first_at?: string;
  last_at?: string;
  archived: boolean;
  previous_archived?: boolean;
  projects_truncated: boolean;
  sessions_truncated: boolean;
  unidentified_session_tokens: number;
}

export interface PricingCoverage {
  reported_tokens: number;
  estimated_tokens: number;
  unpriced_tokens: number;
  archived_tokens: number;
  coverage_rate: number | null;
  unpriced_models: Array<{ model: string; total_tokens: number }>;
}

export interface AnalyticsQuery {
  range: TimeRange;
  from?: string;
  to?: string;
  tz?: string;
  compare?: 'previous';
  group?: string;
  tag?: string;
  owner?: string;
  device?: string;
  tool?: string;
  model?: string;
  project?: string;
  session?: string;
}

export interface DeviceRecord {
  id: string;
  name: string;
  owner?: string;
  group_name?: string;
  tags?: string[];
  os?: string;
  os_distro?: string;
  arch?: string;
  agent_version?: string;
  active_tools?: string[];
  last_seen?: string;
  online?: boolean;
  disabled?: boolean;
  deploy_mode?: 'docker' | 'binary' | 'unknown' | string;
  can_self_update?: boolean;
  desired_version?: string;
  update_status?: string;
  update_error?: string;
}

export interface ToolHealth {
  tool: string;
  detected: boolean;
  readable: boolean;
  last_scan_at?: string;
  last_collected_at?: string;
  read_errors: number;
  parse_errors?: number;
  status: 'unknown' | 'not_found' | 'idle' | 'ok' | 'read_error' | 'parse_error';
}

export interface DeviceHealthResponse {
  online: boolean;
  disabled: boolean;
  historical: boolean;
  last_seen_at?: string;
  received_at?: string;
  collection_health?: {
    started_at: string;
    heartbeat_interval_ms?: number;
    shared_root_error?: boolean;
    last_upload_at?: string;
    pending_records: number;
    upload_failures: number;
    tools: ToolHealth[];
  };
}

export interface CreateDeviceRequest {
  name: string;
  group_name?: string;
  tags?: string[];
}

export interface CreateDeviceResponse {
  device_id: string;
  device_token: string;
  name: string;
  group_name?: string;
  tags?: string[];
}

export interface UpdateDeviceRequest {
  name?: string;
  group_name?: string;
  tags?: string[];
  disabled?: boolean;
}

export interface RotateDeviceTokenResponse {
  device_id: string;
  device_token: string;
}

export interface SyncPricingResponse {
  ok: boolean;
  synced: number;
  backfilled: number;
}

export interface UserProfileResponse {
  id: string;
  email: string;
  name?: string;
  role: string;
  team_group?: string;
  share_team_view: boolean;
  project_aliases?: Record<string, string>;
}

export interface UpdateProfileRequest {
  name?: string;
  share_team_view?: boolean;
  project_aliases?: Record<string, string>;
}

export type ProfileCardKind = 'overview' | 'stats' | 'heatmap' | 'trend' | 'tools' | 'models' | 'badge';
export type ProfileCardTheme = 'auto' | 'dark' | 'light';
export type ProfileCardSkin = 'default' | 'github' | 'tokyo' | 'dracula' | 'nord' | 'catppuccin';
export type ProfileCardRange = 'all' | '365d' | '30d';
export type ProfileBadgeMetric = 'tokens' | '30d' | 'streak' | 'active';

export interface ProfileCardQuery {
  kind: ProfileCardKind;
  tz: string;
  locale: 'zh' | 'en';
  theme: ProfileCardTheme;
  skin?: ProfileCardSkin;
  accent?: string;
  compact?: boolean;
  metric?: ProfileBadgeMetric;
  range?: ProfileCardRange;
  show_cost?: boolean;
  hide_border?: boolean;
  transparent_bg?: boolean;
}

export interface ProfilePageSettings {
  enabled: boolean;
  username: string;
  nickname: string;
  bio: string;
  website: string;
  tz: string;
  overview: boolean;
  stats: boolean;
  heatmap: boolean;
  tools: boolean;
  models: boolean;
  trend: boolean;
  badge: boolean;
  badge_metrics?: ProfileBadgeMetric[];
  breakdown_range: ProfileCardRange;
  show_cost: boolean;
  theme?: ProfileCardTheme | '';
  skin?: ProfileCardSkin | '';
  accent?: string;
  compact?: boolean;
  hide_border?: boolean;
  transparent_bg?: boolean;
}

export interface ModelPrice {
  id?: string;
  model: string;
  input_cost_per_token: number;
  output_cost_per_token: number;
  cache_read_cost_per_token: number;
  cache_read_price_set?: boolean;
  cache_write_cost_per_token: number;
  source: 'litellm' | 'manual' | string;
  is_override: boolean;
  updated_at?: string;
}

export interface UpdatePriceRequest {
  model: string;
  input_cost_per_token: number;
  output_cost_per_token: number;
  cache_read_cost_per_token: number;
  cache_read_price_set?: boolean;
  cache_write_cost_per_token: number;
  is_override: boolean;
}

export interface ReleaseNoteDTO {
  version: string;
  tag_name: string;
  name: string;
  body: string;
  html_url: string;
  published_at: string;
}

export interface HubUpdateInfo {
  current_version: string;
  latest_version?: string;
  update_available: boolean;
  deploy_mode: 'docker' | 'binary' | 'unknown' | string;
  can_self_update: boolean;
  webhook_enabled: boolean;
  update_status?: string;
  update_error?: string;
}

export interface UpdatesResponse {
  hub: HubUpdateInfo;
  latest_release?: ReleaseNoteDTO;
  changelog?: ReleaseNoteDTO[];
  checked_at?: string;
  check_enabled: boolean;
  check_error?: string;
  outdated_devices: number;
}

export interface TriggerUpdateResponse {
  ok: boolean;
  target_version?: string;
  status?: string;
  message?: string;
  triggered: number;
  skipped: number;
}

export type NotificationChannelType =
  | 'webhook'
  | 'telegram'
  | 'feishu'
  | 'wecom'
  | 'dingtalk'
  | 'discord';
export type NotifyScope = 'personal' | 'team' | 'global';
export type DeviceAlertScope = 'personal' | 'global';
export type BudgetMetric = 'tokens' | 'cost';
export type BudgetPeriod = 'day' | 'week' | 'month';
export type ReportFrequency = 'daily' | 'weekly' | 'monthly';

export interface NotificationChannelDTO {
  id: string;
  name: string;
  type: NotificationChannelType;
  url_masked?: string;
  chat_id?: string;
  secret_set: boolean;
  enabled: boolean;
  last_status?: 'ok' | 'error' | string;
  last_error?: string;
  last_sent_at?: string;
}

export interface UpsertNotificationChannelRequest {
  name?: string;
  type?: NotificationChannelType;
  url?: string;
  chat_id?: string;
  secret?: string;
  enabled?: boolean;
}

export interface NotificationActionResponse {
  ok: boolean;
  error?: string;
}

export interface BudgetDTO {
  id: string;
  name: string;
  scope: NotifyScope;
  team_group?: string;
  metric: BudgetMetric;
  period: BudgetPeriod;
  limit: number;
  thresholds: number[];
  tz: string;
  locale: 'zh' | 'en';
  channel_ids: string[];
  enabled: boolean;
  last_error?: string;
}

export interface UpsertBudgetRequest {
  name?: string;
  scope?: NotifyScope;
  team_group?: string;
  metric?: BudgetMetric;
  period?: BudgetPeriod;
  limit?: number;
  thresholds?: number[];
  tz?: string;
  locale?: 'zh' | 'en';
  channel_ids?: string[];
  enabled?: boolean;
}

export interface BudgetStatus {
  budget_id: string;
  name: string;
  scope: NotifyScope;
  team_group?: string;
  metric: BudgetMetric;
  period: BudgetPeriod;
  limit: number;
  used: number;
  ratio: number;
  period_start: string;
  period_end: string;
  approximate: boolean;
  cost_unavailable?: boolean;
  partial_cost?: boolean;
}

export interface ReportScheduleDTO {
  id: string;
  name: string;
  scope: NotifyScope;
  team_group?: string;
  frequency: ReportFrequency;
  hour: number;
  weekday: number;
  month_day?: number;
  tz: string;
  include_cost: boolean;
  locale: 'zh' | 'en';
  channel_ids: string[];
  enabled: boolean;
  last_sent_at?: string;
  last_error?: string;
}

export interface UpsertReportScheduleRequest {
  name?: string;
  scope?: NotifyScope;
  team_group?: string;
  frequency?: ReportFrequency;
  hour?: number;
  weekday?: number;
  month_day?: number;
  tz?: string;
  include_cost?: boolean;
  locale?: 'zh' | 'en';
  channel_ids?: string[];
  enabled?: boolean;
}

export interface DeviceAlertDTO {
  id: string;
  name: string;
  scope: DeviceAlertScope;
  device_ids: string[];
  offline_minutes: number;
  notify_recovery: boolean;
  include_health_errors: boolean;
  tz: string;
  locale: 'zh' | 'en';
  channel_ids: string[];
  enabled: boolean;
  last_triggered_at?: string;
  last_error?: string;
}

export interface UpsertDeviceAlertRequest {
  name?: string;
  scope?: DeviceAlertScope;
  device_ids?: string[];
  offline_minutes?: number;
  notify_recovery?: boolean;
  include_health_errors?: boolean;
  tz?: string;
  locale?: 'zh' | 'en';
  channel_ids?: string[];
  enabled?: boolean;
}
