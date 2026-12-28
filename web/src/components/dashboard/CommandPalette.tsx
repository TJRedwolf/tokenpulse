import * as React from 'react';
import {
  ArrowUpCircle,
  BadgeDollarSign,
  Bell,
  ChartSpline,
  Coins,
  FileJson,
  FileSpreadsheet,
  Folder,
  IdCard,
  Languages,
  LayoutDashboard,
  Moon,
  Plus,
  RefreshCw,
  RotateCcw,
  Search,
  Server,
  Sun,
  X,
} from 'lucide-react';
import { ModelIcon, ToolIcon } from '@/components/icons/BrandIcon';
import { OsPlatformIcon } from '@/components/icons/PlatformIcon';
import { useAuth } from '@/contexts/AuthContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { canAccessTab, type DashboardTab } from '@/lib/dashboardNav';
import { cn } from '@/lib/utils';
import type { FilterOptions } from '@/types/api';

interface CommandItem {
  id: string;
  group: string;
  label: string;
  keywords: string;
  hint?: string;
  icon: React.ReactNode;
  run: () => void;
}

export interface CommandPaletteProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  filters?: FilterOptions;
  hasActiveFilters: boolean;
  onSelectTab: (tab: DashboardTab) => void;
  onFilterTool: (tool: string) => void;
  onFilterModel: (model: string) => void;
  onFilterDevice: (deviceId: string) => void;
  onFilterGroup: (group: string) => void;
  onClearFilters: () => void;
  onAddDevice?: () => void;
  onRefresh: () => void;
  onOpenCurrency: () => void;
  onExport?: (format: 'csv' | 'json') => void;
}

