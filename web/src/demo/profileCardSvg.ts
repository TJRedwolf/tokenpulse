import { cacheHit, SvgBuilder } from './profileCardBuilder';
import {
  renderBadge,
  renderBreakdownCard,
  renderHeatmapCard,
  renderStatsCard,
  renderTrendCard,
} from './profileCardRenderers';
import {
  addDays,
  CARD_W,
  collapseItems,
  estimateTextPx,
  fmtCommas,
  fmtCompact,
  fmtDateYMD,
  fmtUSD,
  TREND_DAYS,
  truncateLabel,
  type DemoBreakdownItem,
  type DemoCardActivity,
  type DemoCardBreakdown,
  type DemoCardOptions,
} from './profileCardThemes';

export type {
  DemoBreakdownItem,
  DemoCardActivity,
  DemoCardBreakdown,
  DemoCardOptions,
};

function renderOverviewCard(
  c: SvgBuilder,
  opts: DemoCardOptions,
  act: DemoCardActivity,
  toolsBreakdown: DemoCardBreakdown,
  endStr: string
): string {
  const h = c.compact ? 296 : 442;
  c.startCard(CARD_W, h, c.label('综合用量总览', 'Usage overview'), `${c.label('截至 ', 'As of ')}${endStr}`, opts);
  const kpiTop = c.compact ? 52 : 62;
  const kpiH = c.compact ? 62 : 70;
  const row2Top = c.compact ? 124 : 144;
  const row2H = c.compact ? 152 : 140;

  c.write('<g>');
  c.surfaceRect(24, kpiTop, 392, kpiH, 10);
  for (let i = 0; i < 3; i++) c.surfaceRect(428 + i * 106, kpiTop, 96, kpiH, 10);
  c.surfaceRect(24, row2Top, 356, row2H, 10);
  c.surfaceRect(392, row2Top, 344, row2H, 10);
  if (!c.compact) c.surfaceRect(24, 296, 712, 126, 10);
  c.write('</g>');

  c.text(38, kpiTop + 21, 12, 500, c.pal.muted, 'muted', false, 'start', c.label('累计 Token', 'All-time tokens'));
  const hr = cacheHit(act);
  if (hr !== null) {
    c.text(402, kpiTop + 21, 11, 600, c.pal.accent, 'accent', true, 'end', c.label(`缓存命中 ${(hr * 100).toFixed(1)}%`, `Cache ${(hr * 100).toFixed(1)}%`));
  }

  const totalText = fmtCommas(act.totalTokens);
  if (opts.showCost) {
    c.text(38, kpiTop + 53, 25, 700, c.pal.accent, 'accent', true, 'start', fmtCompact(act.totalTokens));
    c.write(`<line x1="184" y1="${kpiTop + 14}" x2="184" y2="${kpiTop + kpiH - 12}" stroke="${c.pal.border}"${c.cls('divider')} opacity="0.65"/>`);
    const costText = fmtUSD(act.totalCostUSD);
    c.text(198, kpiTop + 21, 12, 500, c.pal.muted, 'muted', false, 'start', c.label('估算费用', 'Est. cost'));
    c.text(198, kpiTop + 53, Math.min(23, Math.floor(220 / costText.length)), 700, c.pal.ink, 'ink', true, 'start', costText);
  } else {
    c.text(38, kpiTop + 53, Math.min(28, Math.floor(520 / totalText.length)), 700, c.pal.accent, 'accent', true, 'start', totalText);
  }

  const miniMetrics = [
    { label: c.label('活跃天数', 'Active'), val: act.activeDays },
    { label: c.label('当前连续', 'Streak'), val: act.currentStreak },
    { label: c.label('最长连续', 'Best'), val: act.longestStreak },
  ];
  miniMetrics.forEach((m, i) => {
    const tx = 428 + i * 106;
    const vs = String(m.val);
    c.text(tx + 12, kpiTop + 22, 11, 500, c.pal.muted, 'muted', false, 'start', m.label);
    c.text(tx + 12, kpiTop + 52, 22, 700, c.pal.ink, 'ink', true, 'start', vs);
    const unitX = Math.min(tx + 74, tx + 12 + estimateTextPx(vs, 22) + 5);
    c.text(unitX, kpiTop + 51, 11, 500, c.pal.muted, 'muted', false, 'start', c.label('天', 'd'));
  });

  // Row 2 Left: 30d mini trend + composition bar
  const days30 = act.days.slice(-TREND_DAYS);
  const total30 = days30.reduce((s, v) => s + v, 0);
  const peak30 = Math.max(0, ...days30);
  c.text(38, row2Top + 22, 12, 600, c.pal.ink, 'ink', false, 'start', c.label('近 30 天趋势', '30-day trend'));
  c.text(366, row2Top + 22, 12, 600, c.pal.accent, 'accent', true, 'end', fmtCompact(total30));

  const sparkBaseY = c.compact ? row2Top + 86 : row2Top + 80;
  const sparkMaxH = c.compact ? 48 : 44;
  c.write(`<path d="M38 ${sparkBaseY}H366" stroke="${c.pal.border}"${c.cls('divider')} opacity="0.6"/><g>`);
  days30.forEach((tokens, i) => {
    const bx = 38 + i * 11;
    if (tokens <= 0 || peak30 <= 0) {
      c.write(`<rect x="${bx}" y="${sparkBaseY - 2}" width="7" height="2" rx="1" fill="${c.pal.scale[0]}"${c.cls('s0')}/>`);
      return;
    }
    const bh = Math.max(3, Math.round((tokens / peak30) * sparkMaxH));
    const isPeak = tokens === peak30;
    c.write(`<rect x="${bx}" y="${sparkBaseY - bh}" width="7" height="${bh}" rx="2" fill="${isPeak ? c.pal.accent : c.pal.scale[2]}"${c.cls(isPeak ? 'accent' : 's2')}/>`);
  });
  c.write('</g>');

  const compLabelY = c.compact ? row2Top + 104 : row2Top + 98;
  const compBarY = c.compact ? row2Top + 111 : row2Top + 105;
  c.text(38, compLabelY, 10, 500, c.pal.muted, 'muted', false, 'start', c.label('全量 Token 构成', 'All-time composition'));
  c.renderCompositionBar('tp-overview-comp', 38, compBarY, 328, 7, act);
  const shortComp = [
    { label: c.label('入', 'In'), val: act.inputTokens },
    { label: c.label('出', 'Out'), val: act.outputTokens },
    { label: c.label('读缓', 'CR'), val: act.cacheReadTokens },
    { label: c.label('写缓', 'CW'), val: act.cacheWriteTokens },
  ];
  shortComp.forEach((it, i) => {
    const lx = 38 + i * 83;
    c.write(`<circle cx="${lx + 3}" cy="${compBarY + 18}" r="3" fill="${c.pal.composition[i]}"${c.cls(`m${i}`)}/>`);
    c.text(lx + 10, compBarY + 21, 10, 500, c.pal.muted, 'muted', true, 'start', `${it.label} ${fmtCompact(it.val)}`);
  });

  // Row 2 Right: Top 4 AI tools with real brand icons
  c.text(406, row2Top + 22, 12, 600, c.pal.ink, 'ink', false, 'start', c.label('常用 AI 工具', 'Top AI tools'));
  c.text(722, row2Top + 22, 11, 500, c.pal.muted, 'muted', false, 'end', c.periodLabel(opts.range));
  const topTools = collapseItems(toolsBreakdown.items, 4);
  if (toolsBreakdown.totalTokens > 0 && topTools.length > 0) {
    const rowStart = c.compact ? row2Top + 50 : row2Top + 48;
    const rowStep = c.compact ? 26 : 24;
    topTools.forEach((it, i) => {
      const ci = it.other ? c.pal.series.length - 1 : Math.min(i, c.pal.series.length - 1);
      const ry = rowStart + i * rowStep;
      const name = it.other ? c.label('其他', 'Other') : it.name;
      const pct = (it.tokens * 100) / toolsBreakdown.totalTokens;
      const fillW = Math.max(4, Math.round((it.tokens / toolsBreakdown.totalTokens) * 110));
      if (it.other) {
        c.write(`<circle cx="413" cy="${ry - 4}" r="3.5" fill="${c.pal.series[ci]}"${c.cls(`c${ci}`)}/>`);
      } else {
        c.renderToolIcon(406, ry - 11, 14, it.name, `ov-${i}`);
      }
      c.text(425, ry, 12, 600, c.pal.ink, 'ink', false, 'start', truncateLabel(name, 15));
      c.write(
        `<g><rect x="556" y="${ry - 8}" width="110" height="7" rx="3.5" fill="${c.pal.track}"${c.cls('track-fill')}/><rect x="556" y="${ry - 8}" width="${fillW}" height="7" rx="3.5" fill="${c.pal.series[ci]}"${c.cls(`c${ci}`)}/></g>`
      );
      c.text(722, ry, 11, 500, c.pal.muted, 'muted', true, 'end', `${pct.toFixed(1)}%`);
    });
  }

  // Row 3: Full 53-week x 7-day heatmap strip (standard mode)
  if (!c.compact) {
    c.text(38, 316, 12, 600, c.pal.ink, 'ink', false, 'start', c.label('近 365 天活跃分布', '365-day activity'));
    const boxesEnd = c.zh ? 706 : 692;
    const boxesStart = boxesEnd - 53;
    c.text(boxesStart - 7, 316, 10, 500, c.pal.muted, 'muted', false, 'end', c.label('少', 'Less'));
    c.write('<g>');
    c.pal.scale.forEach((col, i) => {
      c.write(`<rect x="${boxesStart + i * 11}" y="308" width="9" height="9" rx="2" fill="${col}"${c.cls(`s${i}`)}/>`);
    });
    c.write('</g>');
    c.text(722, 316, 10, 500, c.pal.muted, 'muted', false, 'end', c.label('多', 'More'));

    const peakYear = Math.max(0, ...act.days);
    const firstWd = (act.firstDay.getDay() + 6) % 7;
    c.write('<g>');
    act.days.forEach((tokens, idx) => {
      const cell = firstWd + idx;
      const left = 36 + Math.floor(cell / 7) * 13;
      const top = 326 + (cell % 7) * 12;
      const level = tokens > 0 && peakYear > 0 ? Math.min(4, Math.ceil(4 * Math.sqrt(tokens / peakYear))) : 0;
      c.write(`<rect x="${left}" y="${top}" width="10" height="10" rx="2" fill="${c.pal.scale[level]}"${c.cls(`s${level}`)}/>`);
    });
    c.write('</g>');
  }

  c.write('</svg>');
  return c.toString();
}

export function renderDemoProfileCardSvg(
  opts: DemoCardOptions,
  act: DemoCardActivity,
  toolsBreakdown: DemoCardBreakdown,
  modelsBreakdown: DemoCardBreakdown
): string {
  if (opts.kind === 'badge') return renderBadge(opts, act);

  const c = new SvgBuilder(opts);
  const endDate = addDays(act.firstDay, act.days.length - 1);
  const endStr = fmtDateYMD(endDate);

  if (opts.kind === 'heatmap') return renderHeatmapCard(c, opts, act, endStr);
  if (opts.kind === 'trend') return renderTrendCard(c, opts, act, endStr);
  if (opts.kind === 'tools' || opts.kind === 'models') {
    return renderBreakdownCard(c, opts, opts.kind === 'models' ? modelsBreakdown : toolsBreakdown);
  }
  if (opts.kind === 'stats') return renderStatsCard(c, opts, act, endStr);
  return renderOverviewCard(c, opts, act, toolsBreakdown, endStr);
}
