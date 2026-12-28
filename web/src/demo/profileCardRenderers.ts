import { cacheHit, SvgBuilder } from './profileCardBuilder';
import {
  addDays,
  CARD_W,
  collapseItems,
  esc,
  estimateTextPx,
  fmtCommas,
  fmtCompact,
  fmtDateMD,
  fmtDateYMD,
  fmtUSD,
  FONT_STACK,
  TREND_DAYS,
  truncateLabel,
  type DemoCardActivity,
  type DemoCardBreakdown,
  type DemoCardOptions,
} from './profileCardThemes';

export function renderBadge(opts: DemoCardOptions, act: DemoCardActivity): string {
  const c = new SvgBuilder(opts);
  const last30 = act.days.slice(-TREND_DAYS).reduce((s, v) => s + v, 0);
  let leftText = 'TokenPulse';
  let rightText = `${fmtCompact(act.totalTokens)}${c.label(' Token', ' tokens')}`;
  if (opts.metric === '30d') {
    leftText = c.label('近 30 天', 'TokenPulse 30d');
    rightText = fmtCompact(last30);
  } else if (opts.metric === 'streak') {
    leftText = c.label('连续活跃', 'AI Streak');
    rightText = c.label(`${act.currentStreak} 天`, `${act.currentStreak}d`);
  } else if (opts.metric === 'active') {
    leftText = c.label('年度活跃', 'Active Days');
    rightText = c.label(`${act.activeDays} 天`, `${act.activeDays}/365`);
  }

  const height = c.compact ? 22 : 28;
  const fontSize = c.compact ? 11 : 12;
  const padX = c.compact ? 8 : 10;
  const iconBlock = c.compact ? 18 : 22;
  const baseline = c.compact ? 15 : 18;
  const rx = c.compact ? 5 : 6;

  const leftW = iconBlock + estimateTextPx(leftText, fontSize) + padX;
  const rightW = padX + estimateTextPx(rightText, fontSize) + padX;
  const totalW = leftW + rightW;

  c.write(
    `<svg xmlns="http://www.w3.org/2000/svg" width="${totalW}" height="${height}" viewBox="0 0 ${totalW} ${height}" preserveAspectRatio="xMidYMid meet" role="img" font-family="${FONT_STACK}"><title>${esc(`${leftText}: ${rightText}`)}</title>`
  );
  c.writeStyles();
  c.write(`<defs><clipPath id="tp-badge-clip"><rect width="${totalW}" height="${height}" rx="${rx}"/></clipPath></defs><g clip-path="url(#tp-badge-clip)">`);
  if (!opts.transparentBg) {
    c.write(`<rect width="${leftW}" height="${height}" fill="${c.pal.badgeLeftBg}"${c.cls('blbg')}/>`);
  }
  c.write(`<rect x="${leftW}" width="${rightW}" height="${height}" fill="${c.pal.accent}"${c.cls('accent')}/></g>`);
  if (!opts.hideBorder) {
    c.write(`<rect x="0.5" y="0.5" width="${totalW - 1}" height="${height - 1}" rx="${rx}" fill="none" stroke="${c.pal.border}"${c.cls('bg-stroke')}/>`);
  }
  const logoX = c.compact ? 4 : 5;
  const logoY = c.compact ? 5 : 7;
  const logoSize = c.compact ? 12 : 14;
  c.write(
    `<svg x="${logoX}" y="${logoY}" width="${logoSize}" height="${logoSize}" viewBox="0 0 64 64" fill="none"><defs><radialGradient id="tp-badge-bg" cx="34%" cy="26%" r="74%"><stop offset="0%" stop-color="#11272b"/><stop offset="58%" stop-color="#091216"/><stop offset="100%" stop-color="#05090c"/></radialGradient><linearGradient id="tp-badge-rim" x1="8" y1="8" x2="56" y2="56" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#6ee7b7"/><stop offset="50%" stop-color="#10b981"/><stop offset="100%" stop-color="#22d3ee"/></linearGradient><linearGradient id="tp-badge-top" x1="14" y1="12" x2="50" y2="36" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#6ee7b7"/><stop offset="52%" stop-color="#10b981"/><stop offset="100%" stop-color="#059669"/></linearGradient><linearGradient id="tp-badge-bot" x1="14" y1="30" x2="50" y2="52" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#67e8f9"/><stop offset="55%" stop-color="#06b6d4"/><stop offset="100%" stop-color="#0284c7"/></linearGradient><clipPath id="tp-badge-shape"><path d="M29.4 13Q32 11.5 34.6 13L46.9 20.1Q49.5 21.6 49.5 24.6V39.4Q49.5 42.4 46.9 43.9L34.6 51Q32 52.5 29.4 51L17.1 43.9Q14.5 42.4 14.5 39.4V24.6Q14.5 21.6 17.1 20.1Z"/></clipPath><mask id="tp-badge-cut" maskUnits="userSpaceOnUse" x="0" y="0" width="64" height="64"><rect x="0" y="0" width="64" height="64" fill="#ffffff"/><path d="M8 32H19.5L25.5 20.5L35 43.5L40.5 32H56" stroke="#000000" stroke-width="5.2" stroke-linecap="round" stroke-linejoin="round"/></mask></defs><circle cx="32" cy="32" r="29.5" fill="url(#tp-badge-bg)"/><circle cx="32" cy="32" r="28.4" stroke="url(#tp-badge-rim)" stroke-width="2.2"/><g mask="url(#tp-badge-cut)"><g clip-path="url(#tp-badge-shape)"><path d="M8 8H56V32H40.5L35 43.5L25.5 20.5L19.5 32H8Z" fill="url(#tp-badge-top)"/><path d="M8 32H19.5L25.5 20.5L35 43.5L40.5 32H56V56H8Z" fill="url(#tp-badge-bot)"/></g></g></svg>`
  );
  c.text(c.compact ? iconBlock + 1 : iconBlock, baseline, fontSize, 600, c.pal.badgeLeftInk, 'blink', false, 'start', leftText);
  c.text(Math.round(leftW + rightW / 2), baseline, fontSize, 700, c.pal.accentInk, 'accent-ink', true, 'middle', rightText);
  c.write('</svg>');
  return c.toString();
}