export function CommandPalette({
  open,
  onOpenChange,
  filters,
  hasActiveFilters,
  onSelectTab,
  onFilterTool,
  onFilterModel,
  onFilterDevice,
  onFilterGroup,
  onClearFilters,
  onAddDevice,
  onRefresh,
  onOpenCurrency,
  onExport,
}: CommandPaletteProps) {
  const { isAuthenticated } = useAuth();
  const { theme, toggleTheme } = useTheme();
  const { toggleLocale, t } = useI18n();

  const [query, setQuery] = React.useState('');
  const [selectedIndex, setSelectedIndex] = React.useState(0);
  const inputRef = React.useRef<HTMLInputElement | null>(null);
  const listRef = React.useRef<HTMLDivElement | null>(null);

  React.useEffect(() => {
    const onGlobalKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        onOpenChange(!open);
      }
    };
    window.addEventListener('keydown', onGlobalKeyDown);
    return () => window.removeEventListener('keydown', onGlobalKeyDown);
  }, [open, onOpenChange]);

  React.useEffect(() => {
    if (open) {
      setQuery('');
      setSelectedIndex(0);
      window.requestAnimationFrame(() => inputRef.current?.focus());
    }
  }, [open]);

  const allItems = React.useMemo<CommandItem[]>(() => {
    const items: CommandItem[] = [];
    const closeAnd = (fn: () => void) => () => {
      onOpenChange(false);
      fn();
    };

    const pageDefs: Array<{
      id: DashboardTab;
      label: string;
      keywords: string;
      icon: React.ComponentType<{ className?: string }>;
    }> = [
      { id: 'overview', label: t('nav.overview'), keywords: 'overview dashboard home 总览 首页', icon: LayoutDashboard },
      { id: 'analytics', label: t('nav.analytics'), keywords: 'analytics efficiency rhythm matrix 深度分析 效率 节奏 矩阵', icon: ChartSpline },
      { id: 'devices', label: t('nav.devices'), keywords: 'devices agents hosts 设备 探针', icon: Server },
      { id: 'notifications', label: t('notify.menuItem'), keywords: 'budgets notifications alerts webhook telegram 预算 通知 告警 报告', icon: Bell },
      { id: 'pricing', label: t('app.pricing'), keywords: 'pricing cost rates litellm 定价 费率 单价 模型', icon: BadgeDollarSign },
      { id: 'updates', label: t('app.updates'), keywords: 'updates version release upgrade 更新 版本 升级', icon: ArrowUpCircle },
      { id: 'cards', label: t('cards.title'), keywords: 'profile cards svg badge github 个人主页 卡片 徽章', icon: IdCard },
    ];
    const renderGlyph = (Icon: React.ComponentType<{ className?: string }>) => (
      <Icon className="h-4 w-4" />
    );

    for (const p of pageDefs) {
      if (!canAccessTab(p.id, isAuthenticated)) continue;
      items.push({
        id: `page:${p.id}`,
        group: t('cmd.groupPages'),
        label: p.label,
        keywords: `${p.label} ${p.keywords}`,
        icon: renderGlyph(p.icon),
        run: closeAnd(() => onSelectTab(p.id)),
      });
    }

    if (onAddDevice && isAuthenticated) {
      items.push({
        id: 'action:add-device',
        group: t('cmd.groupActions'),
        label: t('cmd.actionAddDevice'),
        keywords: 'add device install token 添加设备 安装',
        icon: renderGlyph(Plus),
        run: closeAnd(onAddDevice),
      });
    }
    if (hasActiveFilters) {
      items.push({
        id: 'action:clear-filters',
        group: t('cmd.groupActions'),
        label: t('cmd.actionClearFilters'),
        keywords: 'clear reset filters 清除 重置 筛选',
        icon: renderGlyph(RotateCcw),
        run: closeAnd(onClearFilters),
      });
    }
    items.push(
      {
        id: 'action:refresh',
        group: t('cmd.groupActions'),
        label: t('cmd.actionRefresh'),
        keywords: 'refresh reload sync 刷新 同步',
        icon: renderGlyph(RefreshCw),
        run: closeAnd(onRefresh),
      },
      {
        id: 'action:currency',
        group: t('cmd.groupActions'),
        label: t('cmd.actionCurrency'),
        keywords: 'currency usd cny eur fx 币种 汇率',
        icon: renderGlyph(Coins),
        run: closeAnd(onOpenCurrency),
      },
      {
        id: 'action:theme',
        group: t('cmd.groupActions'),
        label: t('common.toggleTheme'),
        keywords: 'theme dark light appearance 主题 深色 浅色',
        icon: renderGlyph(theme === 'dark' ? Sun : Moon),
        run: closeAnd(toggleTheme),
      },
      {
        id: 'action:locale',
        group: t('cmd.groupActions'),
        label: t('common.toggleLanguage'),
        keywords: 'language locale zh en 语言 中文 English',
        icon: renderGlyph(Languages),
        run: closeAnd(toggleLocale),
      }
    );
    if (onExport) {
      items.push(
        {
          id: 'action:export-csv',
          group: t('cmd.groupActions'),
          label: t('cmd.actionExportCsv'),
          keywords: 'export csv download 导出',
          icon: renderGlyph(FileSpreadsheet),
          run: closeAnd(() => onExport('csv')),
        },
        {
          id: 'action:export-json',
          group: t('cmd.groupActions'),
          label: t('cmd.actionExportJson'),
          keywords: 'export json download 导出',
          icon: renderGlyph(FileJson),
          run: closeAnd(() => onExport('json')),
        }
      );
    }

    for (const tool of filters?.tools ?? []) {
      items.push({
        id: `tool:${tool}`,
        group: t('cmd.groupTools'),
        label: tool,
        keywords: `tool ${tool} 工具`,
        icon: <ToolIcon tool={tool} className="h-4 w-4 text-current" />,
        run: closeAnd(() => onFilterTool(tool)),
      });
    }
    for (const model of filters?.models ?? []) {
      items.push({
        id: `model:${model}`,
        group: t('cmd.groupModels'),
        label: model,
        keywords: `model ${model} 模型`,
        icon: <ModelIcon model={model} className="h-4 w-4 text-current" />,
        run: closeAnd(() => onFilterModel(model)),
      });
    }
    for (const dev of filters?.devices ?? []) {
      const name = dev.device_name || dev.device_id;
      items.push({
        id: `device:${dev.device_id}`,
        group: t('cmd.groupDevices'),
        label: name,
        hint: dev.group_name || (dev.online ? t('device.online') : t('device.offline')),
        keywords: `device ${name} ${dev.group_name ?? ''} ${(dev.tags ?? []).join(' ')} 设备`,
        icon: (
          <OsPlatformIcon
            os={dev.os}
            osDistro={dev.os_distro}
            deployMode={dev.deploy_mode}
            showDockerBadge
            className="h-4 w-4 text-current"
          />
        ),
        run: closeAnd(() => onFilterDevice(dev.device_id)),
      });
    }
    for (const group of filters?.groups ?? []) {
      items.push({
        id: `group:${group}`,
        group: t('cmd.groupGroups'),
        label: group,
        keywords: `group ${group} 分组`,
        icon: renderGlyph(Folder),
        run: closeAnd(() => onFilterGroup(group)),
      });
    }
    return items;
  }, [
    filters,
    hasActiveFilters,
    isAuthenticated,
    onAddDevice,
    onClearFilters,
    onExport,
    onFilterDevice,
    onFilterGroup,
    onFilterModel,
    onFilterTool,
    onOpenChange,
    onOpenCurrency,
    onRefresh,
    onSelectTab,
    t,
    theme,
    toggleLocale,
    toggleTheme,
  ]);

  const filtered = React.useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return allItems.slice(0, 40);
    const terms = q.split(/\s+/);
    return allItems
      .filter((item) => {
        const hay = `${item.label} ${item.keywords} ${item.group}`.toLowerCase();
        return terms.every((term) => hay.includes(term));
      })
      .slice(0, 40);
  }, [allItems, query]);

  React.useEffect(() => {
    setSelectedIndex(0);
  }, [query]);

  React.useEffect(() => {
    const activeEl = listRef.current?.querySelector<HTMLElement>('[data-selected="true"]');
    activeEl?.scrollIntoView({ block: 'nearest' });
  }, [selectedIndex]);

  if (!open) return null;

  const grouped: Array<{ group: string; items: Array<{ item: CommandItem; index: number }> }> = [];
  const groupIndex = new Map<string, number>();
  filtered.forEach((item, index) => {
    let idx = groupIndex.get(item.group);
    if (idx === undefined) {
      idx = grouped.length;
      groupIndex.set(item.group, idx);
      grouped.push({ group: item.group, items: [] });
    }
    grouped[idx].items.push({ item, index });
  });

  const handleKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'Escape') {
      e.preventDefault();
      onOpenChange(false);
    } else if (e.key === 'ArrowDown') {
      e.preventDefault();
      setSelectedIndex((prev) => (filtered.length === 0 ? 0 : (prev + 1) % filtered.length));
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      setSelectedIndex((prev) =>
        filtered.length === 0 ? 0 : (prev - 1 + filtered.length) % filtered.length
      );
    } else if (e.key === 'Enter' && filtered[selectedIndex]) {
      e.preventDefault();
      filtered[selectedIndex].run();
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center px-4 pt-[12vh]"
      role="dialog"
      aria-modal="true"
      aria-label={t('cmd.triggerPlaceholder')}
      onKeyDown={handleKeyDown}
    >
      <div
        className="fixed inset-0 bg-black/65 backdrop-blur-xs"
        onClick={() => onOpenChange(false)}
      />
      <div className="relative z-10 flex max-h-[70vh] w-full max-w-xl flex-col overflow-hidden rounded-2xl border border-border-strong bg-card text-card-foreground shadow-2xl">
        <div className="flex items-center gap-2.5 border-b border-border px-4 py-3">
          <Search className="h-4 w-4 shrink-0 text-muted-foreground" />
          <input
            ref={inputRef}
            type="text"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={t('cmd.inputPlaceholder')}
            className="min-w-0 flex-1 bg-transparent text-sm text-foreground placeholder:text-muted-foreground focus:outline-none"
          />
          {query && (
            <button
              type="button"
              onClick={() => setQuery('')}
              aria-label={t('common.close')}
              className="rounded-md p-1 text-muted-foreground hover:bg-surface-2 hover:text-foreground"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          )}
          <kbd className="hidden rounded border border-border bg-surface-2 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground sm:inline">
            ESC
          </kbd>
        </div>

        <div ref={listRef} className="flex-1 overflow-y-auto p-2">
          {filtered.length === 0 ? (
            <div className="py-10 text-center text-xs text-muted-foreground">{t('cmd.empty')}</div>
          ) : (
            grouped.map((sec) => (
              <div key={sec.group} className="mb-2 last:mb-0">
                <div className="px-2.5 py-1 text-[11px] font-medium text-muted-foreground">
                  {sec.group}
                </div>
                <div className="space-y-0.5">
                  {sec.items.map(({ item, index }) => {
                    const active = index === selectedIndex;
                    return (
                      <button
                        key={item.id}
                        type="button"
                        data-selected={active}
                        onMouseEnter={() => setSelectedIndex(index)}
                        onClick={item.run}
                        className={cn(
                          'flex w-full cursor-pointer items-center gap-2.5 rounded-lg px-2.5 py-2 text-left text-[13px] transition-colors',
                          active
                            ? 'bg-surface-3 font-medium text-foreground'
                            : 'text-foreground/85 hover:bg-surface-2'
                        )}
                      >
                        <span
                          className={cn(
                            'flex h-4 w-4 shrink-0 items-center justify-center',
                            active ? 'text-brand' : 'text-muted-foreground'
                          )}
                        >
                          {item.icon}
                        </span>
                        <span className="min-w-0 flex-1 truncate">{item.label}</span>
                        {item.hint && (
                          <span className="shrink-0 font-mono text-[11px] text-muted-foreground">
                            {item.hint}
                          </span>
                        )}
                      </button>
                    );
                  })}
                </div>
              </div>
            ))
          )}
        </div>

        <div className="flex items-center justify-between border-t border-border bg-surface-2 px-4 py-2 text-[11px] text-muted-foreground">
          <span>{t('cmd.hintNav')}</span>
          <span className="font-mono tabular-nums">{filtered.length}</span>
        </div>
      </div>
    </div>
  );
}