export function renderHeatmapCard(c: SvgBuilder, opts: DemoCardOptions, act: DemoCardActivity, endStr: string): string {
  const h = c.compact ? 192 : 216;
  c.startCard(CARD_W, h, c.label('365 天活跃热力图', '365-day activity'), `${fmtDateYMD(act.firstDay)} – ${endStr}`, opts);
  const gridX = 48;
  const gridY = c.compact ? 66 : 82;
  const monthY = c.compact ? 58 : 72;
  const footerY = c.compact ? 176 : 197;
  const legendY = c.compact ? 166 : 187;

  [c.label('一', 'Mon'), c.label('三', 'Wed'), c.label('五', 'Fri')].forEach((wd, idx) => {
    c.text(gridX - 8, gridY + idx * 2 * 13 + 9, 11, 500, c.pal.muted, 'muted', false, 'end', wd);
  });

  const peak = Math.max(0, ...act.days);
  const firstWd = (act.firstDay.getDay() + 6) % 7;
  const monthNames = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
  let lastMonthX = -36;
  const maxMonthX = CARD_W - 52;
  act.days.forEach((tokens, idx) => {
    const cell = firstWd + idx;
    const left = gridX + Math.floor(cell / 7) * 13;
    const top = gridY + (cell % 7) * 13;
    const d = addDays(act.firstDay, idx);
    if (d.getDate() === 1) {
      const lx = Math.min(left, maxMonthX);
      if (lx - lastMonthX >= 36) {
        c.text(lx, monthY, 11, 500, c.pal.muted, 'muted', false, 'start', c.label(`${d.getMonth() + 1}月`, monthNames[d.getMonth()]));
        lastMonthX = lx;
      }
    }
    const level = tokens > 0 && peak > 0 ? Math.min(4, Math.ceil(4 * Math.sqrt(tokens / peak))) : 0;
    const tip = `${fmtDateYMD(d)}: ${fmtCompact(tokens)}`;
    c.write(`<rect x="${left}" y="${top}" width="11" height="11" rx="2" fill="${c.pal.scale[level]}"${c.cls(`s${level}`)}><title>${esc(tip)}</title></rect>`);
  });

  c.text(
    24,
    footerY,
    12,
    500,
    c.pal.muted,
    'muted',
    true,
    'start',
    c.label(`活跃 ${act.activeDays} 天 · 最长连续 ${act.longestStreak} 天`, `Active ${act.activeDays} days · Best streak ${act.longestStreak}d`)
  );
  c.text(613, footerY, 11, 500, c.pal.muted, 'muted', false, 'end', c.label('少', 'Less'));
  c.pal.scale.forEach((col, i) => {
    c.write(`<rect x="${622 + i * 13}" y="${legendY}" width="11" height="11" rx="2" fill="${col}"${c.cls(`s${i}`)}/>`);
  });
  c.text(694, footerY, 11, 500, c.pal.muted, 'muted', false, 'start', c.label('多', 'More'));
  c.write('</svg>');
  return c.toString();
}

export function renderTrendCard(c: SvgBuilder, opts: DemoCardOptions, act: DemoCardActivity, endStr: string): string {
  const h = c.compact ? 216 : 254;
  const start30 = addDays(act.firstDay, act.days.length - TREND_DAYS);
  c.startCard(CARD_W, h, c.label('近 30 天用量趋势', '30-day usage trend'), `${fmtDateYMD(start30)} – ${endStr}`, opts);
  const days = act.days.slice(-TREND_DAYS);
  let total = 0;
  let peak = 0;
  let peakIdx = -1;
  let active30 = 0;
  days.forEach((v, i) => {
    total += v;
    if (v > 0) active30++;
    if (v > peak) {
      peak = v;
      peakIdx = i;
    }
  });
  const avg = Math.round(total / TREND_DAYS);

  const kpiTop = c.compact ? 50 : 60;
  const kpiH = c.compact ? 40 : 48;
  const labelY = c.compact ? 65 : 78;
  const valY = c.compact ? 83 : 99;
  const chartTop = c.compact ? 108 : 130;
  const baselineY = c.compact ? 180 : 214;
  const dateY = c.compact ? 199 : 234;
  const maxBarH = baselineY - chartTop;

  c.write('<g>');
  for (let i = 0; i < 3; i++) c.surfaceRect(24 + i * 242, kpiTop, 228, kpiH, 10);
  c.write('</g>');

  c.text(38, labelY, 11, 500, c.pal.muted, 'muted', false, 'start', c.label('近 30 天总计', '30-day total'));
  c.text(238, labelY, 11, 500, c.pal.muted, 'muted', true, 'end', c.label(`${active30}/30天活跃`, `${active30}/30d active`));
  c.text(38, valY, 18, 700, c.pal.accent, 'accent', true, 'start', fmtCompact(total));
  c.text(280, labelY, 11, 500, c.pal.muted, 'muted', false, 'start', c.label('日均用量', 'Daily average'));
  c.text(280, valY, 18, 600, c.pal.ink, 'ink', true, 'start', fmtCompact(avg));
  c.text(522, labelY, 11, 500, c.pal.muted, 'muted', false, 'start', c.label('单日峰值', 'Daily peak'));
  const peakText = peak > 0 && peakIdx >= 0 ? `${fmtCompact(peak)} (${fmtDateMD(addDays(start30, peakIdx))})` : '0';
  c.text(522, valY, 18, 600, c.pal.ink, 'ink', true, 'start', peakText);

  const chartLeft = 56;
  const chartRight = 736;
  const step = 23;
  const barW = 13;
  const midY = Math.round(chartTop + maxBarH / 2);
  c.write(`<path d="M${chartLeft} ${chartTop}H${chartRight}" stroke="${c.pal.border}"${c.cls('divider')} stroke-dasharray="3 4" opacity="0.5"/>`);
  c.write(`<path d="M${chartLeft} ${midY}H${chartRight}" stroke="${c.pal.border}"${c.cls('divider')} stroke-dasharray="3 4" opacity="0.5"/>`);
  c.write(`<path d="M${chartLeft} ${baselineY}H${chartRight}" stroke="${c.pal.border}"${c.cls('divider')}/>`);

  if (peak > 0) {
    c.text(chartLeft - 6, chartTop + 3, 10, 500, c.pal.muted, 'muted', true, 'end', fmtCompact(peak));
    c.text(chartLeft - 6, midY + 3, 10, 500, c.pal.muted, 'muted', true, 'end', fmtCompact(peak / 2));
  }
  c.text(chartLeft - 6, baselineY + 3, 10, 500, c.pal.muted, 'muted', true, 'end', '0');

  days.forEach((tokens, i) => {
    const x = chartLeft + i * step;
    const tip = `${fmtDateYMD(addDays(start30, i))}: ${fmtCompact(tokens)}`;
    if (tokens <= 0 || peak <= 0) {
      c.write(`<rect x="${x}" y="${baselineY - 2}" width="${barW}" height="2" rx="1" fill="${c.pal.scale[0]}"${c.cls('s0')}><title>${esc(tip)}</title></rect>`);
      return;
    }
    const bh = Math.max(4, Math.round((tokens / peak) * maxBarH));
    const isPeak = tokens === peak;
    c.write(
      `<rect x="${x}" y="${baselineY - bh}" width="${barW}" height="${bh}" rx="3" fill="${isPeak ? c.pal.accent : c.pal.scale[2]}"${c.cls(isPeak ? 'accent' : 's2')}><title>${esc(tip)}</title></rect>`
    );
  });

  if (peak > 0) {
    let winSum = 0;
    const maPts: string[] = [];
    days.forEach((tokens, i) => {
      winSum += tokens;
      const winLen = i >= 7 ? 7 : i + 1;
      if (i >= 7) winSum -= days[i - 7];
      const cx = chartLeft + i * step + barW / 2;
      const cy = baselineY - (winSum / winLen / peak) * maxBarH;
      maPts.push(`${i === 0 ? 'M' : 'L'}${cx.toFixed(1)} ${cy.toFixed(1)}`);
    });
    c.write(`<path d="${maPts.join('')}" fill="none" stroke="${c.pal.accent}" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" opacity="0.9"${c.cls('accent-stroke')}/>`);
    if (peakIdx >= 0) {
      c.write(`<circle cx="${(chartLeft + peakIdx * step + barW / 2).toFixed(1)}" cy="${chartTop}" r="3" fill="${c.pal.accent}"${c.cls('accent')}/>`);
    }
  }

  for (const idx of [0, 7, 14, 21, TREND_DAYS - 1]) {
    const anchor = idx === 0 ? 'start' : idx === TREND_DAYS - 1 ? 'end' : 'middle';
    const x = idx === 0 ? chartLeft : idx === TREND_DAYS - 1 ? chartRight : chartLeft + idx * step + Math.floor(barW / 2);
    c.text(x, dateY, 11, 500, c.pal.muted, 'muted', true, anchor, fmtDateMD(addDays(start30, idx)));
  }
  c.write('</svg>');
  return c.toString();
}

export function renderBreakdownCard(
  c: SvgBuilder,
  opts: DemoCardOptions,
  bd: DemoCardBreakdown
): string {
  const items = collapseItems(bd.items, 6);
  const title = opts.kind === 'models' ? c.label('常用模型', 'Top AI models') : c.label('常用 AI 工具', 'Top AI tools');
  const rightMeta = `${c.periodLabel(opts.range)} · ${c.label('截至 ', 'As of ')}${fmtDateYMD(bd.endDate)}`;
  const h = items.length === 0 ? (c.compact ? 132 : 152) : c.compact ? 82 + items.length * 24 + 28 : 98 + items.length * 30 + 34;
  c.startCard(CARD_W, h, title, rightMeta, opts);

  if (bd.totalTokens > 0 && items.length > 0) {
    const barX = 24;
    const barW = 712;
    const barY = c.compact ? 54 : 64;
    const barH = c.compact ? 8 : 10;
    const rowStartY = c.compact ? 82 : 98;
    const rowStep = c.compact ? 24 : 30;
    const nameSize = c.compact ? 12 : 13;
    const statSize = c.compact ? 11 : 12;

    const clipId = `tp-${opts.kind}-bar`;
    c.write(`<defs><clipPath id="${clipId}"><rect x="${barX}" y="${barY}" width="${barW}" height="${barH}" rx="${Math.floor(barH / 2)}"/></clipPath></defs><g clip-path="url(#${clipId})">`);
    let cx = barX;
    items.forEach((it, i) => {
      const ci = it.other ? c.pal.series.length - 1 : Math.min(i, c.pal.series.length - 1);
      let segW: number;
      if (i === items.length - 1) segW = barX + barW - cx;
      else {
        const remaining = (items.length - 1 - i) * 4;
        segW = Math.max(4, Math.min(barX + barW - cx - remaining, Math.round((it.tokens / bd.totalTokens) * barW)));
      }
      if (segW > 0) {
        c.write(`<rect x="${cx}" y="${barY}" width="${segW}" height="${barH}" fill="${c.pal.series[ci]}"${c.cls(`c${ci}`)}/>`);
        cx += segW;
      }
    });
    c.write('</g>');

    const trackX = 316;
    const trackW = 280;
    items.forEach((it, i) => {
      const ci = it.other ? c.pal.series.length - 1 : Math.min(i, c.pal.series.length - 1);
      const rowY = rowStartY + i * rowStep;
      const name = it.other ? c.label('其他', 'Other') : it.name;
      const pct = (it.tokens * 100) / bd.totalTokens;
      const fillW = Math.max(4, Math.round((it.tokens / bd.totalTokens) * trackW));
      const tip = `${name}: ${pct.toFixed(1)}% (${fmtCompact(it.tokens)})`;
      c.write(`<circle cx="28" cy="${rowY - 4}" r="3.5" fill="${c.pal.series[ci]}"${c.cls(`c${ci}`)}/>`);
      let labelX = 40;
      let maxChars = 34;
      if (!it.other) {
        const iconSize = c.compact ? 12 : 14;
        const iconY = c.compact ? rowY - 10 : rowY - 12;
        labelX = c.compact ? 54 : 57;
        maxChars = 31;
        const scope = `${opts.kind}-${i}`;
        if (opts.kind === 'tools') c.renderToolIcon(38, iconY, iconSize, it.name, scope);
        else c.renderModelIcon(38, iconY, iconSize, it.name, scope);
      }
      c.text(labelX, rowY, nameSize, 600, c.pal.ink, 'ink', false, 'start', truncateLabel(name, maxChars));
      c.write(
        `<g><rect x="${trackX}" y="${rowY - 9}" width="${trackW}" height="8" rx="4" fill="${c.pal.track}"${c.cls('track-fill')}/><rect x="${trackX}" y="${rowY - 9}" width="${fillW}" height="8" rx="4" fill="${c.pal.series[ci]}"${c.cls(`c${ci}`)}><title>${esc(tip)}</title></rect></g>`
      );
      c.text(736, rowY, statSize, 500, c.pal.muted, 'muted', true, 'end', `${pct.toFixed(1)}% · ${fmtCompact(it.tokens)}`);
    });
    const footerY = rowStartY + items.length * rowStep + 12;
    c.text(24, footerY, 12, 500, c.pal.muted, 'muted', true, 'start', c.label(`合计 ${fmtCommas(bd.totalTokens)} Token`, `Total ${fmtCommas(bd.totalTokens)} tokens`));
  }
  c.write('</svg>');
  return c.toString();
}

export function renderStatsCard(c: SvgBuilder, opts: DemoCardOptions, act: DemoCardActivity, endStr: string): string {
  const h = c.compact ? 224 : 294;
  c.startCard(CARD_W, h, c.label('个人用量统计', 'Personal usage'), `${c.label('截至 ', 'As of ')}${endStr}`, opts);
  const total = fmtCommas(act.totalTokens);
  const last30 = act.days.slice(-TREND_DAYS).reduce((s, v) => s + v, 0);
  const hr = cacheHit(act);
  const metrics = [
    { label: c.label('活跃天数', 'Active days'), days: act.activeDays },
    { label: c.label('当前连续天数', 'Current streak'), days: act.currentStreak },
    { label: c.label('最长连续天数', 'Longest streak'), days: act.longestStreak },
  ];
  const unit = c.label('天', 'days');

  if (c.compact) {
    c.text(24, 64, 12, 500, c.pal.muted, 'muted', false, 'start', c.label('累计 Token', 'All-time tokens'));
    c.text(24, 98, Math.min(32, Math.floor((opts.showCost ? 560 : 900) / total.length)), 700, c.pal.accent, 'accent', true, 'start', total);
    if (opts.showCost) {
      const costText = fmtUSD(act.totalCostUSD);
      c.write(`<line x1="484" y1="54" x2="484" y2="104" stroke="${c.pal.border}"${c.cls('divider')} opacity="0.7"/>`);
      c.text(504, 64, 12, 500, c.pal.muted, 'muted', false, 'start', c.label('估算费用', 'Est. cost'));
      c.text(504, 98, Math.min(28, Math.floor(320 / costText.length)), 700, c.pal.ink, 'ink', true, 'start', costText);
    }
    c.renderCompositionBar('tp-stats-comp', 24, 118, 560, 7, act);
    const hitLabel = hr !== null ? c.label(`缓存命中 ${(hr * 100).toFixed(1)}%`, `Cache ${(hr * 100).toFixed(1)}%`) : c.label('缓存命中 —', 'Cache —');
    c.text(736, 125, 11, 600, c.pal.muted, 'muted', true, 'end', hitLabel);
    c.write('<g>');
    for (let i = 0; i < 3; i++) c.surfaceRect(24 + i * 242, 144, 228, 60, 10);
    c.write('</g>');
    metrics.forEach((m, idx) => {
      const left = 24 + idx * 242;
      const vs = String(m.days);
      c.text(left + 14, 165, 12, 500, c.pal.muted, 'muted', false, 'start', m.label);
      c.text(left + 14, 193, 22, 700, c.pal.ink, 'ink', true, 'start', vs);
      c.text(left + 14 + estimateTextPx(vs, 22) + 5, 192, 11, 500, c.pal.muted, 'muted', false, 'start', unit);
    });
  } else {
    c.text(24, 74, 13, 500, c.pal.muted, 'muted', false, 'start', c.label('累计 Token', 'All-time tokens'));
    c.text(24, 114, Math.min(38, Math.floor((opts.showCost ? 640 : 1040) / total.length)), 700, c.pal.accent, 'accent', true, 'start', total);
    c.text(24, 134, 12, 500, c.pal.muted, 'muted', true, 'start', c.label(`近 30 天 ${fmtCompact(last30)} · 近 365 天活跃概览`, `Last 30d: ${fmtCompact(last30)} · 365-day activity`));
    if (opts.showCost) {
      const costText = fmtUSD(act.totalCostUSD);
      c.write(`<line x1="484" y1="64" x2="484" y2="136" stroke="${c.pal.border}"${c.cls('divider')} opacity="0.7"/>`);
      c.text(504, 74, 13, 500, c.pal.muted, 'muted', false, 'start', c.label('估算费用', 'Est. cost'));
      c.text(504, 114, Math.min(34, Math.floor(340 / costText.length)), 700, c.pal.ink, 'ink', true, 'start', costText);
      c.text(504, 134, 12, 500, c.pal.muted, 'muted', false, 'start', c.label('参考估值 (USD)', 'Estimated (USD)'));
    }
    c.text(24, 160, 12, 500, c.pal.muted, 'muted', false, 'start', c.label('Token 构成', 'Token composition'));
    const hitLabel = hr !== null ? c.label(`缓存命中率 ${(hr * 100).toFixed(1)}%`, `Cache hit ${(hr * 100).toFixed(1)}%`) : c.label('缓存命中率 —', 'Cache hit —');
    c.text(736, 160, 12, 600, c.pal.accent, 'accent', true, 'end', hitLabel);
    c.renderCompositionBar('tp-stats-comp', 24, 168, 712, 8, act);
    const compItems = [
      { label: c.label('输入', 'Input'), val: act.inputTokens },
      { label: c.label('输出', 'Output'), val: act.outputTokens },
      { label: c.label('缓存读取', 'Cache Read'), val: act.cacheReadTokens },
      { label: c.label('缓存写入', 'Cache Write'), val: act.cacheWriteTokens },
    ];
    compItems.forEach((it, i) => {
      const x = 24 + i * 180;
      c.write(`<circle cx="${x + 4}" cy="190" r="3.5" fill="${c.pal.composition[i]}"${c.cls(`m${i}`)}/>`);
      c.text(x + 13, 194, 11, 500, c.pal.muted, 'muted', true, 'start', `${it.label} ${fmtCompact(it.val)}`);
    });
    c.write('<g>');
    for (let i = 0; i < 3; i++) c.surfaceRect(24 + i * 242, 208, 228, 66, 10);
    c.write('</g>');
    metrics.forEach((m, idx) => {
      const left = 24 + idx * 242;
      const vs = String(m.days);
      c.text(left + 16, 231, 12, 500, c.pal.muted, 'muted', false, 'start', m.label);
      c.text(left + 16, 261, 24, 700, c.pal.ink, 'ink', true, 'start', vs);
      c.text(left + 16 + estimateTextPx(vs, 24) + 6, 260, 12, 500, c.pal.muted, 'muted', false, 'start', unit);
    });
  }
  c.write('</svg>');
  return c.toString();
}
