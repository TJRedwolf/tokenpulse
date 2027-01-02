import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { renderToStaticMarkup } from 'react-dom/server';
import { runnerImport } from 'vite';
import { alignDimensionSeries, alignPeriods, canCompareCosts, formatChange, trendBuckets } from '../.tmp-test/lib/trend.js';
import {
  groupProjects,
  MAX_PROJECT_ALIASES,
  mergeProjectAliases,
  projectAliasKey,
  resolveProjectFilterLabel,
  updateProjectAliases,
  validateProjectAliasUpdate,
} from '../.tmp-test/lib/projectAliases.js';
import {
  computeRhythmThresholds, formatHourRange, isShortRhythmPeriod, isoWeekdayToJsDay, summarizeRhythm,
} from '../.tmp-test/lib/rhythm.js';
import {
  formatConvertedCurrency, formatCurrency, formatRateValue, parseCustomRate, resolveCurrency,
} from '../.tmp-test/lib/currency.js';
import {
  computeEfficiencyRows, sortEfficiencyRows, summarizeEfficiency,
} from '../.tmp-test/lib/efficiency.js';
import {
  buildAnalyticsParams, clearDimensions, formatPeriod, guestAnalyticsQuery, joinDimensionValues,
  MAX_MULTI_FILTER_ITEMS, modelFilterValues, parseAnalyticsQuery, queryInZone, setDimensionValues, splitDimensionValues,
  toggleDimensionValue, validDateRange, withDimension, withPreset, zonedDate,
} from '../.tmp-test/lib/analyticsQuery.js';
import { mergeCostTotals } from '../.tmp-test/lib/costAggregation.js';
import {
  aggregateModelsByFamily, aggregateModelSeriesByFamily, getFamilyColor, getModelFamily,
} from '../.tmp-test/lib/modelFamily.js';
import {
  MODEL_ICON_KEYS, resolveModelIconKey, resolveToolIconKey, scopeSvgIds, TOOL_ICON_KEYS,
} from '../.tmp-test/lib/brandIcons.js';
import { MODEL_ICON_SVGS, TOOL_ICON_SVGS } from '../.tmp-test/lib/brandIconSvgs.js';
import {
  CHANNEL_ICON_KEYS,
  CHANNEL_ICON_SVGS,
  OS_PLATFORM_ICON_KEYS,
  OS_PLATFORM_ICON_SVGS,
  resolveChannelIconKey,
  resolveOsPlatformIconKey,
} from '../.tmp-test/lib/platformIconSvgs.js';
import { isLoopbackHostname, resolveDockerHubUrl } from '../.tmp-test/lib/dockerHubUrl.js';
import { escapeYamlDoubleQuoted, quoteBashSingle, quotePowerShellSingle } from '../.tmp-test/lib/shellEscape.js';
import { canViewDeviceHealth, createSvgPreviewUrl, deviceHealthState, formatPercent, formatProfileWebsiteLabel, formatRelativeTime, formatTokens, formatUSD, isValidHexAccent, isValidProfileWebsite, localDayAsUtcMs, normalizeHexAccent, profileShareLinks } from '../.tmp-test/lib/utils.js';
import { budgetLevel, formatBudgetValue, normalizeThresholds, parseThresholdsInput } from '../.tmp-test/lib/budget.js';
import { BoundedEtagCache, buildAnalyticsEtagKey } from '../.tmp-test/lib/etagCache.js';
import { canAccessTab, isManagementTab, isMonitoringTab, parseTabFromSearch } from '../.tmp-test/lib/dashboardNav.js';
import { computeBudgetProjection, computeHeatmapStreaks } from '../.tmp-test/lib/dashboardMetrics.js';
import {
  beginLayoutTransition,
  computeAnchorScrollY,
  computeClippedCollapsibleHeight,
  computeMotionDuration,
  easeOutDecel,
  evalCubicBezier,
  isLayoutTransitioning,
  lerp,
  parseTranslateY,
  subscribeLayoutTransitionEnd,
} from '../.tmp-test/lib/motion.js';
import { buildToolModelMatrix, MATRIX_OTHER_KEY } from '../.tmp-test/lib/toolModelMatrix.js';
import { getTokenPalette } from '../.tmp-test/lib/tokenPalette.js';
import {
  compareVersions,
  formatVersionLabel,
  isOutdatedVersion,
  isUpdateInProgress,
  isUpToDateVersion,
  parseSemver,
  resolveAgentsSummaryBadge,
  resolveDeviceUpdateBadge,
  resolveHubTaskBadge,
  resolveHubVersionBadge,
} from '../.tmp-test/lib/updateStatus.js';
import { zh } from '../.tmp-test/i18n/zh.js';
import { en } from '../.tmp-test/i18n/en.js';
import {
  CACHE_RATE_TIER_LABELS,
  formatSharePercent,
  formatThresholdOption,
  getCacheRateBarClass,
  getCacheRateTextClass,
  getCacheRateTierIndex,
  getHeatStyle,
  getIntensityTierIndex,
  getMetricAccentClass,
  getMetricTierBarClass,
  getMetricValueTextClass,
} from '../.tmp-test/components/dashboard/tool-model-matrix/heatStyles.js';

describe('analytics dates and shared filters', () => {
  it('round trips calendar dates, comparison, time zone and all dimensions without leaking other parameters', () => {
    const query = parseAnalyticsQuery('?range=custom&tz=Asia%2FShanghai&from=2024-02-29&to=2024-02-29&compare=previous&group=red&tag=a%2Bb&owner=one&device=two&tool=three&model=four&alias=local');
    assert.deepEqual(query, {
      range: 'custom', from: '2024-02-29', to: '2024-02-29', tz: 'Asia/Shanghai', compare: 'previous',
      group: 'red', tag: 'a+b', owner: 'one', device: 'two', tool: 'three', model: 'four',
    });
    assert.deepEqual(parseAnalyticsQuery(buildAnalyticsParams(query, 'url').toString()), query);
    const api = buildAnalyticsParams(query);
    assert.equal(api.get('compare'), 'previous');
    api.delete('compare');
    assert.equal(buildAnalyticsParams(query, 'export').toString(), api.toString());
  });

  it('scopes session links to their device and tool and never includes local project aliases', () => {
    const project = '0123456789abcdef,1123456789abcdef';
    const session = 'f123456789abcdef';
    const query = parseAnalyticsQuery(`?tz=UTC&project=${project}&alias=local&session=${session}&device=one&tool=sample`);
    assert.deepEqual(query, { range: '30d', tz: 'UTC', project, session, device: 'one', tool: 'sample' });
    for (const target of ['url', 'api', 'export']) {
      const params = buildAnalyticsParams({ ...query, alias: 'local' }, target);
      assert.equal(params.has('alias'), false);
      assert.deepEqual(parseAnalyticsQuery(params.toString()), query);
      const guest = buildAnalyticsParams(guestAnalyticsQuery(query), target);
      assert.equal(guest.has('project') || guest.has('session'), false);
    }
    assert.equal(withDimension(query, 'device', 'two').session, undefined);
    assert.equal(withDimension(query, 'tool', '').session, undefined);
    assert.equal(withDimension(query, 'model', 'other').session, session);
    assert.deepEqual(clearDimensions(query), { range: '30d', tz: 'UTC' });
  });

  it('accepts only anonymous detail identifiers in shared URLs', () => {
    const hash = '0123456789abcdef';
    assert.equal(parseAnalyticsQuery('?project=unknown').project, 'unknown');
    assert.equal(parseAnalyticsQuery(`?session=${hash}`).session, undefined);
    assert.equal(parseAnalyticsQuery(`?project=${hash}&project=unknown`).project, undefined);
    for (const value of ['invalid/path', `${hash},unknown`, '0123456789abcdeX', Array(33).fill(hash).join(',')]) {
      const query = parseAnalyticsQuery(`?project=${value}&session=${value}&device=test&tool=sample`);
      assert.equal(query.project, undefined);
      assert.equal(query.session, undefined);
      assert.equal(buildAnalyticsParams({ ...query, project: value, session: value }).has('project'), false);
    }
  });

  it('clears custom dates for presets and disables comparison for all time', () => {
    const query = parseAnalyticsQuery('?range=custom&from=2024-01-02&to=2024-01-03&tz=UTC&compare=previous&model=one');
    const week = withPreset(query, 'this_week');
    assert.deepEqual(week, { range: 'this_week', tz: 'UTC', compare: 'previous', model: 'one' });
    assert.deepEqual(withPreset(week, 'all'), { range: 'all', tz: 'UTC', model: 'one' });
    assert.deepEqual(parseAnalyticsQuery('?range=all&from=2024-01-01&compare=previous&tz=UTC'), { range: 'all', tz: 'UTC' });
    assert.deepEqual(parseAnalyticsQuery('?tz=UTC'), { range: '30d', tz: 'UTC' });
  });

  it('retains the signed-in query for guests but sends only supported filters', () => {
    const query = parseAnalyticsQuery('?range=last_month&tz=UTC&compare=previous&tool=sample');
    assert.deepEqual(guestAnalyticsQuery(query), { range: '30d', tz: 'UTC', tool: 'sample' });
    assert.deepEqual(guestAnalyticsQuery(withPreset(query, '7d')), { range: '7d', tz: 'UTC', tool: 'sample' });
    assert.equal(query.compare, 'previous');
    assert.equal(query.range, 'last_month');
  });

  it('preserves shared dates across guest filter edits and resets until the guest selects a new range', () => {
    const shared = parseAnalyticsQuery('?range=last_month&compare=previous&tz=UTC&tool=sample&model=one');
    const changed = withDimension(shared, 'tool', 'other');
    const guest = guestAnalyticsQuery(changed);
    for (const target of ['api', 'export']) {
      assert.deepEqual(Object.fromEntries(buildAnalyticsParams(guest, target)), {
        range: '30d', tz: 'UTC', tool: 'other', model: 'one',
      });
    }
    const restored = parseAnalyticsQuery(buildAnalyticsParams(changed, 'url').toString());
    assert.deepEqual(restored, { ...shared, tool: 'other' });
    assert.deepEqual(clearDimensions(restored), { range: 'last_month', compare: 'previous', tz: 'UTC' });
    assert.deepEqual(withPreset(guest, '7d'), { range: '7d', tz: 'UTC', tool: 'other', model: 'one' });

    const custom = parseAnalyticsQuery('?range=custom&from=2024-01-02&to=2024-01-03&tz=UTC&compare=previous');
    const filtered = withDimension(custom, 'device', 'two');
    assert.deepEqual(withDimension(filtered, 'device', ''), custom);
    assert.deepEqual(clearDimensions(filtered), custom);
  });

  it('validates the calendar, future dates and IANA zones', () => {
    const today = '2024-03-01';
    assert.ok(validDateRange('1970-01-01', '2024-02-29', today));
    assert.ok(!validDateRange('1969-12-31', today, today));
    assert.ok(!validDateRange('2024-02-30', today, today));
    assert.ok(!validDateRange(today, '2024-02-29', today));
    assert.ok(!validDateRange(today, '2024-03-02', today));
    assert.equal(parseAnalyticsQuery('?range=custom&from=2024-02-29').range, '30d');
    for (const tz of ['+03:00', '-0800', 'Not/AZone']) {
      const local = Intl.DateTimeFormat().resolvedOptions().timeZone;
      assert.equal(parseAnalyticsQuery(`?tz=${encodeURIComponent(tz)}`).tz, local);
      assert.equal(queryInZone({ range: 'today' }, tz), null);
      for (const target of ['url', 'api', 'export']) {
        assert.equal(buildAnalyticsParams({ range: 'today', tz }, target).get('tz'), local);
      }
    }
  });

  it('blocks a shared custom range until the target time zone reaches its end date', () => {
    const now = Date.parse('2026-12-13T01:00:00Z');
    const local = 'America/Los_Angeles';
    const link = '?range=custom&from=2026-12-13&to=2026-12-13&tz=Asia%2FShanghai&compare=previous&tool=sample';
    const shared = parseAnalyticsQuery(link, now);
    assert.equal(shared.range, 'custom');
    assert.equal(zonedDate(now, local), '2026-12-12');
    assert.equal(queryInZone(shared, local, now), null);
    assert.deepEqual(parseAnalyticsQuery(buildAnalyticsParams(shared, 'url').toString(), now), shared);
    const adjusted = { ...shared, from: '2026-12-12', to: '2026-12-12' };
    assert.deepEqual(queryInZone(adjusted, local, now), { ...adjusted, tz: local });
    const midnight = Date.parse('2026-12-13T08:00:00Z');
    assert.deepEqual(queryInZone(shared, local, midnight), { ...shared, tz: local });
  });

  it('formats an exclusive period end across both DST transitions in the link time zone', () => {
    const tz = 'America/New_York';
    assert.equal(zonedDate(Date.parse('2024-03-10T04:59Z'), tz), '2024-03-09');
    assert.equal(formatPeriod({ tz, from: '2024-03-10T05:00Z', to: '2024-03-11T04:00Z' }), '2024-03-10');
    assert.equal(formatPeriod({ tz, from: '2024-11-03T04:00Z', to: '2024-11-04T05:00Z' }), '2024-11-03');
    assert.equal(formatPeriod({ tz, from: '2024-11-03T04:00Z', to: '2024-11-03T04:00Z' }), '2024-11-03 00:00');
    assert.equal(formatPeriod({ tz, from: '2024-11-03T04:00Z', to: '2024-11-03T09:00Z' }), '2024-11-03 – 2024-11-03 04:00');
  });
});

describe('shellEscape security helpers', () => {
  it('escapes YAML double-quoted special characters including $ interpolation', () => {
    assert.equal(escapeYamlDoubleQuoted('a"b\\c$HOME\nline2'), 'a\\"b\\\\c$$HOME\\nline2');
  });

  it('quotes Bash single-quoted strings safely against command injection', () => {
    assert.equal(quoteBashSingle("dev'; rm -rf / #"), "'dev'\\''; rm -rf / #'");
    assert.equal(quoteBashSingle("line1\nline2\r\0"), "'line1 line2 '");
  });

  it('quotes PowerShell single-quoted strings including smart quotes and control chars', () => {
    assert.equal(quotePowerShellSingle("bob's\u2019pc\x07\nnext"), "'bob''s\u2019\u2019pc next'");
  });

  it('strips C0/DEL/ESC, C1, BiDi overrides and normalizes Unicode line breaks across all helpers', () => {
    const hostile = 'a\x1b[31mb\x07\x7fc\u009bd\u202ee\u2066f\u2069g';
    assert.equal(quoteBashSingle(hostile), "'a[31mbcdefg'");
    assert.equal(quotePowerShellSingle(hostile), "'a[31mbcdefg'");
    assert.equal(escapeYamlDoubleQuoted(hostile), 'a[31mbcdefg');

    const unicodeBreaks = 'line1\u0085line2\u2028line3\u2029line4';
    assert.equal(quoteBashSingle(unicodeBreaks), "'line1 line2 line3 line4'");
    assert.equal(quotePowerShellSingle(unicodeBreaks), "'line1 line2 line3 line4'");
    assert.equal(escapeYamlDoubleQuoted(unicodeBreaks), 'line1line2line3line4');
  });
});

describe('device diagnostics', () => {
  const current = { online: true, disabled: false, historical: false };
  const queued = { pending_records: 5, upload_failures: 3 };

  it('shows diagnostics only to the owner and signed-in admins', () => {
    assert.equal(canViewDeviceHealth('owner', 'owner', false), true);
    assert.equal(canViewDeviceHealth('admin', 'owner', true), true);
    assert.equal(canViewDeviceHealth('teammate', 'owner', false), false);
    assert.equal(canViewDeviceHealth(undefined, undefined), false);
    assert.equal(canViewDeviceHealth(undefined, 'owner', true), false);
  });

  it('distinguishes a pending upload and an empty queue from a backlog', () => {
    assert.equal(deviceHealthState({ ...current, collection_health: { ...queued, upload_failures: 0 } }), 'current');
    assert.equal(deviceHealthState({ ...current, collection_health: { pending_records: 0, upload_failures: 0 } }), 'current');
    assert.equal(deviceHealthState({ ...current, collection_health: queued }), 'backlog');
  });

  it('reports unconfirmed uploads without a backlog only for a current snapshot', () => {
    const empty = { ...current, collection_health: { pending_records: 0, upload_failures: 3 } };
    assert.equal(deviceHealthState(empty), 'unconfirmed');
    assert.equal(deviceHealthState({ ...empty, historical: true }), 'historical');
    assert.equal(deviceHealthState({ ...empty, online: false }), 'historical');
    assert.equal(deviceHealthState({ ...empty, disabled: true }), 'historical');
  });

  it('never treats a missing or historical snapshot as a current backlog', () => {
    assert.equal(deviceHealthState(current), 'unknown');
    const previous = { ...current, collection_health: queued };
    assert.equal(deviceHealthState({ ...previous, historical: true }), 'historical');
    assert.equal(deviceHealthState({ ...previous, online: false }), 'historical');
    assert.equal(deviceHealthState({ ...previous, disabled: true }), 'historical');
  });
});

describe('utils formatting helpers', () => {
  it('anchors daily chart buckets to the local date on either side of UTC midnight', () => {
    const previousZone = process.env.TZ;
    try {
      process.env.TZ = 'Asia/Shanghai';
      assert.equal(localDayAsUtcMs(new Date('2024-12-31T16:00:00Z')), Date.UTC(2025, 0, 1));
      process.env.TZ = 'America/Los_Angeles';
      assert.equal(localDayAsUtcMs(new Date('2025-01-01T07:59:59Z')), Date.UTC(2024, 11, 31));
    } finally {
      if (previousZone === undefined) delete process.env.TZ;
      else process.env.TZ = previousZone;
    }
  });

  it('formats token counts across K/M/B magnitudes', () => {
    assert.equal(formatTokens(0), '0');
    assert.equal(formatTokens(null), '0');
    assert.equal(formatTokens(999), '999');
    assert.equal(formatTokens(1500), '1.5K');
    assert.equal(formatTokens(2_500_000), '2.50M');
    assert.equal(formatTokens(1_250_000_000), '1.25B');
  });

  it('formats USD and percentage values consistently', () => {
    assert.equal(formatUSD(0), '$0.00');
    assert.equal(formatUSD(0.0005), '$0.0005');
    assert.equal(formatUSD(12.345), '$12.35');
    assert.equal(formatPercent(0.256), '25.6%');
    assert.equal(formatPercent(undefined), '0.0%');
  });

  it('handles missing or invalid relative timestamps', () => {
    assert.equal(formatRelativeTime(null, 'en'), 'Never');
    assert.equal(formatRelativeTime(undefined, 'zh'), '从未');
    assert.equal(formatRelativeTime('not-a-date', 'en'), 'Unknown');
  });
});

describe('period comparisons', () => {
  it('does not fill expired project history with zeros when only retained buckets are available', () => {
    const period = { from: '2024-02-01T00:00:00Z', to: '2024-03-01T00:00:00Z', tz: 'UTC', bucket: 'day' };
    const retained = [{ timestamp: '2024-02-27', total_tokens: 6 }, { timestamp: '2024-02-29', total_tokens: 0 }];
    assert.deepEqual(trendBuckets(retained, period, 'custom', true).map((entry) => entry.point), retained);
  });

  it('distinguishes missing baselines, zero, percentages and percentage points', () => {
    assert.equal(formatChange(150, undefined, formatTokens), undefined);
    assert.equal(formatChange(150, 0, formatTokens), '+150');
    assert.equal(formatChange(0, 0, formatUSD), '$0.00');
    assert.equal(formatChange(150, 100, formatTokens), '+50 (+50.0%)');
    assert.equal(formatChange(0, 0.005, formatUSD), '-$0.0050 (-100.0%)');
    assert.equal(formatChange(0.65, 0.6, (delta) => (delta * 100).toFixed(1), false), '+5.0');
  });

  it('fills only the selected historical dates and leaves absent or unmatched periods blank', () => {
    const current = trendBuckets([{ timestamp: '2024-02-28', total_tokens: 6 }], {
      from: '2024-02-26T16:00:00Z', to: '2024-02-29T16:00:00Z', tz: 'Asia/Shanghai', bucket: 'day',
    });
    assert.deepEqual(current.map((entry) => entry.point.timestamp), ['2024-02-27', '2024-02-28', '2024-02-29']);
    assert.deepEqual(current.map((entry) => entry.point.total_tokens), [0, 6, 0]);
    const shorter = { from: '2024-01-26T16:00:00Z', to: '2024-01-28T16:00:00Z', tz: 'Asia/Shanghai', bucket: 'day' };
    const previous = trendBuckets([{ timestamp: '2024-01-28', total_tokens: 0 }], shorter);
    const rows = alignPeriods(current, previous);
    assert.equal(rows[1].previous.point.total_tokens, 0);
    assert.equal(rows[2].previous, undefined);
    assert.deepEqual(trendBuckets([], shorter), []);
  });

  it('preserves calendar spacing and unique year labels across 4000+ sparse custom days', () => {
    const period = { from: '1970-01-01T00:00:00Z', to: '1982-01-01T00:00:00Z', tz: 'UTC', bucket: 'day' };
    const points = [{ timestamp: '1970-01-01', total_tokens: 2 }, { timestamp: '1981-12-31', total_tokens: 9 }];
    const days = trendBuckets(points, period, 'custom');
    assert.equal(days.length, 4383);
    assert.equal(days[1].axisLabel, '1970-01-02');
    assert.equal(days[1].point.total_tokens, 0);
    assert.equal(days[366].axisLabel, '1971-01-02');
    assert.equal(days.at(-1).point.total_tokens, 9);
    assert.equal(trendBuckets(points, { ...period, to: '9999-01-01T00:00:00Z' }, 'custom').length, 2);
  });

  it('includes both partial buckets of a rolling window in a half-hour zone', () => {
    const current = trendBuckets([{ timestamp: '2024-06-01T18:30Z', total_tokens: 9 }], {
      from: '2024-06-01T18:42:00Z', to: '2024-06-02T18:42:00Z', tz: 'Asia/Kolkata', bucket: 'hour',
    }, '24h');
    assert.equal(current.length, 25);
    assert.equal(current[0].point.total_tokens, 9);
    assert.equal(current[0].axisLabel, '06-02 00:00');
    assert.equal(current.at(-1).axisLabel, '06-03 00:00');
  });

  it('aligns local hours across spring-forward without inventing a 02:00 bucket', () => {
    const options = { tz: 'America/New_York', bucket: 'hour' };
    const spring = trendBuckets([{ timestamp: '2024-03-10T07:00Z', total_tokens: 13 }], {
      ...options, from: '2024-03-10T05:00:00Z', to: '2024-03-11T04:00:00Z',
    });
    const previous = trendBuckets([{ timestamp: '2024-03-09T08:00Z', total_tokens: 7 }], {
      ...options, from: '2024-03-09T05:00:00Z', to: '2024-03-10T05:00:00Z',
    });
    const rows = alignPeriods(spring, previous);
    assert.equal(spring.length, 23);
    assert.equal(rows[2].current, undefined);
    assert.equal(rows[3].current.point.total_tokens, 13);
    assert.equal(rows[3].previous.point.total_tokens, 7);
  });

  it('keeps both occurrences of the repeated fall-back hour distinct', () => {
    const fall = trendBuckets([
      { timestamp: '2024-11-03T05:00Z', total_tokens: 5 },
      { timestamp: '2024-11-03T06:00Z', total_tokens: 6 },
    ], { from: '2024-11-03T04:00:00Z', to: '2024-11-04T05:00:00Z', tz: 'America/New_York', bucket: 'hour' });
    assert.equal(fall.length, 25);
    assert.notEqual(fall[1].tooltipLabel, fall[2].tooltipLabel);
    const rows = alignPeriods(fall, []);
    assert.equal(rows[1].current.point.total_tokens, 5);
    assert.equal(rows[2].current.point.total_tokens, 6);
    assert.equal(rows[2].previous, undefined);
  });

  it('starts partial hours at the Lord Howe half-hour transition in both directions', () => {
    const options = { tz: 'Australia/Lord_Howe', bucket: 'hour' };
    const spring = trendBuckets([{ timestamp: '2024-10-05T16:00Z', total_tokens: 9 }], {
      ...options, from: '2024-10-05T13:30:00Z', to: '2024-10-06T13:00:00Z',
    });
    assert.equal(spring.length, 24);
    assert.deepEqual(spring.slice(0, 4).map((entry) => entry.axisLabel), [
      '10-06 00:00', '10-06 01:00', '10-06 02:30', '10-06 03:00',
    ]);
    assert.equal(spring[2].point.total_tokens, 0);
    assert.equal(spring[3].point.total_tokens, 9);

    const fall = trendBuckets([{ timestamp: '2024-04-06T15:00Z', total_tokens: 7 }], {
      ...options, from: '2024-04-06T13:00:00Z', to: '2024-04-07T13:30:00Z',
    });
    assert.equal(fall.length, 25);
    assert.deepEqual(fall.slice(0, 4).map((entry) => entry.axisLabel), [
      '04-07 00:00', '04-07 01:00', '04-07 01:30', '04-07 02:00',
    ]);
    assert.equal(fall[2].point.total_tokens, 7);
    assert.equal(alignPeriods(fall, [])[2].current.point.total_tokens, 7);
  });
});

describe('SVG card previews', () => {
  const page = {
    enabled: true, username: 'demo_1', nickname: 'name', bio: 'bio', website: '',
    stats: false, heatmap: true, tools: false, models: false, trend: false,
    breakdown_range: 'all', show_cost: false, tz: 'Asia/Shanghai',
  };
  const options = { locale: 'en', theme: 'dark' };

  it('builds links only for published cards, excluding private settings and dashboard parameters', () => {
    const links = profileShareLinks('https://hub.example.invalid/?tool=test#fragment', page, options);
    const base = 'https://hub.example.invalid/u/demo_1';
    assert.equal(links.link, `${base}?locale=en&theme=dark`);
    assert.deepEqual(links.cards, [{
      kind: 'heatmap',
      markdown: `[![TokenPulse heatmap](${base}/heatmap.svg?locale=en&theme=dark)](${links.link})`,
      html: `<a href="${base}?locale=en&amp;theme=dark"><img src="${base}/heatmap.svg?locale=en&amp;theme=dark" alt="TokenPulse heatmap" width="100%"></a>`,
    }]);
    const allCards = profileShareLinks('http://localhost:8090', { ...page, stats: true, trend: true, tools: true, models: true }, { locale: 'zh', theme: 'light' });
    assert.deepEqual(allCards.cards.map(({ kind }) => kind), ['stats', 'heatmap', 'trend', 'tools', 'models']);
    assert.equal(allCards.link, 'http://localhost:8090/u/demo_1?locale=zh&theme=light');

    const auto = profileShareLinks('https://hub.example.invalid', { ...page, stats: true }, { locale: 'zh', theme: 'auto', hide_border: true, transparent_bg: true });
    assert.equal(auto.link, `${base}?locale=zh`);
    assert.deepEqual(auto.cards[0], {
      kind: 'stats',
      markdown: `[![TokenPulse stats](${base}/stats.svg?locale=zh&hide_border=1&bg=transparent)](${base}?locale=zh)`,
      html: `<a href="${base}?locale=zh"><picture><source media="(prefers-color-scheme: dark)" srcset="${base}/stats.svg?locale=zh&amp;theme=dark&amp;hide_border=1&amp;bg=transparent"><source media="(prefers-color-scheme: light)" srcset="${base}/stats.svg?locale=zh&amp;theme=light&amp;hide_border=1&amp;bg=transparent"><img src="${base}/stats.svg?locale=zh&amp;hide_border=1&amp;bg=transparent" alt="TokenPulse stats" width="100%"></picture></a>`,
    });

    const styled = profileShareLinks(
      'https://hub.example.invalid',
      { ...page, heatmap: false, overview: true, badge: true, badge_metrics: ['tokens', 'streak'] },
      { locale: 'en', theme: 'dark', skin: 'tokyo', accent: '#3B82F6', compact: true, metric: 'streak' }
    );
    assert.equal(styled.link, `${base}?locale=en&theme=dark&skin=tokyo&accent=3b82f6`);
    assert.deepEqual(styled.cards.map(({ kind }) => kind), ['overview', 'badge']);
    assert.ok(styled.cards[0].markdown.includes('/overview.svg?locale=en&theme=dark&skin=tokyo&accent=3b82f6&compact=1'));
    assert.ok(styled.cards[0].html.includes('width="100%"'));
    assert.ok(styled.cards[1].markdown.includes('/badge.svg?locale=en&theme=dark&skin=tokyo&accent=3b82f6&compact=1&metric=streak'));
    assert.equal(styled.cards[1].html.includes('width="100%"'), false);

    const multiBadge = profileShareLinks(
      'https://hub.example.invalid',
      { ...page, heatmap: false, badge: true, badge_metrics: ['tokens', '30d', 'active'] },
      { locale: 'zh', theme: 'light' }
    );
    assert.equal(multiBadge.cards.length, 1);
    assert.ok(multiBadge.cards[0].markdown.includes('/badge.svg?locale=zh&theme=light)'));
    assert.ok(multiBadge.cards[0].markdown.includes('/badge.svg?locale=zh&theme=light&metric=30d)'));
    assert.ok(multiBadge.cards[0].markdown.includes('/badge.svg?locale=zh&theme=light&metric=active)'));
    assert.equal(multiBadge.cards[0].html.includes('width="100%"'), false);
  });

  it('validates and normalizes 6-digit hex accent colors', () => {
    assert.equal(isValidHexAccent(''), true);
    assert.equal(isValidHexAccent('3b82f6'), true);
    assert.equal(isValidHexAccent('#3B82F6'), true);
    assert.equal(normalizeHexAccent('#3B82F6'), '3b82f6');
    for (const invalid of ['12345', '1234567', 'zzzzzz', 'red']) {
      assert.equal(isValidHexAccent(invalid), false);
      assert.equal(normalizeHexAccent(invalid), '');
    }
  });

  it('validates and formats optional public profile website URLs strictly to https', () => {
    assert.equal(isValidProfileWebsite(''), true);
    assert.equal(isValidProfileWebsite('https://github.com/demo/'), true);
    assert.equal(formatProfileWebsiteLabel('https://github.com/demo/'), 'github.com/demo');
    for (const invalid of ['http://github.com/demo', 'javascript:alert(1)', 'https://user:pass@github.com', 'https://localhost', 'https://example.com/' + 'a'.repeat(190)]) {
      assert.equal(isValidProfileWebsite(invalid), false);
    }
  });

  it('does not generate links for unpublished pages, missing cards or invalid public addresses', () => {
    for (const edit of [{ enabled: false }, { heatmap: false }, { username: '-demo' }, { username: 'a'.repeat(33) },
      { username: 'ab' }, { username: 'demo/path' }, { username: 'demo?tz=x' }, { username: 'demo"' }]) {
      assert.equal(profileShareLinks('https://hub.example.invalid', { ...page, ...edit }, options), null);
    }
  });

  it('returns null instead of throwing for opaque, empty, malformed or non-http origins', () => {
    for (const origin of ['', 'null', 'not-a-url', 'http://', 'file:///tmp/index.html', 'javascript:alert(1)']) {
      assert.equal(profileShareLinks(origin, page, options), null);
    }
  });

  it('keeps the Hub SVG bytes intact for preview and download', async () => {
    const bytes = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg"><title>统计</title></svg>');
    const url = createSvgPreviewUrl(new Blob([bytes], { type: 'image/svg+xml; charset=utf-8' }));
    try {
      assert.ok(url.startsWith('blob:'));
      assert.deepEqual(new Uint8Array(await (await fetch(url)).arrayBuffer()), bytes);
    } finally {
      URL.revokeObjectURL(url);
    }
  });

  it('rejects empty, missing or non-SVG content types', () => {
    assert.throws(() => createSvgPreviewUrl(new Blob([], { type: 'image/svg+xml' })));
    for (const type of ['', 'text/html', 'application/json', 'image/svg+xml-invalid']) {
      assert.throws(() => createSvgPreviewUrl(new Blob(['not a card'], { type })));
    }
  });
});

describe('local project aliases', () => {
  const first = '0123456789abcdef';
  const second = '1111222233334444';
  const hidden = 'aaaabbbbccccdddd';
  const rows = [
    { key: 'unknown', total_tokens: 20 },
    { key: second, total_tokens: 14 },
    { key: first, total_tokens: 12 },
  ];

  it('merges only visible hashes, ranks their combined tokens and splits on clear', () => {
    const aliases = updateProjectAliases({}, { [first]: ' demo ', [second]: 'demo', [hidden]: 'demo' });
    const grouped = groupProjects(rows, aliases);
    assert.deepEqual(grouped.map(({ hashes, tokens }) => [hashes, tokens]), [[[first, second], 26], [['unknown'], 20]]);
    const query = { range: 'all', project: grouped[0].hashes.join(',') };
    for (const target of ['url', 'api', 'export']) {
      const params = buildAnalyticsParams(query, target);
      assert.equal(params.get('project'), `${first},${second}`);
      assert.ok(!params.toString().includes('demo'));
    }
    const cleared = updateProjectAliases(aliases, { [first]: '  ' });
    assert.equal(cleared[first], undefined);
    assert.deepEqual(groupProjects(rows, cleared).map(({ tokens }) => tokens), [20, 14, 12]);
  });

  it('isolates accounts and rejects unknown, malformed or oversized mappings', () => {
    assert.notEqual(projectAliasKey('one'), projectAliasKey('two'));
    const aliases = updateProjectAliases({}, {
      unknown: 'demo', invalid: 'demo', [first]: 'x'.repeat(49), [second]: 123,
    });
    assert.deepEqual(aliases, {});
    const collision = updateProjectAliases({}, { [first]: second });
    assert.equal(groupProjects(rows, collision).length, 3);
  });

  it('limits a group to the number of projects supported by the API', () => {
    const full = Object.fromEntries(Array.from({ length: 32 }, (_, index) => [index.toString(16).padStart(16, '0'), 'demo']));
    assert.deepEqual(updateProjectAliases({}, full), full);
    assert.equal(updateProjectAliases(full, { [first]: 'demo' }), null);
    assert.equal(full[first], undefined);
  });

  it('enforces MAX_PROJECT_ALIASES total capacity and rejects control characters', () => {
    const entries = Object.fromEntries(
      Array.from({ length: MAX_PROJECT_ALIASES }, (_, index) => [
        index.toString(16).padStart(16, '0'),
        `proj-${index}`,
      ])
    );
    assert.equal(Object.keys(updateProjectAliases({}, entries)).length, MAX_PROJECT_ALIASES);
    const extraHash = 'fedcba9876543210';
    assert.equal(updateProjectAliases(entries, { [extraHash]: 'overflow' }), null);
    assert.deepEqual(validateProjectAliasUpdate(entries, { [extraHash]: 'overflow' }), {
      error: 'total_limit',
    });
    // Replacing an existing key at capacity is allowed
    const replaced = updateProjectAliases(entries, { ['0'.repeat(16)]: 'renamed' });
    assert.equal(replaced['0'.repeat(16)], 'renamed');
    // Control characters are rejected
    assert.deepEqual(updateProjectAliases({}, { [first]: 'bad\nname', [second]: 'ok\x00' }), {});
  });

  it('merges cloud and local aliases with server-wins precedence and respects quotas', () => {
    const server = { [first]: 'cloud-name' };
    const local = { [first]: 'local-stale', [second]: '  local-only  ', invalid: 'ignored', [hidden]: 'a\tb' };
    const { merged, toUpload } = mergeProjectAliases(server, local);
    assert.deepEqual(merged, { [first]: 'cloud-name', [second]: 'local-only' });
    assert.deepEqual(toUpload, { [second]: 'local-only' });

    // Respects MAX_PROJECTS per alias when merging local entries into a full server group
    const fullGroupServer = Object.fromEntries(
      Array.from({ length: 32 }, (_, index) => [index.toString(16).padStart(16, '0'), 'same'])
    );
    const capped = mergeProjectAliases(fullGroupServer, { [first]: 'same', [second]: 'other' });
    assert.equal(capped.merged[first], undefined);
    assert.equal(capped.merged[second], 'other');
    assert.deepEqual(capped.toUpload, { [second]: 'other' });
  });

  it('resolves unified project filter labels for single and merged hashes', () => {
    const aliases = { [first]: 'tokenpulse', [second]: 'tokenpulse', [hidden]: 'other-repo' };
    assert.deepEqual(resolveProjectFilterLabel(first, aliases), {
      alias: 'tokenpulse',
      count: 1,
      hashes: [first],
    });
    assert.deepEqual(resolveProjectFilterLabel(`${first},${second}`, aliases), {
      alias: 'tokenpulse',
      count: 2,
      hashes: [first, second],
    });
    assert.deepEqual(resolveProjectFilterLabel(`${first},${hidden}`, aliases), {
      count: 2,
      hashes: [first, hidden],
    });
    assert.deepEqual(resolveProjectFilterLabel('unknown', aliases), {
      count: 1,
      hashes: ['unknown'],
    });
    assert.deepEqual(resolveProjectFilterLabel(first, {}), {
      count: 1,
      hashes: [first],
    });
  });
});

describe('pricing editor', async () => {
  // Capture both layouts at the JSX boundary, keeping PricingPage and its API client intact.
  const entry = 'virtual:pricing-editor';
  const { module: { PricingPage, controls } } = await runnerImport(entry, {
    configFile: false,
    envDir: false,
    resolve: { alias: [
      { find: '@/contexts/I18nContext', replacement: entry + '/controls' },
      { find: '@', replacement: fileURLToPath(new URL('../src', import.meta.url)) },
    ] },
    oxc: { jsx: { importSource: entry } },
    plugins: [{
      name: 'pricing-editor-test',
      resolveId(id) {
        if (id === entry) return id;
        if (id.startsWith(entry + '/')) return entry + '/controls';
      },
      load(id) {
        if (id === entry) return `
          export { PricingPage } from '@/components/pricing/PricingModal';
          export { controls } from '${entry}/controls';
        `;
        if (id === entry + '/controls') return `
          const t = key => key;
          export const useI18n = () => ({ t }), controls = [], Fragment = Symbol();
          function capture(type, props) {
            if (props['aria-label']) controls.push(props);
            return null;
          }
          export { capture as jsx, capture as jsxs, capture as jsxDEV };
        `;
      },
    }],
  });

  const price = {
    model: 'fixture', input_cost_per_token: 1.23456e-6, output_cost_per_token: 9.7e-12,
    cache_read_cost_per_token: 4e-11, cache_read_price_set: true, cache_write_cost_per_token: 1.2345e-7,
    is_override: true,
  };

  async function editor(t, initial = price) {
    const puts = [];
    t.mock.method(globalThis, 'fetch', async (url, init) => {
      assert.equal(url, '/api/tokenpulse/pricing');
      if (!init.method) return Response.json([{ ...initial, source: 'litellm' }]);
      assert.equal(init.method, 'PUT');
      const body = JSON.parse(init.body);
      puts.push(body);
      return Response.json({ ...body, source: 'manual' });
    });
    const win = globalThis.window;
    const prevAct = globalThis.IS_REACT_ACT_ENVIRONMENT;
    globalThis.window = { setTimeout, clearTimeout, HTMLIFrameElement: class {} };
    globalThis.IS_REACT_ACT_ENVIRONMENT = true;
    const root = createRoot(Object.assign(new EventTarget(), {
      nodeType: 1, tagName: 'DIV', ownerDocument: new EventTarget(),
    }));
    t.after(async () => {
      await act(async () => root.unmount());
      if (win === undefined) delete globalThis.window;
      else globalThis.window = win;
      if (prevAct === undefined) delete globalThis.IS_REACT_ACT_ENVIRONMENT;
      else globalThis.IS_REACT_ACT_ENVIRONMENT = prevAct;
    });
    const render = (action, ...args) => act(async () => { controls.length = 0; await action(...args); });
    const control = (label, layout) => controls.filter((p) => p['aria-label'] === label)[layout];
    const field = (key, layout = 1) => control('fixture pricing.col' + key, layout);
    await render(() => root.render(createElement(PricingPage)));
    return {
      puts, field,
      edit: (layout = 1) => render(control('pricing.overrideRate', layout).onClick),
      change: (key, value, layout) => render(field(key, layout).onChange, { target: { value } }),
      save: (layout = 1) => render(control('common.save', layout).onClick),
    };
  }

  it('preserves untouched per-token prices in the PUT body across desktop and mobile edits', async (t) => {
    const { edit, field, change, save, puts } = await editor(t);
    await edit();
    const values = ['Input', 'Output', 'CacheRead', 'CacheWrite'].map((key) => field(key).value);
    await change('Output', '2.75');
    await save();
    const updated = { ...price, output_cost_per_token: 2.75e-6 };
    assert.deepEqual(puts, [updated]);
    assert.deepEqual(values, ['1.23456', '0.0000097', '0.00004', '0.12345']);
    await edit(0);
    assert.equal(field('Output', 0).value, '2.75');
    await change('CacheWrite', '0.0000001', 0);
    await save(0);
    assert.deepEqual(puts[1], { ...updated, cache_write_cost_per_token: 1e-13 });
  });

  it('distinguishes missing, explicit zero and cleared cache prices without rounding other fields', async (t) => {
    // Rounding to the nearest representable per-million number loses a digit here.
    const unset = { ...price, input_cost_per_token: 9.345794392523365e-9, cache_read_cost_per_token: 0, cache_read_price_set: false };
    const { edit, field, change, save, puts } = await editor(t, unset);
    await edit();
    assert.equal(field('CacheRead').value, '');
    await save();
    assert.deepEqual(puts[0], unset);
    await edit();
    await change('CacheRead', '0');
    await save();
    assert.deepEqual(puts[1], { ...unset, cache_read_price_set: true });
    await edit();
    assert.equal(field('CacheRead').value, '0');
    await change('CacheRead', '  ');
    await change('CacheWrite', '');
    await save();
    assert.deepEqual(puts[2], { ...unset, cache_write_cost_per_token: 0 });
  });

  it('rejects invalid edits before PUT and preserves legacy positive cache rates', async (t) => {
    const { edit, field, change, save, puts } = await editor(t, { ...price, cache_read_price_set: undefined });
    await edit();
    for (const [key, invalid] of [
      ['Input', ' '], ['Output', '-1'], ['CacheRead', 'NaN'], ['CacheWrite', 'Infinity'],
      ['CacheRead', '1e-320'], ['Input', '1000001'],
    ]) {
      const before = field(key).value;
      await change(key, invalid);
      await save();
      assert.equal(puts.length, 0);
      await change(key, before);
    }
    await save();
    assert.deepEqual(puts, [price]);
  });
});

describe('pricing coverage across periods', () => {
  const complete = { reported_tokens: 10, estimated_tokens: 0, unpriced_tokens: 0, archived_tokens: 0, coverage_rate: 1 };
  const previous = { available: true, kpi: { total_cost_usd: 0 }, pricing_coverage: complete };

  it('permits explicitly reported zero costs and complete estimates', () => {
    assert.equal(canCompareCosts({ ...complete, reported_tokens: 0, estimated_tokens: 10 }, previous), true);
    assert.equal(canCompareCosts(complete, { ...previous, available: false }), false);
    assert.equal(canCompareCosts(complete, undefined), false);
  });

  it('rejects gaps on either side, even if retained coverage rounds to 100%', () => {
    for (const incomplete of [
      undefined,
      { ...complete, reported_tokens: 0, coverage_rate: null },
      { ...complete, unpriced_tokens: 1, coverage_rate: 10 / 11 },
      { ...complete, reported_tokens: 2 ** 54, unpriced_tokens: 1 },
      { ...complete, archived_tokens: 2 },
    ]) {
      assert.equal(canCompareCosts(incomplete, previous), false);
      assert.equal(canCompareCosts(complete, { ...previous, pricing_coverage: incomplete }), false);
    }
  });
});

describe('usage rhythm aggregation', () => {
  it('handles empty input and ISO-to-JS weekday mapping cleanly', () => {
    const empty = summarizeRhythm([], 'tokens');
    assert.equal(empty.hasData, false);
    assert.equal(empty.peakSlot, null);
    assert.equal(empty.peakHour, null);
    assert.equal(empty.peakWeekday, null);
    assert.equal(empty.byHour.length, 24);
    assert.equal(empty.byWeekday.length, 7);
    assert.equal(empty.timeBands.length, 4);

    assert.deepEqual([0, 1, 2, 3, 4, 5, 6].map(isoWeekdayToJsDay), [1, 2, 3, 4, 5, 6, 0]);
    assert.equal(formatHourRange(0), '00:00–01:00');
    assert.equal(formatHourRange(23), '23:00–24:00');
  });

  it('aggregates 24h profile, weekdays, time bands, weekday/weekend split and peaks accurately', () => {
    const slots = [
      // Mon 09:00 (Morning, Weekday)
      { weekday: 0, hour: 9, total_tokens: 1000, cost_usd: 0.1, record_count: 2 },
      // Wed 14:00 (Afternoon, Weekday - peak slot)
      { weekday: 2, hour: 14, total_tokens: 5000, cost_usd: 0.5, record_count: 5 },
      // Wed 21:00 (Evening, Weekday)
      { weekday: 2, hour: 21, total_tokens: 2000, cost_usd: 0.2, record_count: 3 },
      // Sun 14:00 (Afternoon, Weekend - combines with Wed 14:00 for hour 14 total=7000)
      { weekday: 6, hour: 14, total_tokens: 2000, cost_usd: 1.2, record_count: 4 },
      // Invalid out-of-range slots must be ignored
      { weekday: 7, hour: 10, total_tokens: 99999, cost_usd: 99, record_count: 1 },
      { weekday: 1, hour: 24, total_tokens: 99999, cost_usd: 99, record_count: 1 },
    ];

    const byTokens = summarizeRhythm(slots, 'tokens');
    assert.equal(byTokens.hasData, true);
    assert.equal(byTokens.totalTokens, 10000);
    assert.equal(byTokens.totalRecords, 14);
    assert.deepEqual({ w: byTokens.peakSlot?.weekday, h: byTokens.peakSlot?.hour }, { w: 2, h: 14 });
    assert.equal(byTokens.peakHour?.key, 14);
    assert.equal(byTokens.peakHour?.totalTokens, 7000);
    assert.equal(byTokens.peakWeekday?.key, 2);
    assert.equal(byTokens.peakWeekday?.totalTokens, 7000);
    assert.equal(byTokens.weekdayGroup.totalTokens, 8000);
    assert.equal(byTokens.weekendGroup.totalTokens, 2000);
    assert.ok(Math.abs(byTokens.weekdayGroup.share - 0.8) < 1e-9);
    assert.ok(Math.abs(byTokens.weekendGroup.share - 0.2) < 1e-9);
    assert.deepEqual(
      byTokens.timeBands.map((b) => b.totalTokens),
      [0, 1000, 7000, 2000]
    );

    // Switching metric to cost changes peak slot to Sun 14:00 ($1.20) and peak weekday to Sun ($1.20)
    const byCost = summarizeRhythm(slots, 'cost');
    assert.deepEqual({ w: byCost.peakSlot?.weekday, h: byCost.peakSlot?.hour }, { w: 6, h: 14 });
    assert.equal(byCost.peakWeekday?.key, 6);
    assert.ok(Math.abs(byCost.totalCostUSD - 2.0) < 1e-9);
    assert.ok(Math.abs(byCost.weekendGroup.share - 0.6) < 1e-9);
  });

  it('propagates cost_unavailable and produces monotonic micro-cost thresholds', () => {
    const unpricedOnly = summarizeRhythm(
      [{ weekday: 1, hour: 10, total_tokens: 500, cost_usd: 0, cost_unavailable: true, record_count: 1 }],
      'cost'
    );
    assert.equal(unpricedOnly.hasData, true);
    assert.equal(unpricedOnly.hasKnownCost, false);
    assert.equal(unpricedOnly.hasPartialCost, true);
    assert.equal(unpricedOnly.byHour[10].costUnavailable, true);

    const mixed = summarizeRhythm(
      [
        { weekday: 1, hour: 10, total_tokens: 500, cost_usd: 0, cost_unavailable: true, record_count: 1 },
        { weekday: 2, hour: 10, total_tokens: 500, cost_usd: 0.05, cost_unavailable: false, record_count: 1 },
      ],
      'cost'
    );
    assert.equal(mixed.hasKnownCost, true);
    assert.equal(mixed.byHour[10].partialCost, true);
    assert.equal(mixed.byHour[10].costUnavailable, false);
    assert.ok(Math.abs(mixed.byHour[10].costUSD - 0.05) < 1e-9);

    const [t1, t2, t3] = computeRhythmThresholds([0.001, 0.004, 0.012, 0.05, 0.25], 'cost');
    assert.ok(t1 > 0 && t2 > t1 && t3 > t2);
  });

  it('detects short periods (< 7 days) while tolerating 23h DST spring-forward weeks', () => {
    assert.equal(isShortRhythmPeriod(undefined), false);
    assert.equal(isShortRhythmPeriod({ to: '2026-03-10T00:00:00Z' }), false);
    assert.equal(
      isShortRhythmPeriod({ from: '2026-03-09T00:00:00Z', to: '2026-03-10T00:00:00Z' }),
      true
    );
    // 167 hours (7 calendar days across a 23h spring-forward DST day) should not be flagged as short
    assert.equal(
      isShortRhythmPeriod({ from: '2026-03-02T05:00:00Z', to: '2026-03-09T04:00:00Z' }),
      false
    );
  });
});

describe('currency conversion and formatting', () => {
  it('resolves rate precedence: custom > server > builtin, keeping USD fixed at 1', () => {
    assert.deepEqual(resolveCurrency('USD', { CNY: 8 }, { CNY: 7.5 }), {
      code: 'USD', symbol: '$', rate: 1, source: 'base', zeroDecimal: false,
    });
    assert.equal(resolveCurrency('CNY', {}, {}).source, 'builtin');
    const server = resolveCurrency('CNY', {}, { CNY: 7.3 });
    assert.equal(server.source, 'server');
    assert.equal(server.rate, 7.3);
    const live = resolveCurrency('CNY', {}, { CNY: 7.19 }, { CNY: 'live' });
    assert.equal(live.source, 'live');
    assert.equal(live.rate, 7.19);
    const envRate = resolveCurrency('EUR', {}, { EUR: 0.94 }, { EUR: 'env' });
    assert.equal(envRate.source, 'server');
    assert.equal(envRate.rate, 0.94);
    const custom = resolveCurrency('CNY', { CNY: 7.1 }, { CNY: 7.3 }, { CNY: 'live' });
    assert.equal(custom.source, 'custom');
    assert.equal(custom.rate, 7.1);
    assert.equal(formatRateValue(7.19234), '7.1923');
    assert.equal(formatRateValue(154), '154');
  });

  it('formats standard, micro-cost, negative and zero-decimal currencies cleanly', () => {
    const cny = resolveCurrency('CNY', { CNY: 7.2 }, {});
    const jpy = resolveCurrency('JPY', { JPY: 150 }, {});
    assert.equal(formatCurrency(10, cny), '¥72.00');
    assert.equal(formatCurrency(0.0005, cny), '¥0.0036');
    assert.equal(formatCurrency(10, jpy), 'JP¥1,500');
    assert.equal(formatConvertedCurrency(-12.5, cny), '-¥12.50');
    assert.equal(parseCustomRate('7.25'), 7.25);
    assert.equal(parseCustomRate('0'), null);
    assert.equal(parseCustomRate('-5'), null);
    assert.equal(parseCustomRate('1000001'), null);
  });
});

describe('cache and cost efficiency metrics', () => {
  it('computes hit rate, savings, I/O ratios, avg/record and cost per 1M with null-safe sorting', () => {
    const rows = computeEfficiencyRows([
      {
        key: 'claude-sonnet-4-5',
        input_tokens: 100_000,
        output_tokens: 50_000,
        cache_read_tokens: 850_000,
        cache_write_tokens: 50_000,
        total_tokens: 1_050_000,
        cost_usd: 1.05,
        cache_savings_usd: 2.295,
        record_count: 10,
      },
      {
        key: 'fixture-unpriced',
        input_tokens: 200_000,
        output_tokens: 0,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        total_tokens: 200_000,
        cost_usd: 0,
        cost_unavailable: true,
        record_count: 4,
      },
    ]);

    assert.equal(rows[0].cacheHitRate, 0.85);
    assert.equal(rows[0].ioRatio, 20);
    assert.equal(rows[0].regularIoRatio, 2);
    assert.equal(rows[0].avgTokensPerRecord, 105_000);
    assert.ok(Math.abs(rows[0].effectiveCostPerMillion - 1.0) < 1e-9);

    assert.equal(rows[1].ioRatio, null);
    assert.equal(rows[1].avgCostPerRecord, null);
    assert.equal(rows[1].effectiveCostPerMillion, null);

    const byCostPerM = sortEfficiencyRows(rows, 'cost_per_m');
    assert.equal(byCostPerM[0].key, 'claude-sonnet-4-5');
    assert.equal(byCostPerM[1].key, 'fixture-unpriced');

    const overview = summarizeEfficiency(rows);
    assert.equal(overview.topSaver?.key, 'claude-sonnet-4-5');
    assert.equal(overview.overallRegularIoRatio, 6);
    assert.equal(overview.overallIoRatio, 24);
  });

  it('sorts io_ratio by non-cached regular ratio first', () => {
    const rows = computeEfficiencyRows([
      {
        key: 'high-cache-low-fresh',
        input_tokens: 100,
        output_tokens: 100,
        cache_read_tokens: 99_900,
        cache_write_tokens: 0,
        total_tokens: 100_100,
        cost_usd: 0.1,
        record_count: 1,
      },
      {
        key: 'low-cache-high-fresh',
        input_tokens: 1000,
        output_tokens: 100,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        total_tokens: 1100,
        cost_usd: 0.1,
        record_count: 1,
      },
    ]);
    const sorted = sortEfficiencyRows(rows, 'io_ratio');
    assert.equal(sorted[0].key, 'low-cache-high-fresh');
    assert.equal(sorted[1].key, 'high-cache-low-fresh');
  });

  it('suppresses per-million and avg-record unit costs when pricing is partial or incomplete', () => {
    const rows = computeEfficiencyRows([
      {
        key: 'mixed-tool',
        input_tokens: 500_000,
        output_tokens: 500_000,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        total_tokens: 1_000_000,
        cost_usd: 2.5,
        partial_cost: true,
        record_count: 5,
      },
    ]);
    assert.equal(rows[0].partialCost, true);
    assert.equal(rows[0].effectiveCostPerMillion, null);
    assert.equal(rows[0].avgCostPerRecord, null);
    const overview = summarizeEfficiency(rows, undefined, true);
    assert.equal(overview.effectiveCostPerMillion, null);
  });
});

describe('unified token category palette & matrix cost breakdown propagation', () => {
  it('returns distinct semantic colors for dark and light themes', () => {
    for (const isDark of [true, false]) {
      const p = getTokenPalette(isDark);
      const unique = new Set([p.output, p.input, p.cacheWrite, p.cacheRead, p.costLine]);
      assert.equal(unique.size, 5);
    }
  });

  it('aggregates per-category estimated costs onto matrix cells and ranked pairs', () => {
    const matrix = buildToolModelMatrix(
      [
        {
          tool: 'claude-code',
          model: 'claude-sonnet-4-5',
          input_tokens: 1_000_000,
          output_tokens: 200_000,
          cache_read_tokens: 10_000_000,
          cache_write_tokens: 500_000,
          total_tokens: 11_700_000,
          cost_usd: 10.875,
          input_cost_usd: 3.0,
          output_cost_usd: 3.0,
          cache_read_cost_usd: 3.0,
          cache_write_cost_usd: 1.875,
          record_count: 10,
        },
        {
          tool: 'claude-code',
          model: 'claude-opus-4-6',
          input_tokens: 100_000,
          output_tokens: 50_000,
          cache_read_tokens: 1_000_000,
          cache_write_tokens: 100_000,
          total_tokens: 1_250_000,
          cost_usd: 5.5,
          input_cost_usd: 1.5,
          output_cost_usd: 2.5,
          cache_read_cost_usd: 1.0,
          cache_write_cost_usd: 0.5,
          record_count: 5,
        },
      ],
      { view: 'family', metric: 'cost', isDark: true }
    );
    const cell = matrix.rows[0]?.cells['Claude'];
    assert.ok(cell);
    assert.ok(Math.abs(cell.inputCostUSD - 4.5) < 1e-9);
    assert.ok(Math.abs(cell.outputCostUSD - 5.5) < 1e-9);
    assert.ok(Math.abs(cell.cacheReadCostUSD - 4.0) < 1e-9);
    assert.ok(Math.abs(cell.cacheWriteCostUSD - 2.375) < 1e-9);
    assert.ok(Math.abs(matrix.rankedPairs[0].outputCostUSD - 5.5) < 1e-9);
  });
});

describe('dimension timeseries alignment', () => {
  it('aligns tool/model dimension series onto daily buckets, fills zeros and preserves cost_unavailable', () => {
    const period = { from: '2025-03-10T00:00:00Z', to: '2025-03-13T00:00:00Z', tz: 'UTC', bucket: 'day', approximate: false };
    const buckets = trendBuckets(
      [
        { timestamp: '2025-03-10', input_tokens: 100, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0, total_tokens: 100, cost_usd: 0.1 },
        { timestamp: '2025-03-12', input_tokens: 200, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0, total_tokens: 200, cost_usd: 0 },
      ],
      period,
      'custom'
    );
    const series = [
      {
        key: 'claude-code',
        points: [
          { timestamp: '2025-03-10', total_tokens: 100, cost_usd: 0.1 },
          { timestamp: '2025-03-12', total_tokens: 200, cost_usd: 0, cost_unavailable: true },
        ],
      },
    ];
    const tokAligned = alignDimensionSeries(buckets, series, 'tokens');
    assert.deepEqual(tokAligned[0].values, [100, 0, 200]);
    const costAligned = alignDimensionSeries(buckets, series, 'cost');
    assert.deepEqual(costAligned[0].values, [0.1, 0, 0]);
    assert.deepEqual(costAligned[0].unavailable, [false, false, true]);
  });
});

describe('budget helpers', () => {
  it('classifies ok/warn/over levels at 80% and 100%', () => {
    assert.equal(budgetLevel(0), 'ok');
    assert.equal(budgetLevel(0.799), 'ok');
    assert.equal(budgetLevel(0.8), 'warn');
    assert.equal(budgetLevel(0.999), 'warn');
    assert.equal(budgetLevel(1), 'over');
    assert.equal(budgetLevel(1.5), 'over');
    assert.equal(budgetLevel(Number.NaN), 'ok');
  });

  it('formats token and cost budget values with resolved currency', () => {
    const usd = resolveCurrency('USD');
    const cny = resolveCurrency('CNY', { CNY: 7.2 });
    assert.equal(formatBudgetValue('tokens', 1250000, usd), '1.25M');
    assert.equal(formatBudgetValue('cost', 10, usd), '$10.00');
    assert.equal(formatBudgetValue('cost', 10, cny), '¥72.00');
  });

  it('normalizes threshold strings and arrays (dedup, sort, range 1..200, max 5)', () => {
    assert.deepEqual(normalizeThresholds('100, 80，80 50, 0, 201, abc, 120, 150, 180'), [50, 80, 100, 120, 150]);
    assert.deepEqual(normalizeThresholds([90, 50, 90, 100.5]), [50, 90]);
  });

  it('strictly validates threshold input strings without silently dropping invalid values', () => {
    assert.deepEqual(parseThresholdsInput('100, 80，80 50'), { thresholds: [50, 80, 100], valid: true });
    assert.equal(parseThresholdsInput('').valid, false);
    assert.equal(parseThresholdsInput('80, 250').valid, false);
    assert.equal(parseThresholdsInput('0, 80').valid, false);
    assert.equal(parseThresholdsInput('80.5, 100').valid, false);
    assert.equal(parseThresholdsInput('80, abc').valid, false);
    assert.equal(parseThresholdsInput('50, 70, 80, 90, 100, 120').valid, false);
  });
});

describe('analytics ETag cache', () => {
  it('isolates cache keys by auth token vs guest and query string', () => {
    assert.equal(buildAnalyticsEtagKey(null, 'range=30d'), 'guest|range=30d');
    assert.equal(buildAnalyticsEtagKey('', 'range=30d'), 'guest|range=30d');
    assert.equal(buildAnalyticsEtagKey('tok-a', 'range=30d'), 'tok-a|range=30d');
    assert.notEqual(
      buildAnalyticsEtagKey('tok-a', 'range=30d'),
      buildAnalyticsEtagKey('tok-b', 'range=30d')
    );
  });

  it('evicts least-recently-used entries at capacity, trims tags, deletes blanks and bumps generation on clear', () => {
    const cache = new BoundedEtagCache(2);
    assert.equal(cache.generation, 0);

    cache.set('k1', '  W/"aaaa1111bbbb2222"  ');
    cache.set('k2', 'W/"cccc3333dddd4444"');
    assert.equal(cache.size, 2);
    // Access k1 so k2 becomes least-recently-used
    assert.equal(cache.get('k1'), 'W/"aaaa1111bbbb2222"');

    cache.set('k3', 'W/"eeee5555ffff6666"');
    assert.equal(cache.size, 2);
    assert.equal(cache.get('k2'), undefined);
    assert.equal(cache.get('k1'), 'W/"aaaa1111bbbb2222"');
    assert.equal(cache.get('k3'), 'W/"eeee5555ffff6666"');

    // Setting null/blank removes stale entry
    cache.set('k1', '   ');
    assert.equal(cache.get('k1'), undefined);
    assert.equal(cache.size, 1);

    cache.clear();
    assert.equal(cache.size, 0);
    assert.equal(cache.generation, 1);
    assert.equal(cache.get('k3'), undefined);
  });
});

describe('multi-select dimension query helpers', async () => {
  it('keeps comma groups distinct from legacy multi-selects in URLs, API requests, exports and cache keys', () => {
    const base = { range: '30d', tz: 'UTC' };
    const legacy = new URLSearchParams({ group: ['A', 'B'].join(',') });
    assert.equal(legacy.toString(), 'group=A%2CB');
    const pair = setDimensionValues(base, 'group', ['B', 'A']);
    const single = setDimensionValues(base, 'group', ['A,B']);
    const all = setDimensionValues(pair, 'group', ['B', 'A,B', 'A', 'A,B']);
    assert.deepEqual(parseAnalyticsQuery('tz=UTC&' + legacy), pair);
    assert.deepEqual(parseAnalyticsQuery('tz=UTC&group=A,B'), pair);
    assert.notDeepEqual(single, pair);
    const keys = new Set();
    for (const [query, values] of [[single, ['', 'A,B']], [pair, ['A,B']], [all, ['', 'A', 'A,B', 'B']]]) {
      for (const target of ['url', 'api', 'export']) {
        const params = buildAnalyticsParams(query, target);
        assert.deepEqual(params.getAll('group'), values);
        assert.deepEqual(parseAnalyticsQuery(params.toString()), query);
        assert.deepEqual(buildAnalyticsParams(guestAnalyticsQuery(query), target).getAll('group'), values);
      }
      keys.add(buildAnalyticsEtagKey(null, buildAnalyticsParams(query).toString()));
    }
    assert.equal(keys.size, 3);
    assert.deepEqual(toggleDimensionValue(base, 'group', 'A,B'), single);
    assert.deepEqual(withDimension(base, 'group', 'A,B'), single);
    assert.deepEqual(toggleDimensionValue(pair, 'group', 'A,B', true), all);
    assert.deepEqual(toggleDimensionValue(all, 'group', 'A,B', true), pair);
    assert.deepEqual(clearDimensions(all), base);
  });

  it('drops oversized legacy CSV groups before counting selections and keeps valid groups removable', () => {
    const atLimit = '组'.repeat(42) + 'ab';
    const tooLong = '组'.repeat(43);
    assert.equal(Buffer.byteLength(atLimit), 128);
    assert.equal(Buffer.byteLength(tooLong), 129);
    const oversized = parseAnalyticsQuery('group=' + tooLong);
    assert.ok(!Object.hasOwn(oversized, 'group'));
    assert.equal(buildAnalyticsParams(oversized).has('group'), false);
    for (const group of [atLimit + ',' + tooLong, tooLong + ',' + atLimit]) {
      const mixed = parseAnalyticsQuery(new URLSearchParams({ group }).toString());
      assert.equal(mixed.group, atLimit);
      assert.equal(buildAnalyticsParams(mixed).get('group'), atLimit);
      assert.ok(!Object.hasOwn(toggleDimensionValue(mixed, 'group', atLimit, true), 'group'));
    }

    const invalid = Array.from({ length: MAX_MULTI_FILTER_ITEMS }, (_, i) => tooLong + i).join(',');
    const group = invalid + ', A,\u0085' + atLimit + '\u2003,A,' + tooLong;
    const query = parseAnalyticsQuery(new URLSearchParams({ group }).toString());
    assert.equal(query.group, 'A,' + atLimit);
    assert.equal(toggleDimensionValue(query, 'group', 'A', true).group, atLimit);
    assert.equal(buildAnalyticsParams({ ...query, group }).get('group'), query.group);
  });

  it('counts complete group names, preserves punctuation and rejects malformed repeated group filters', () => {
    const base = { range: '7d', tz: 'UTC' };
    const names = [
      'A%2CB', 'A,B', 'A+B & C', ',', '组,,名', ',["A"]',
      ...Array.from({ length: MAX_MULTI_FILTER_ITEMS - 6 }, (_, i) => 'g,' + i),
    ];
    const full = setDimensionValues(base, 'group', names);
    const params = buildAnalyticsParams(full);
    assert.deepEqual(params.getAll('group'), ['', ...names.toSorted()]);
    assert.deepEqual(parseAnalyticsQuery(params.toString()), full);
    assert.equal(setDimensionValues(full, 'group', [...names, 'more']), full);
    assert.equal(toggleDimensionValue(full, 'group', 'more', true), full);
    assert.equal(buildAnalyticsParams(parseAnalyticsQuery('group=A%252CB')).get('group'), 'A%2CB');
    for (const invalid of ['group=A&group=B', 'group=&group=A&group=', 'group=&group=' + '组'.repeat(43), params + '&group=more']) {
      assert.equal(parseAnalyticsQuery(invalid).group, undefined);
    }
  });

  it('accepts 16 distinct models and rejects an entire overflowing selection or addition', () => {
    const models = Array.from({ length: 16 }, (_, i) => `model-${String(i).padStart(2, '0')}`);
    const selected = new Set(models);
    const query = setDimensionValues({ range: '7d', tz: 'UTC' }, 'model', models);
    assert.equal(query.model, models.join(','));
    assert.deepEqual(modelFilterValues([...models, ' MODEL-00 ']), models);
    assert.deepEqual(modelFilterValues([' MODEL-00 ', 'model-00'], selected), ['model-00']);
    assert.equal(modelFilterValues(['model-00,new'], selected), null);
    assert.deepEqual(selected, new Set(models));
    const overflow = [...models, 'new'];
    assert.equal(modelFilterValues([overflow.join(',')]), null);
    assert.equal(setDimensionValues(query, 'model', overflow), query);
    assert.equal(query.model, models.join(','));
    assert.equal(toggleDimensionValue(query, 'model', 'new', true), query);
    assert.equal(query.model, models.join(','));
    assert.equal(parseAnalyticsQuery(`?model=${overflow.join(',')}`).model, undefined);
    assert.equal(buildAnalyticsParams({ ...query, model: overflow.join(',') }).has('model'), false);
  });

  it('selects a canonical model only once when a historical URL also contains its raw alias', () => {
    const query = parseAnalyticsQuery('?range=7d&tz=UTC&model=openai.gpt-5-high,gpt-5');
    assert.equal(query.model, 'gpt-5');
    assert.deepEqual(modelFilterValues([query.model]), ['gpt-5']);
    assert.equal(toggleDimensionValue(query, 'model', 'openai.gpt-5-high', true).model, undefined);
  });

  it('merges mixed-case URL selections and removes owner even for a guest rolling range', () => {
    const query = parseAnalyticsQuery('?range=7d&tz=UTC&owner=one&model=GPT-5,gpt-5,Claude');
    assert.equal(query.model, 'claude,gpt-5');
    assert.equal(toggleDimensionValue(query, 'model', 'GPT-5', true).model, 'claude');
    const guest = guestAnalyticsQuery(query);
    assert.deepEqual(guest, { range: '7d', tz: 'UTC', model: 'claude,gpt-5' });
    assert.equal(query.owner, 'one');
    for (const target of ['url', 'api']) {
      assert.equal(buildAnalyticsParams(guest, target).has('owner'), false);
    }
  });

  it('splits, deduplicates, sorts and caps multi-dimension filter values', () => {
    assert.deepEqual(splitDimensionValues(undefined), []);
    assert.deepEqual(splitDimensionValues(' codex , claude-code , codex , '), ['codex', 'claude-code']);
    assert.equal(joinDimensionValues(['codex', 'claude-code', 'codex', '']), 'claude-code,codex');

    const overflow = Array.from({ length: 20 }, (_, i) => `item-${String(i).padStart(2, '0')}`);
    assert.equal(splitDimensionValues(overflow.join(',')).length, MAX_MULTI_FILTER_ITEMS);
    assert.equal(joinDimensionValues(overflow).split(',').length, MAX_MULTI_FILTER_ITEMS);
  });

  it('toggles single vs additive selections and clears session when device/tool is not singleton', () => {
    const base = { range: '30d', tz: 'UTC', device: 'd1', tool: 'claude-code', session: '0123456789abcdef' };

    // Normal click switches to single value and clears session when tool changes
    const single = toggleDimensionValue(base, 'tool', 'codex', false);
    assert.equal(single.tool, 'codex');
    assert.equal(single.session, undefined);
    // Normal click on the sole selected value clears it
    assert.equal(toggleDimensionValue(single, 'tool', 'codex', false).tool, undefined);

    // Additive click builds sorted multi-value selection and clears session
    const multi = toggleDimensionValue(base, 'tool', 'codex', true);
    assert.equal(multi.tool, 'claude-code,codex');
    assert.equal(multi.session, undefined);
    // Additive click on an already selected value removes only that value
    const removed = toggleDimensionValue(multi, 'tool', 'claude-code', true);
    assert.equal(removed.tool, 'codex');

    // URL round-trip normalizes order and drops session when device/tool has multiple values
    const parsed = parseAnalyticsQuery('?tz=UTC&tool=codex,claude-code&device=d2,d1&session=0123456789abcdef');
    assert.equal(parsed.tool, 'claude-code,codex');
    assert.equal(parsed.device, 'd1,d2');
    assert.equal(parsed.session, undefined);
    const rebuilt = buildAnalyticsParams(setDimensionValues(parsed, 'model', ['gpt-5', 'claude-sonnet-4-5']));
    assert.equal(rebuilt.get('model'), 'claude-sonnet-4-5,gpt-5');
    assert.equal(rebuilt.has('session'), false);
  });

  const scoped = 'tz=UTC&device=d1&tool=cli&model=a&project=unknown&session=0123456789abcdef';
  const emptyValues = ['', '  \t ', ',,', '\u0085'];
  const tools = Array.from({ length: 15 }, (_, i) => `t${String(i).padStart(2, '0')}`);
  const overflow = [...tools, 'x', 'y'].join(',');

  it('ignores empty normalized clicks and reserves clearing for an explicit non-additive empty string', () => {
    const query = Object.freeze(parseAnalyticsQuery(scoped));
    for (const key of ['tool', 'model']) {
      for (const value of emptyValues) {
        assert.equal(toggleDimensionValue(query, key, value, true), query);
        if (value) assert.equal(toggleDimensionValue(query, key, value), query);
      }
      assert.equal(toggleDimensionValue(query, key, overflow), query);
      const cleared = toggleDimensionValue(query, key, '');
      assert.equal(cleared[key], undefined);
      assert.equal(cleared.session, key === 'tool' ? undefined : query.session);
    }
    assert.equal(toggleDimensionValue(query, 'tool', 'x,y'), query);
    assert.equal(toggleDimensionValue(query, 'tool', 'x,y', true), query);
  });

  // Mount Dashboard with its real URL, draft and keyboard effects. Capture child props
  // at the JSX boundary so the tests need neither a browser layout nor chart rendering.
  const entry = 'virtual:dashboard-filters';
  const { module: { Dashboard, FilterBar, MobileFilterDrawer, BudgetsTab, ReportsTab, view } } = await runnerImport(entry, {
    configFile: false,
    envDir: false,
    resolve: { alias: [
      { find: /^@\/(?:contexts\/(?:Auth|Currency|I18n)Context|hooks\/usePolling|lib\/api)$/, replacement: entry + '/mocks' },
      { find: '@', replacement: fileURLToPath(new URL('../src', import.meta.url)) },
    ] },
    oxc: { jsx: { importSource: entry } },
    plugins: [{
      name: 'dashboard-filter-test',
      resolveId(id) {
        if (id === entry) return id;
        if (id.startsWith(entry + '/')) return entry + '/mocks';
      },
      load(id) {
        if (id === entry) return `
          export { Dashboard } from '@/components/dashboard/Dashboard';
          export { FilterBar } from '@/components/dashboard/FilterBar';
          export { MobileFilterDrawer } from '@/components/dashboard/filter-bar/MobileFilterDrawer';
          export { BudgetsTab } from '@/components/notifications/BudgetsTab';
          export { ReportsTab } from '@/components/notifications/ReportsTab';
          export { view } from '${entry}/mocks';
        `;
        if (id === entry + '/mocks') return `
          export const view = {};
          export const useAuth = () => ({ isGuest: view.guest, isAuthenticated: !view.guest });
          export const useI18n = () => ({ t: k => k }), useCurrency = () => ({ currency: 'USD' });
          export const createBudget = payload => { view.created = payload; }, createReportSchedule = createBudget;
          export const updateBudget = (id, payload) => { view.updated = payload; }, updateReportSchedule = updateBudget;
          export const usePolling = () => {}, fetchUpdates = async () => null;
          export const fetchAnalyticsConditional = async () => ({ notModified: true });
          export const Fragment = Symbol();
          function capture(type, props) {
            if (props.onSelectModels) view.tab = props;
            if (props.query && props.onChange) view.filter = props;
            if (props.onClearFilters) view.command = props;
            if (props.chips) view.chips = props.chips;
            if (props.groupOptions) view.drawer = props;
            if (props.title === 'filter.chip.group') view.groups = props.values;
            if (props.type === 'button' && props.onClick && !props.variant) view.add = props.onClick;
            if (props['aria-label'] === 'notify.edit') view.edit = props.onClick;
            if (props.options?.[0]?.value === 'personal') view.setScope = props.onValueChange;
            if (props.placeholder === 'notify.teamGroupPlaceholder') view.team = props;
            if (type === 'form') view.submit = props.onSubmit;
            return null;
          }
          export { capture as jsx, capture as jsxs, capture as jsxDEV };
        `;
      },
    }],
  });

  const change = (action) => act(async () => { await action(); });

  async function withRoot(win, run) {
    const previousWindow = globalThis.window;
    const previousAct = globalThis.IS_REACT_ACT_ENVIRONMENT;
    const container = Object.assign(new EventTarget(), { nodeType: 1, tagName: 'DIV', ownerDocument: new EventTarget() });
    let root;
    try {
      globalThis.window = Object.assign(win, { HTMLIFrameElement: class {} });
      globalThis.IS_REACT_ACT_ENVIRONMENT = true;
      root = createRoot(container);
      await run(root);
    } finally {
      await change(() => root?.unmount());
      if (previousWindow === undefined) delete globalThis.window;
      else globalThis.window = previousWindow;
      if (previousAct === undefined) delete globalThis.IS_REACT_ACT_ENVIRONMENT;
      else globalThis.IS_REACT_ACT_ENVIRONMENT = previousAct;
    }
  }

  async function withDashboard(search, guest, run) {
    const location = { pathname: '/', search: '?' + search, hash: '' };
    function navigate(state, title, url) {
      this.state = state;
      if (url) location.search = url.slice(location.pathname.length);
    }
    const history = { pushState: navigate, replaceState: navigate };
    const win = Object.assign(new EventTarget(), { location, history });
    const release = () => change(() => win.dispatchEvent(Object.assign(new Event('keyup'), { key: 'Shift' })));
    const preset = (range) => change(() => view.filter.onChange(withPreset(view.filter.query, range)));
    const url = () => parseAnalyticsQuery(location.search);
    await withRoot(win, async (root) => {
      const mount = (isGuest) => change(() => {
        delete view.filter;
        delete view.tab;
        delete view.command;
        view.guest = isGuest;
        root.render(createElement(Dashboard, { key: isGuest ? 'guest' : 'member' }));
      });
      await mount(guest);
      await run({ change, release, preset, url, login: () => mount(false) });
    });
  }

  for (const [label, Tab] of [['budget', BudgetsTab], ['report', ReportsTab]]) {
    it('preserves team BOMs when an admin creates and edits a ' + label, async () => {
      await withRoot(new EventTarget(), async (root) => {
        const render = (rows) => change(() => root.render(createElement(Tab, {
          isAdmin: true, userTeamGroup: 'Default', channels: [], budgets: rows, reports: rows, onReload: async () => {},
        })));
        const submit = () => change(() => view.submit({ preventDefault() {} }));
        const team = '\uFEFFTeam\uFEFF';
        view.created = view.updated = undefined;
        await render([]);
        await change(view.add);
        await change(() => view.setScope('team'));
        await change(() => view.team.onChange({ target: { value: '\u0085' + team + '\u2003' } }));
        await submit();
        assert.equal(view.created.team_group, team);

        await render([{ ...view.created, id: 'row', team_group: '\uFEFFEdited\uFEFF' }]);
        await change(view.edit);
        assert.equal(view.team.value, '\uFEFFEdited\uFEFF');
        await submit();
        assert.equal(view.updated.team_group, '\uFEFFEdited\uFEFF');
      });
    });

    it('submits the unchanged user team when a non-admin creates and edits a ' + label, async () => {
      await withRoot(new EventTarget(), async (root) => {
        const userTeamGroup = '\u0085\uFEFFTeam\uFEFF\u2003';
        const render = (rows) => change(() => root.render(createElement(Tab, {
          isAdmin: false, userShareTeamView: true, userTeamGroup,
          channels: [], budgets: rows, reports: rows, onReload: async () => {},
        })));
        const submit = () => change(() => view.submit({ preventDefault() {} }));
        view.created = view.updated = undefined;
        await render([]);
        await change(view.add);
        await change(() => view.setScope('team'));
        assert.equal(view.team.readOnly, true);
        await submit();
        assert.equal(view.created.team_group, userTeamGroup);

        await render([{ ...view.created, id: 'row', team_group: 'Previous' }]);
        await change(view.edit);
        assert.equal(view.team.value, userTeamGroup);
        await submit();
        assert.equal(view.updated.team_group, userTeamGroup);
      });
    });
  }

  it('keeps comma groups intact in commands, filter chips, mobile drafts and chip removal', async () => {
    await withDashboard('tz=UTC&group=A%2CB', false, async ({ change, url }) => {
      const pair = url();
      await change(() => view.command.onFilterGroup('A,B'));
      const single = url();
      assert.notDeepEqual(single, pair);
      const showFilters = () => {
        renderToStaticMarkup(createElement(FilterBar, view.filter));
        renderToStaticMarkup(createElement(MobileFilterDrawer, { ...view.drawer, open: true }));
        assert.deepEqual(view.groups, view.chips.map((chip) => chip.valueLabel));
        return view.groups;
      };
      assert.deepEqual(showFilters(), ['A,B']);
      await change(() => view.filter.onChange(setDimensionValues(single, 'group', ['A', 'B', 'A,B'])));
      assert.deepEqual(showFilters(), ['A', 'A,B', 'B']);
      await change(() => view.chips[0].onRemove());
      assert.deepEqual(showFilters(), ['A,B', 'B']);
      await change(() => view.chips[0].onRemove());
      assert.deepEqual(showFilters(), ['B']);
      assert.equal(url().group, 'B');
    });
  });

  it('keeps the draft and session after invalid single clicks, command filters and oversized model lists', async () => {
    await withDashboard(scoped + '&tab=analytics', false, async ({ change, release, url }) => {
      const original = url();
      await change(() => view.tab.onSelectModel('b', true));
      const draft = view.tab.visualQuery;
      assert.equal(draft.model, 'a,b');
      for (const value of emptyValues) {
        for (const additive of value ? [true, false] : [true]) {
          await change(() => view.tab.onSelectTool(value, additive));
          await change(() => view.tab.onSelectModel(value, additive));
          assert.equal(view.tab.visualQuery, draft);
        }
      }
      await change(() => view.tab.onSelectTool('x,y'));
      await change(() => view.tab.onSelectToolModel('x,y', ['c'], true));
      await change(() => view.command.onFilterTool('x,y'));
      await change(() => view.tab.onSelectModel(overflow));
      await change(() => view.command.onFilterModel(overflow));
      assert.equal(view.tab.visualQuery, draft);
      assert.deepEqual(url(), original);
      await release();
      assert.deepEqual(url(), { ...original, model: 'a,b' });
    });
  });

  it('expands batch tool values before enforcing the limit without losing a pending model', async () => {
    await withDashboard('tz=UTC&tool=' + tools.join(','), false, async ({ change, release, url }) => {
      const original = view.filter.selection;
      await change(() => view.tab.onSelectModel('a', true));
      const rejected = setDimensionValues(original, 'tool', [...tools, 'x,y']);
      assert.equal(rejected, original);
      await change(() => view.filter.onChange(rejected));
      assert.equal(view.filter.selection, original);
      assert.equal(view.tab.visualQuery.model, 'a');
      await release();
      assert.deepEqual(url(), { ...original, model: 'a' });
      const accepted = setDimensionValues(view.filter.selection, 'tool', [...tools.slice(1), 'x,y', 'x']);
      await change(() => view.filter.onChange(accepted));
      assert.equal(url().tool, [...tools.slice(1), 'x', 'y'].join(','));
    });
  });

  it('toggles all-present models and unions mixed models identically for single and batch clicks', async () => {
    for (const batch of [false, true]) {
      await withDashboard('tz=UTC&model=a,b,c', false, async ({ change, release, url }) => {
        const select = (models) => change(() => batch
          ? view.tab.onSelectModels(models, true)
          : view.tab.onSelectModel(models.join(','), true));
        await select(['A', 'b']);
        assert.equal(view.tab.visualQuery.model, 'c');
        await select(['c', 'D']);
        assert.equal(view.tab.visualQuery.model, 'c,d');
        assert.equal(url().model, 'a,b,c');
        await release();
        assert.equal(url().model, 'c,d');
      });
    }
  });

  it('carries only visible draft filters through a guest date change including the 30d fallback', async () => {
    for (const range of ['30d', '7d']) {
      await withDashboard(scoped + '&range=today', true, async ({ change, preset, release, url }) => {
        assert.equal(url().range, 'today');
        assert.equal(url().project, 'unknown');
        assert.equal(url().session, '0123456789abcdef');
        assert.equal(view.filter.query.range, '30d');
        await change(() => view.tab.onSelectModel('b', true));
        if (range === '7d') await change(() => view.tab.onSelectTool('codex', true));
        await preset(range);
        assert.equal(url().range, range);
        assert.equal(url().model, 'a');
        assert.equal(view.tab.visualQuery.model, 'a,b');
        await release();
        const tool = range === '7d' ? 'cli,codex' : 'cli';
        assert.deepEqual(url(), { range, tz: 'UTC', device: 'd1', tool, model: 'a,b' });
      });
    }
  });

  it('keeps drill-downs, comparison and a pending model when repeating the current preset', async () => {
    for (const guest of [true, false]) {
      await withDashboard(scoped + '&range=7d&compare=previous', guest, async ({ change, preset, release, url }) => {
        const selection = view.filter.selection;
        const original = url();
        assert.equal(original.compare, 'previous');
        assert.equal(original.project, 'unknown');
        assert.equal(original.session, '0123456789abcdef');
        await change(() => view.tab.onSelectModel('b', true));
        const draft = view.tab.visualQuery;
        assert.equal(draft.model, 'a,b');
        await preset('7d');
        assert.equal(view.filter.selection, selection);
        assert.equal(view.tab.visualQuery, draft);
        assert.deepEqual(url(), original);
        await release();
        assert.deepEqual(url(), { ...original, model: 'a,b' });
      });
    }
  });

  it('restores guest owner and drill-down filters on login after changing dates but not after clear all', async () => {
    for (const clear of [false, true]) {
      await withDashboard(scoped + '&range=today&owner=one', true, async ({ change, preset, login, url }) => {
        assert.equal(url().owner, undefined);
        await preset('7d');
        assert.equal(view.filter.query.project, undefined);
        assert.equal(view.filter.query.session, undefined);
        if (clear) await change(() => view.command.onClearFilters());
        await login();
        const restored = parseAnalyticsQuery(scoped + '&range=7d&owner=one');
        assert.deepEqual(url(), clear ? { range: '7d', tz: 'UTC' } : restored);
      });
    }
  });
});

function breakdownItem(key, total, cost, extra = {}) {
  return {
    key, input_tokens: total, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0,
    total_tokens: total, cost_usd: cost, record_count: 1, ...extra,
  };
}

describe('model family classification and aggregation', () => {
  it('normalizes both partial flags without losing known costs or cache savings', () => {
    for (const flag of ['partial_cost', 'partialCost', 'cost_unavailable']) {
      const missing = { [flag]: true, cost_usd: 0, cache_savings_usd: 2 };
      assert.deepEqual(mergeCostTotals([missing]), {
        cost_usd: 0, cache_savings_usd: 2, cost_unavailable: true, partial_cost: false,
      });
      assert.deepEqual(mergeCostTotals([{ ...missing, cost_usd: 3 }, { cost_usd: 4, cache_savings_usd: 1 }]), {
        cost_usd: 7, cache_savings_usd: 3, cost_unavailable: false, partial_cost: true,
      });
    }
    assert.deepEqual(mergeCostTotals([{ cost_usd: 0 }]), {
      cost_usd: 0, cache_savings_usd: 0, cost_unavailable: false, partial_cost: false,
    });
  });

  it('conserves uncategorized costs and keeps that family separate from folded trend models', () => {
    const items = [
      breakdownItem('local-b', 3, 2, { cost_unavailable: true, cache_savings_usd: 1 }),
      breakdownItem('local-a', 5, 4, { partial_cost: true, cache_savings_usd: 2 }),
    ];
    const [partial] = aggregateModelsByFamily([items[1]], false);
    assert.equal(partial.partial_cost, true);
    assert.equal(partial.partialCost, true);
    assert.equal(partial.cost_unavailable, false);
    const [family] = aggregateModelsByFamily(items, false);
    assert.equal(family.family, 'Other');
    assert.equal(family.total_tokens, 8);
    assert.equal(family.record_count, 2);
    assert.equal(family.cost_usd, 6);
    assert.equal(family.cache_savings_usd, 3);
    assert.equal(family.cost_unavailable, false);
    assert.equal(family.partial_cost, true);
    assert.equal(family.partialCost, true);

    const series = aggregateModelSeriesByFamily(
      [...items, breakdownItem('__other__', 20, 7)].map(({ key, ...point }) => ({
        key, points: [{ timestamp: '2026-03-01', ...point }],
      })), false
    );
    assert.deepEqual(series.map(({ key, points: [p] }) => [key, p.total_tokens, p.cost_usd]),
      [['Other', 8, 6], ['__other__', 20, 7]]);
    for (const locale of [zh, en]) {
      assert.ok(locale['chart.uncategorizedFamily'] && locale['chart.otherModels'] && locale['chart.otherTools']);
      assert.notEqual(locale['chart.uncategorizedFamily'], locale['chart.otherModels']);
      assert.notEqual(locale['chart.otherModels'], locale['chart.otherTools']);
      assert.ok(locale['chart.trendFamilyScope'].includes('{other}'));
    }
  });

  it('renders separate family legend labels and interpolates the folded-model scope in both languages', async () => {
    // SSR has no DOM events. Activate the real family button once during render,
    // leaving the chart, its state updates and the translation provider intact.
    const entry = 'virtual:family-trend';
    const { module: { TrendChart, I18nProvider, ThemeProvider, CurrencyProvider } } = await runnerImport(entry, {
      configFile: false,
      envDir: false,
      resolve: { alias: { '@': fileURLToPath(new URL('../src', import.meta.url)) } },
      oxc: { jsx: { importSource: entry } },
      plugins: [{
        name: 'family-trend-test',
        resolveId(id) { if (id === entry || id.startsWith(entry + '/')) return id; },
        load(id) {
          if (id === entry) return `
            export { TrendChart } from '@/components/dashboard/TrendChart';
            export { I18nProvider } from '@/contexts/I18nContext';
            export { ThemeProvider } from '@/contexts/ThemeContext';
            export { CurrencyProvider } from '@/contexts/CurrencyContext';
          `;
          if (id.startsWith(entry + '/')) return `
            import * as runtime from 'react/${id.slice(entry.length + 1)}';
            export const Fragment = runtime.Fragment;
            const labels = ${JSON.stringify([zh['chart.trendMode.family'], en['chart.trendMode.family']])};
            const selectFamily = render => (type, props, ...args) => {
              if (type === 'button' && labels.includes(props.children) && props['aria-pressed'] === false) {
                props.onClick();
              }
              return render(type, props, ...args);
            };
            export const jsx = selectFamily(runtime.jsx), jsxs = selectFamily(runtime.jsxs), jsxDEV = selectFamily(runtime.jsxDEV);
          `;
        },
      }],
    });
    const timestamp = '2026-03-01';
    const data = [{ timestamp, ...breakdownItem('total', 35, 0) }];
    const modelTimeseries = [['claude-a', 12], ['local-a', 3], ['__other__', 20]].map(([key, total_tokens]) => ({
      key, points: [{ timestamp, total_tokens, cost_usd: 0 }],
    }));
    const previousWindow = globalThis.window;
    try {
      for (const [locale, dict] of Object.entries({ zh, en })) {
        globalThis.window = { localStorage: { getItem: () => locale } };
        const chart = createElement(TrendChart, { data, modelTimeseries });
        const providers = createElement(ThemeProvider, null, createElement(CurrencyProvider, null, chart));
        const html = renderToStaticMarkup(createElement(I18nProvider, null, providers));
        const text = html.split(/<[^>]+>/).filter(Boolean);
        const other = dict['chart.otherModels'];
        const legend = ['Claude', dict['chart.uncategorizedFamily'], other];
        assert.deepEqual(text.filter((label) => legend.includes(label)), legend, locale);
        assert.ok(text.includes(dict['chart.trendFamilyScope'].replace('{other}', other)), locale);
        assert.ok(!html.includes('{other}'), locale);
      }
    } finally {
      if (previousWindow === undefined) delete globalThis.window;
      else globalThis.window = previousWindow;
    }
  });

  it('classifies all supported provider families with distinct dark/light colors', () => {
    const cases = [
      ['claude-sonnet-4-5', 'Claude'],
      ['gpt-5', 'OpenAI'],
      ['o3-mini', 'OpenAI'],
      ['gemini-2.5-pro', 'Gemini'],
      ['deepseek-reasoner', 'DeepSeek'],
      ['qwen3-coder', 'Qwen'],
      ['glm-4.5', 'GLM'],
      ['kimi-k2', 'Kimi'],
      ['minimax-m1', 'MiniMax'],
      ['grok-3', 'Grok'],
      ['doubao-pro', 'Doubao'],
      ['codestral-latest', 'Mistral'],
      ['llama-3.3-70b', 'Llama'],
      ['custom-local-model', 'Other'],
    ];
    for (const [model, expected] of cases) {
      const dark = getModelFamily(model, true);
      const light = getModelFamily(model, false);
      assert.equal(dark.family, expected);
      assert.equal(light.family, expected);
      assert.equal(dark.color, getFamilyColor(expected, true));
      assert.equal(light.color, getFamilyColor(expected, false));
    }
    for (const protoKey of ['constructor', '__proto__', 'toString', 'valueOf']) {
      assert.equal(getFamilyColor(protoKey, true), getFamilyColor('Other', true));
      assert.equal(getFamilyColor(protoKey, false), getFamilyColor('Other', false));
    }
  });

  it('aggregates model breakdown items by family preserving models list and partial cost semantics', () => {
    const rows = aggregateModelsByFamily(
      [
        {
          key: 'claude-sonnet-4-5',
          input_tokens: 100,
          output_tokens: 50,
          cache_read_tokens: 200,
          cache_write_tokens: 10,
          total_tokens: 360,
          cost_usd: 1.5,
          cache_savings_usd: 0.4,
          record_count: 3,
        },
        {
          key: 'claude-opus-4-1',
          input_tokens: 50,
          output_tokens: 50,
          cache_read_tokens: 0,
          cache_write_tokens: 0,
          total_tokens: 100,
          cost_usd: 0,
          cost_unavailable: true,
          record_count: 1,
        },
        {
          key: 'gpt-5',
          input_tokens: 80,
          output_tokens: 20,
          cache_read_tokens: 0,
          cache_write_tokens: 0,
          total_tokens: 100,
          cost_usd: 0.8,
          record_count: 2,
        },
        {
          key: 'unpriced-custom',
          input_tokens: 40,
          output_tokens: 10,
          cache_read_tokens: 0,
          cache_write_tokens: 0,
          total_tokens: 50,
          cost_usd: 0,
          cost_unavailable: true,
          record_count: 1,
        },
      ],
      true
    );

    assert.deepEqual(
      rows.map((r) => r.family),
      ['Claude', 'OpenAI', 'Other']
    );
    assert.deepEqual(rows[0].models, ['claude-sonnet-4-5', 'claude-opus-4-1']);
    assert.equal(rows[0].total_tokens, 460);
    assert.equal(rows[0].cost_usd, 1.5);
    assert.equal(rows[0].partialCost, true);
    assert.equal(rows[0].cost_unavailable, false);
    assert.equal(rows[0].cache_savings_usd, 0.4);
    assert.equal(rows[2].cost_unavailable, true);
  });

  it('aggregates model timeseries by family and keeps __other__ intact and last', () => {
    const series = aggregateModelSeriesByFamily(
      [
        {
          key: 'claude-sonnet-4-5',
          points: [
            { timestamp: '2026-03-01', total_tokens: 100, cost_usd: 0.5 },
            { timestamp: '2026-03-02', total_tokens: 50, cost_usd: 0.25 },
          ],
        },
        {
          key: 'claude-opus-4-1',
          points: [{ timestamp: '2026-03-01', total_tokens: 200, cost_usd: 1.5 }],
        },
        {
          key: 'gpt-5',
          points: [{ timestamp: '2026-03-01', total_tokens: 80, cost_usd: 0.4 }],
        },
        {
          key: '__other__',
          points: [{ timestamp: '2026-03-01', total_tokens: 500, cost_usd: 0, cost_unavailable: true }],
        },
      ],
      false
    );

    assert.deepEqual(
      series.map((s) => s.key),
      ['Claude', 'OpenAI', '__other__']
    );
    assert.deepEqual(series[0].points, [
      { timestamp: '2026-03-01', total_tokens: 300, cost_usd: 2.0, cost_unavailable: false },
      { timestamp: '2026-03-02', total_tokens: 50, cost_usd: 0.25, cost_unavailable: false },
    ]);
    assert.equal(series[2].points[0].cost_unavailable, true);
  });
});

describe('dashboard breakdown cards', async () => {
  // Keep the cards and their real context provider in the same Vite module graph.
  const entry = 'virtual:breakdown-cards';
  const { module: { I18nProvider, ModelBreakdownCard, ToolBreakdownCard, groupToolBreakdown } } =
    await runnerImport(entry, {
      configFile: false,
      envDir: false,
      resolve: { alias: { '@': fileURLToPath(new URL('../src', import.meta.url)) } },
      plugins: [{
        name: 'breakdown-card-tests',
        resolveId(id) { if (id === entry) return id; },
        load(id) {
          if (id === entry) return `
            export { I18nProvider } from '@/contexts/I18nContext';
            export { ModelBreakdownCard } from '@/components/dashboard/breakdown-charts/ModelBreakdownCard';
            export { ToolBreakdownCard } from '@/components/dashboard/breakdown-charts/ToolBreakdownCard';
            export { groupToolBreakdown } from '@/components/dashboard/breakdown-charts/helpers';
          `;
        },
      }],
    });

  function renderCard(Card, props) {
    const html = renderToStaticMarkup(createElement(I18nProvider, null, createElement(Card, {
      isDark: false, formatItemCost: (item) => String(item.cost_usd), ...props,
    })));
    const words = html.replace(/<[^>]+>/g, ' ').trim().split(/\s+/);
    return { html, words };
  }

  it('orders model and family rows deterministically and distinguishes missing shares from zero', () => {
    const byModel = [
      breakdownItem('local-missing', 50, 0, { cost_unavailable: true }),
      breakdownItem('gpt-5', 35, 0),
      breakdownItem('claude-z', 20, 2, { cost_unavailable: true }),
      breakdownItem('claude-a', 20, 2),
      breakdownItem('claude-b', 10, 4),
    ];
    const render = (modelMetric, modelView = 'model') => renderCard(ModelBreakdownCard, {
      byModel, modelMetric, modelView, selectedModels: new Set(),
    });
    const names = byModel.map((item) => item.key);
    assert.deepEqual(render('tokens').words.filter((word) => names.includes(word)),
      ['local-missing', 'gpt-5', 'claude-a', 'claude-z', 'claude-b']);
    const { html, words } = render('cost');
    assert.deepEqual(words.filter((word) => names.includes(word) || word.includes('%') || word === '—'),
      ['claude-b', '50.0%*', 'claude-a', '25.0%*', 'claude-z', '25.0%*', 'gpt-5', '0.0%*', 'local-missing', '—']);
    assert.ok(html.includes(`title="${zh['kpi.partialCost']}"`));
    const families = render('cost', 'family').words;
    assert.deepEqual(families.filter((word) => ['Claude', 'OpenAI', 'Other'].includes(word) || word.includes('%') || word === '—'),
      ['Claude', '100.0%*', 'OpenAI', '0.0%*', 'Other', '—']);
  });

  it('ranks a genuinely free model ahead of an alphabetically earlier unpriced model in either input order', () => {
    const free = breakdownItem('z-free', 10, 0);
    const missing = breakdownItem('a-missing', 10, 0, { cost_unavailable: true });
    for (const byModel of [[missing, free], [free, missing]]) {
      const { words } = renderCard(ModelBreakdownCard, {
        byModel, modelMetric: 'cost', modelView: 'model', selectedModels: new Set(),
      });
      assert.deepEqual(words.filter((word) => word === free.key || word === missing.key), [free.key, missing.key]);
    }
  });

  it('ranks tools by the active metric and marks an unpriced tool share as unavailable', () => {
    const byTool = [
      breakdownItem('unpriced', 30, 0, { cost_unavailable: true }),
      breakdownItem('frequent', 50, 1),
      breakdownItem('expensive', 20, 3),
    ];
    const render = (toolMetric) => renderCard(ToolBreakdownCard, {
      byTool, toolMetric, selectedTools: new Set(), formatSubtotal: String,
    }).words.filter((word) => byTool.some((item) => word === item.key) || word.includes('%') || word === '—');
    assert.deepEqual(render('tokens'), ['frequent', '50.0%', 'unpriced', '30.0%', 'expensive', '20.0%']);
    assert.deepEqual(render('cost'), ['expensive', '75.0%*', 'frequent', '25.0%*', 'unpriced', '—']);
  });

  it('breaks tied tool token counts by key and ranks genuine zero costs ahead of missing costs', () => {
    const byTool = [
      breakdownItem('z-free', 10, 0),
      breakdownItem('a-missing', 10, 0, { cost_unavailable: true }),
    ];
    const order = (rows, toolMetric) => renderCard(ToolBreakdownCard, {
      byTool: rows, toolMetric, selectedTools: new Set(), formatSubtotal: String,
    }).words.filter((word) => word === 'z-free' || word === 'a-missing');
    const expected = { tokens: ['a-missing', 'z-free'], cost: ['z-free', 'a-missing'] };
    const orders = [byTool, [...byTool].reverse()].map((rows) => ({
      tokens: order(rows, 'tokens'), cost: order(rows, 'cost'),
    }));
    assert.deepEqual(orders, [expected, expected]);
  });

  it('carries partial tool costs and savings through Other and the full card subtotal', () => {
    const byTool = [
      breakdownItem('main', 95, 199),
      breakdownItem('minor', 3, 1, { partialCost: true, cache_savings_usd: 2 }),
      breakdownItem('missing', 2, 0, { cost_unavailable: true, cache_savings_usd: 3 }),
    ];
    const { displayTools: [, other] } = groupToolBreakdown(byTool, 'cost', 200, () => 'Other');
    assert.equal(other.key, '__other__');
    assert.equal(other.total_tokens, 5);
    assert.equal(other.cost_usd, 1);
    assert.equal(other.cache_savings_usd, 5);
    assert.equal(other.partial_cost, true);
    assert.equal(other.partialCost, true);
    assert.equal(other.cost_unavailable, false);
    const { html, words } = renderCard(ToolBreakdownCard, {
      byTool, toolMetric: 'cost', selectedTools: new Set(),
      formatSubtotal: (amount, incomplete) => incomplete ? `≥${amount}` : String(amount),
    });
    assert.ok(html.includes(`title="${zh['kpi.partialCost']} · ≥200"`));
    assert.ok(words.includes('99.5%*'));
    assert.ok(words.includes('0.5%*'));
  });
});

describe('tool x model cross-attribution matrix', () => {
  const sampleItems = [
    {
      tool: 'claude-code',
      model: 'claude-sonnet-4-5',
      input_tokens: 10000,
      output_tokens: 2000,
      cache_read_tokens: 90000,
      cache_write_tokens: 0,
      total_tokens: 102000,
      cost_usd: 1.5,
      cache_savings_usd: 0.9,
      record_count: 10,
    },
    {
      tool: 'cursor',
      model: 'claude-sonnet-4-5',
      input_tokens: 50000,
      output_tokens: 5000,
      cache_read_tokens: 50000,
      cache_write_tokens: 0,
      total_tokens: 105000,
      cost_usd: 2.5,
      cache_savings_usd: 0.4,
      record_count: 12,
    },
    {
      tool: 'codex',
      model: 'gpt-4o',
      input_tokens: 20000,
      output_tokens: 4000,
      cache_read_tokens: 40000,
      cache_write_tokens: 0,
      total_tokens: 64000,
      cost_usd: 0.8,
      cache_savings_usd: 0.2,
      record_count: 8,
    },
    {
      tool: 'opencode',
      model: 'local-custom-llm',
      input_tokens: 5000,
      output_tokens: 1000,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
      total_tokens: 6000,
      cost_usd: 0,
      cost_unavailable: true,
      record_count: 3,
    },
  ];

  it('builds model-view matrix, ranks by cost and detects cross-tool cache efficiency gap', () => {
    const matrix = buildToolModelMatrix(sampleItems, { view: 'model', metric: 'cost', isDark: false });
    assert.deepEqual(
      matrix.columns.map((c) => c.key),
      ['claude-sonnet-4-5', 'gpt-4o', 'local-custom-llm']
    );
    assert.deepEqual(
      matrix.rows.map((r) => r.tool),
      ['cursor', 'claude-code', 'codex', 'opencode']
    );
    assert.equal(matrix.insights.topPair?.tool, 'cursor');
    assert.equal(matrix.insights.topPair?.colKey, 'claude-sonnet-4-5');
    assert.equal(matrix.insights.cacheGap?.colKey, 'claude-sonnet-4-5');
    assert.equal(matrix.insights.cacheGap?.bestTool, 'claude-code');
    assert.equal(matrix.insights.cacheGap?.worstTool, 'cursor');
    assert.ok(Math.abs((matrix.insights.cacheGap?.diffPoints ?? 0) - 40) < 0.1);
    assert.equal(matrix.rows[3].costUnavailable, true);
    assert.equal(matrix.totalPartialCost, true);
    assert.equal(matrix.insights.toolCount, 4);
    assert.equal(matrix.insights.modelCount, 3);
    assert.equal(matrix.insights.pairCount, 4);
  });

  it('aggregates tail models into __other__ column and groups cleanly in family view', () => {
    const manyModels = Array.from({ length: 8 }, (_, idx) => ({
      tool: idx % 2 === 0 ? 'claude-code' : 'codex',
      model: idx < 2 ? `claude-sonnet-${idx}` : `gpt-5-${idx}`,
      input_tokens: (8 - idx) * 1000,
      output_tokens: 100,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
      total_tokens: (8 - idx) * 1000 + 100,
      cost_usd: idx === 7 ? 0 : (8 - idx) * 0.5,
      cost_unavailable: idx === 7,
      record_count: 1,
    }));

    const modelView = buildToolModelMatrix(manyModels, {
      view: 'model',
      metric: 'tokens',
      isDark: true,
      maxCols: 4,
    });
    assert.equal(modelView.columns.length, 5);
    assert.equal(modelView.columns[4].key, MATRIX_OTHER_KEY);
    assert.equal(modelView.columns[4].isOther, true);
    assert.equal(modelView.columns[4].models.length, 4);
    assert.equal(modelView.columns[4].partialCost, true);

    const familyView = buildToolModelMatrix(manyModels, {
      view: 'family',
      metric: 'tokens',
      isDark: true,
    });
    assert.deepEqual(
      familyView.columns.map((c) => c.key),
      ['OpenAI', 'Claude']
    );
    assert.equal(familyView.columns[0].models.length, 6);
    assert.equal(familyView.columns[1].models.length, 2);
  });

  it('preserves existing partial costs through family cells, submodels and ranked pairs', () => {
    const matrix = buildToolModelMatrix([{ ...sampleItems[0], partial_cost: true }], {
      view: 'family', metric: 'cost', isDark: false,
    });
    const cell = matrix.rows[0].cells.Claude;
    const pair = matrix.rankedPairs[0];
    assert.equal(matrix.totalPartialCost, true);
    for (const item of [matrix.rows[0], matrix.columns[0], cell, pair, cell.subModels[0], pair.subModels[0]]) {
      assert.equal(item.costUSD, 1.5);
      assert.equal(item.partialCost, true);
      assert.equal(item.costUnavailable, false);
    }
    assert.equal(cell.costPerMillion, null);
    assert.equal(pair.costPerMillion, null);
    const unavailable = buildToolModelMatrix([{ ...sampleItems[0], cost_usd: 0, cost_unavailable: true }], {
      view: 'family', metric: 'cost', isDark: false,
    });
    assert.equal(unavailable.rows[0].cells.Claude.costPerMillion, null);
    assert.equal(unavailable.rankedPairs[0].costPerMillion, null);
  });

  it('keeps hidden pairs in period shares for cost, tokens and cache rate', () => {
    const visible = { ...sampleItems[0], cost_usd: 3 };
    const hidden = { ...sampleItems[1], record_count: 1, cost_usd: 1, cost_unavailable: true };
    const tokenShare = visible.total_tokens / (visible.total_tokens + hidden.total_tokens);
    for (const metric of ['cost', 'tokens', 'cache_rate']) {
      const all = buildToolModelMatrix([visible, hidden], { view: 'family', metric, isDark: false });
      const matrix = buildToolModelMatrix([visible, hidden], {
        view: 'family', metric, isDark: false, thresholdMode: 'records', minThreshold: 5,
      });
      assert.equal(matrix.minorFilter.hiddenCostUSD, 1);
      const [row] = matrix.rows;
      const cell = row.cells.Claude;
      assert.equal(matrix.rows.length, 1);
      assert.equal(row.shareOfTotal, all.rows.find((item) => item.tool === visible.tool).shareOfTotal);
      for (const item of [row, matrix.columns[0], cell, matrix.rankedPairs[0]]) {
        assert.equal(item.shareOfTotal, metric === 'cost' ? 0.75 : tokenShare, metric);
      }
      assert.equal(cell.shareOfRow, 1);
      assert.equal(cell.shareOfCol, 1);
    }
  });

  it('uses only visible pairs for row and column shares but all pairs for period shares', () => {
    const pair = (tool, model, tokens, cost, records = 10) => ({
      ...breakdownItem(model, tokens, cost), tool, model, record_count: records,
    });
    const items = [
      pair('cli', 'claude-a', 30, 6),
      pair('cli', 'gpt-5', 20, 2),
      pair('editor', 'claude-a', 10, 4),
      pair('cli', 'gemini-pro', 15, 3, 1),
      pair('other-tool', 'claude-a', 25, 9, 1),
    ];
    for (const metric of ['cost', 'tokens', 'cache_rate']) {
      const matrix = buildToolModelMatrix(items, {
        view: 'family', metric, isDark: false, thresholdMode: 'records', minThreshold: 5,
      });
      assert.equal(matrix.minorFilter.hiddenPairCount, 2);
      const cell = matrix.rows.find((row) => row.tool === 'cli').cells.Claude;
      const ranked = matrix.rankedPairs.find((row) => row.tool === 'cli' && row.colKey === 'Claude');
      const expected = metric === 'cost' ? [6 / 24, 6 / 8, 6 / 10] : [30 / 100, 30 / 50, 30 / 40];
      assert.deepEqual([cell.shareOfTotal, cell.shareOfRow, cell.shareOfCol], expected, metric);
      assert.deepEqual([ranked.shareOfTotal, ranked.shareOfTool, ranked.shareOfCol], expected, metric);
    }
  });

  it('handles empty datasets safely', () => {
    const empty = buildToolModelMatrix([], { view: 'model', metric: 'cost', isDark: false });
    assert.deepEqual(empty.columns, []);
    assert.deepEqual(empty.rows, []);
    assert.deepEqual(empty.rankedPairs, []);
    assert.equal(empty.hiddenModelCount, 0);
    assert.equal(empty.minorFilter.hiddenPairCount, 0);
    assert.equal(empty.insights.topPair, null);
    assert.equal(empty.insights.topSavingsPair, null);
    assert.equal(empty.insights.cacheGap, null);
    assert.equal(empty.insights.bestCachePair, null);
  });

  it('filters minor noise pairs by absolute tokens or records without penalizing cheap models', () => {
    const volumeItems = [
      {
        tool: 'antigravity',
        model: 'gemini-4-neon',
        input_tokens: 100_000_000,
        output_tokens: 10_000_000,
        cache_read_tokens: 600_000_000,
        cache_write_tokens: 0,
        total_tokens: 710_000_000,
        cost_usd: 340,
        cache_savings_usd: 120,
        record_count: 200,
      },
      // Naturally cheap model with high token & record volume ($0.15 only) -> MUST be preserved!
      {
        tool: 'antigravity',
        model: 'gemini-flash-cheap',
        input_tokens: 2_500_000,
        output_tokens: 500_000,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        total_tokens: 3_000_000,
        cost_usd: 0.15,
        cache_savings_usd: 0,
        record_count: 45,
      },
      // Unpriced local model with 20M tokens -> MUST be preserved!
      {
        tool: 'opencode',
        model: 'local-qwen-32b',
        input_tokens: 18_000_000,
        output_tokens: 2_000_000,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        total_tokens: 20_000_000,
        cost_usd: 0,
        cost_unavailable: true,
        record_count: 40,
      },
      // Tiny noise pair (42K tokens, 2 records) -> filtered under >=1M tokens or >=20 records
      {
        tool: 'qoder',
        model: 'tiny-model-x',
        input_tokens: 10_000,
        output_tokens: 2_000,
        cache_read_tokens: 30_000,
        cache_write_tokens: 0,
        total_tokens: 42_000,
        cost_usd: 0.008,
        cache_savings_usd: 0.01,
        record_count: 2,
      },
    ];

    const byTokens = buildToolModelMatrix(volumeItems, {
      view: 'model',
      metric: 'cost',
      isDark: false,
      thresholdMode: 'tokens',
      minThreshold: 1_000_000,
    });
    assert.deepEqual(
      byTokens.rows.map((r) => r.tool),
      ['antigravity', 'opencode']
    );
    assert.equal(byTokens.minorFilter.mode, 'tokens');
    assert.equal(byTokens.minorFilter.hiddenPairCount, 1);
    assert.equal(byTokens.minorFilter.hiddenToolCount, 1);
    assert.equal(byTokens.minorFilter.hiddenTokens, 42_000);
    assert.equal(byTokens.minorFilter.hiddenRecords, 2);
    assert.equal(byTokens.minorFilter.bypassed, false);

    const byRecords = buildToolModelMatrix(volumeItems, {
      view: 'model',
      metric: 'cost',
      isDark: false,
      thresholdMode: 'records',
      minThreshold: 20,
    });
    assert.deepEqual(
      byRecords.rows.map((r) => r.tool),
      ['antigravity', 'opencode']
    );
    assert.equal(byRecords.minorFilter.mode, 'records');
    assert.equal(byRecords.minorFilter.hiddenPairCount, 1);

    // Safety fallback: when all pairs are below threshold, automatically show all
    const allTiny = [
      {
        tool: 'tool-a',
        model: 'model-a',
        input_tokens: 10_000,
        output_tokens: 1_000,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        total_tokens: 11_000,
        cost_usd: 0.01,
        record_count: 2,
      },
      {
        tool: 'tool-b',
        model: 'model-b',
        input_tokens: 20_000,
        output_tokens: 2_000,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        total_tokens: 22_000,
        cost_usd: 0.02,
        record_count: 3,
      },
    ];
    const fallback = buildToolModelMatrix(allTiny, {
      view: 'model',
      metric: 'cost',
      isDark: false,
      thresholdMode: 'tokens',
      minThreshold: 1_000_000,
    });
    assert.equal(fallback.minorFilter.bypassed, true);
    assert.equal(fallback.minorFilter.hiddenPairCount, 0);
    assert.equal(fallback.rankedPairs.length, 2);
  });

  it('uses sqrt/power intensity scaling, exposes subModels/shares/rankedPairs and expandAllCols', () => {
    const many = Array.from({ length: 9 }, (_, idx) => ({
      tool: idx < 5 ? 'antigravity' : 'codex',
      model: `model-${idx}`,
      input_tokens: idx === 0 ? 100_000 : 10_000,
      output_tokens: 2_000,
      cache_read_tokens: idx === 0 ? 900_000 : 40_000,
      cache_write_tokens: 0,
      total_tokens: idx === 0 ? 1_002_000 : 52_000,
      cost_usd: idx === 0 ? 100 : 4,
      cache_savings_usd: idx === 0 ? 50 : 1.5,
      record_count: 10,
    }));

    const folded = buildToolModelMatrix(many, {
      view: 'model',
      metric: 'cost',
      isDark: true,
      maxCols: 4,
    });
    assert.equal(folded.hiddenModelCount, 5);
    assert.equal(folded.columns.length, 5);
    assert.equal(folded.columns[4].key, MATRIX_OTHER_KEY);
    // Sqrt intensity for $4 / $100 = sqrt(0.04) = 0.2 (instead of linear 0.04)
    const antigravityRow = folded.rows.find((r) => r.tool === 'antigravity');
    assert.ok(antigravityRow);
    const cell0 = antigravityRow.cells['model-0'];
    const cell1 = antigravityRow.cells['model-1'];
    assert.equal(cell0.intensity, 1);
    assert.ok(Math.abs(cell1.intensity - 0.2) < 1e-6);
    assert.ok(cell0.costPerMillion !== null && Math.abs(cell0.costPerMillion - (100 / 1.002)) < 0.1);
    assert.ok(cell0.shareOfRow > 0.8 && cell0.shareOfRow < 0.9);
    assert.equal(cell0.shareOfCol, 1);

    // Other column cell carries subModels breakdown for the popover
    const codexRow = folded.rows.find((r) => r.tool === 'codex');
    assert.ok(codexRow);
    const codexOther = codexRow.cells[MATRIX_OTHER_KEY];
    assert.equal(codexOther.subModels.length, 4);

    // Ranking view never folds tail models
    assert.equal(folded.rankedPairs.length, 9);
    assert.equal(folded.rankedPairs[0].colKey, 'model-0');

    // expandAllCols unfolds every column while retaining hiddenModelCount metadata
    const expanded = buildToolModelMatrix(many, {
      view: 'model',
      metric: 'cost',
      isDark: true,
      maxCols: 4,
      expandAllCols: true,
    });
    assert.equal(expanded.columns.length, 9);
    assert.equal(expanded.columns.some((c) => c.isOther), false);
    assert.equal(expanded.hiddenModelCount, 5);
    assert.equal(expanded.heatLegend.length, 5);
    assert.equal(expanded.insights.topSavingsPair?.tool, 'antigravity');
    assert.equal(expanded.insights.topSavingsPair?.savingsUSD, 50);
    assert.deepEqual(expanded.insights.topPair?.models, ['model-0']);
  });

  it('guards cache rate insights against tiny single-record statistical noise', () => {
    const itemsWithTinyNoise = [
      {
        tool: 'claude-code',
        model: 'claude-sonnet-4-5',
        input_tokens: 100_000,
        output_tokens: 10_000,
        cache_read_tokens: 800_000,
        cache_write_tokens: 0,
        total_tokens: 910_000,
        cost_usd: 15,
        cache_savings_usd: 8,
        record_count: 50,
      },
      // Tiny 1-record request with 99% cache hit should NOT beat a statistically significant workload
      {
        tool: 'tiny-tool',
        model: 'claude-sonnet-4-5',
        input_tokens: 10,
        output_tokens: 5,
        cache_read_tokens: 990,
        cache_write_tokens: 0,
        total_tokens: 1005,
        cost_usd: 0.001,
        cache_savings_usd: 0.002,
        record_count: 1,
      },
    ];

    const res = buildToolModelMatrix(itemsWithTinyNoise, {
      view: 'model',
      metric: 'cache_rate',
      isDark: false,
    });
    assert.equal(res.insights.bestCachePair?.tool, 'claude-code');
    assert.equal(res.insights.cacheGap, null);
  });
});

describe('i18n dictionaries', () => {
  it('keeps zh and en keys, non-empty values, and interpolation placeholders aligned', () => {
    const zhKeys = Object.keys(zh).sort();
    const enKeys = Object.keys(en).sort();
    assert.deepEqual(enKeys, zhKeys);

    const extractPlaceholders = (text) =>
      Array.from(new Set(Array.from(text.matchAll(/\{([a-zA-Z0-9_]+)\}/g), (m) => m[1]))).sort();

    for (const key of zhKeys) {
      assert.equal(typeof zh[key], 'string', `zh[${key}] must be a string`);
      assert.equal(typeof en[key], 'string', `en[${key}] must be a string`);
      assert.ok(zh[key].trim().length > 0, `zh[${key}] must be non-empty`);
      assert.ok(en[key].trim().length > 0, `en[${key}] must be non-empty`);
      assert.deepEqual(
        extractPlaceholders(en[key]),
        extractPlaceholders(zh[key]),
        `interpolation placeholders mismatch for key "${key}"`,
      );
    }
  });
});

describe('toolModelMatrix heat styles helpers', () => {
  it('classifies cache rate and intensity tiers across all 5 boundaries', () => {
    assert.equal(CACHE_RATE_TIER_LABELS.length, 5);
    assert.deepEqual(
      [0, 0.499, 0.5, 0.749, 0.75, 0.899, 0.9, 0.939, 0.94, 1].map(getCacheRateTierIndex),
      [0, 0, 1, 1, 2, 2, 3, 3, 4, 4],
    );
    assert.deepEqual(
      [0, 0.119, 0.12, 0.209, 0.21, 0.449, 0.45, 0.779, 0.78, 1].map(getIntensityTierIndex),
      [0, 0, 1, 1, 2, 2, 3, 3, 4, 4],
    );
  });

  it('returns empty styles when unavailable or zero intensity and distinct dark/light styles otherwise', () => {
    assert.deepEqual(getHeatStyle('cost', 0.8, false, true), {});
    assert.deepEqual(getHeatStyle('cost', 0, false, false), {});
    assert.deepEqual(getHeatStyle('cache_rate', 0.8, true, false, null), {});

    for (const metric of ['cost', 'tokens', 'cache_rate']) {
      const light = getHeatStyle(metric, 0.9, false, false, 0.96);
      const dark = getHeatStyle(metric, 0.9, true, false, 0.96);
      assert.ok(light.backgroundColor && light.borderColor);
      assert.ok(dark.backgroundColor && dark.borderColor);
      assert.notEqual(light.backgroundColor, dark.backgroundColor);
    }
  });

  it('resolves metric text, bar, accent classes and formatting labels consistently', () => {
    assert.equal(getCacheRateTextClass(null), 'text-foreground');
    assert.equal(getCacheRateBarClass(null), 'bg-muted-foreground/30');
    assert.equal(getMetricValueTextClass('cost', 0.9, true), 'text-muted-foreground');
    assert.match(getMetricValueTextClass('cost', 0.9, false), /amber/);
    assert.match(getMetricValueTextClass('tokens', 0.5, false), /sky/);
    assert.match(getMetricTierBarClass('cache_rate', 0.5, 0.95), /emerald/);
    assert.match(getMetricAccentClass('cost'), /amber/);
    assert.match(getMetricAccentClass('tokens'), /sky/);
    assert.match(getMetricAccentClass('cache_rate'), /emerald/);
    assert.equal(formatSharePercent(0.1234), '12.3%');
    assert.equal(formatThresholdOption('tokens', 0, 'All', (c) => `>=${c}`), 'All');
    assert.equal(formatThresholdOption('tokens', 1_000_000, 'All', (c) => `>=${c}`), '≥1M');
    assert.equal(formatThresholdOption('tokens', 100_000, 'All', (c) => `>=${c}`), '≥100K');
    assert.equal(formatThresholdOption('tokens', 500, 'All', (c) => `>=${c}`), '≥500');
    assert.equal(formatThresholdOption('records', 20, 'All', (c) => `${c} recs`), '20 recs');
  });
});

describe('update status and version badge resolution', () => {
  it('parses and compares semver including prereleases and git-describe suffixes', () => {
    assert.deepEqual(parseSemver('v1.2.3-7-gbea47d7-dirty'), {
      major: 1,
      minor: 2,
      patch: 3,
      prerelease: [],
      gitCommits: 7,
    });
    assert.equal(parseSemver('dev'), null);
    assert.equal(parseSemver(''), null);
    assert.equal(compareVersions('0.3.0', '0.2.9'), 1);
    assert.equal(compareVersions('0.3.0', '0.3.0-rc.1'), 1);
    assert.equal(compareVersions('0.3.0', 'v0.3.0-2-gabcdef'), -1);
    assert.equal(isOutdatedVersion('0.2.0', '0.3.0'), true);
    assert.equal(isOutdatedVersion('v0.3.0-2-gabcdef', '0.3.0'), false);
    assert.equal(isOutdatedVersion('', '0.3.0'), false);
    assert.equal(isOutdatedVersion('dev', '0.3.0'), false);
    assert.equal(isOutdatedVersion('0.2.0', ''), false);
    assert.equal(isUpToDateVersion('0.3.0', '0.3.0'), true);
    assert.equal(isUpToDateVersion('0.4.0', '0.3.0'), true);
    assert.equal(isUpToDateVersion('v0.3.0-2-gabcdef', '0.3.0'), true);
    assert.equal(isUpToDateVersion('0.2.0', '0.3.0'), false);
    assert.equal(isUpToDateVersion('', '0.3.0'), false);
    assert.equal(isUpToDateVersion('dev', '0.3.0'), false);
    assert.equal(isUpToDateVersion('0.3.0', ''), false);
    assert.equal(formatVersionLabel('0.3.0'), 'v0.3.0');
    assert.equal(formatVersionLabel('dev'), 'dev');
    assert.equal(formatVersionLabel(''), '—');
    assert.equal(isUpdateInProgress('downloading'), true);
    assert.equal(isUpdateInProgress('succeeded'), false);
  });

  it('resolves per-device badges without showing stale succeeded on outdated devices', () => {
    assert.deepEqual(
      resolveDeviceUpdateBadge({ agent_version: '0.2.0', update_status: 'succeeded' }, '0.3.0'),
      { kind: 'outdated' },
    );
    assert.deepEqual(
      resolveDeviceUpdateBadge({ agent_version: '0.2.0', update_status: '' }, '0.3.0'),
      { kind: 'outdated' },
    );
    assert.deepEqual(
      resolveDeviceUpdateBadge({ agent_version: '0.3.0', update_status: '' }, '0.3.0'),
      { kind: 'up_to_date' },
    );
    assert.deepEqual(
      resolveDeviceUpdateBadge({ agent_version: '0.3.0', update_status: 'succeeded' }, '0.3.0'),
      { kind: 'up_to_date' },
    );
    assert.deepEqual(
      resolveDeviceUpdateBadge({ agent_version: '0.2.0', update_status: 'downloading' }, '0.3.0'),
      { kind: 'downloading' },
    );
    assert.deepEqual(
      resolveDeviceUpdateBadge({ agent_version: '0.2.0', update_status: 'failed' }, '0.3.0'),
      { kind: 'failed' },
    );
    assert.deepEqual(
      resolveDeviceUpdateBadge({ agent_version: '0.2.0', update_status: 'failed' }, ''),
      { kind: 'failed' },
    );
    assert.deepEqual(
      resolveDeviceUpdateBadge({ agent_version: '0.3.0', update_status: 'failed' }, '0.3.0'),
      { kind: 'up_to_date' },
    );
    assert.equal(
      resolveDeviceUpdateBadge({ agent_version: '0.2.0', update_status: 'succeeded' }, ''),
      null,
    );
    assert.equal(
      resolveDeviceUpdateBadge({ agent_version: '', update_status: 'succeeded' }, '0.3.0'),
      null,
    );
    assert.equal(
      resolveDeviceUpdateBadge({ agent_version: 'dev', update_status: 'succeeded' }, '0.3.0'),
      null,
    );
    assert.deepEqual(
      resolveDeviceUpdateBadge({ agent_version: '0.3.0', update_status: 'custom_state' }, '0.3.0'),
      { kind: 'unknown', rawStatus: 'custom_state' },
    );
  });

  it('avoids false up-to-date badges on Hub and agent summary when latest version is unknown', () => {
    assert.equal(resolveHubVersionBadge({ current_version: '0.2.0', update_available: true }, '0.3.0'), 'update_available');
    assert.equal(resolveHubVersionBadge({ current_version: '0.3.0', update_available: false }, '0.3.0'), 'up_to_date');
    assert.equal(resolveHubVersionBadge({ current_version: '0.2.0', update_available: false }, ''), null);
    assert.equal(resolveHubVersionBadge({ current_version: 'dev', update_available: false }, '0.3.0'), null);
    assert.equal(resolveHubTaskBadge('succeeded'), null);
    assert.deepEqual(resolveHubTaskBadge('restarting'), { kind: 'restarting' });

    assert.deepEqual(
      resolveAgentsSummaryBadge([{ agent_version: '0.2.0' }], '0.3.0', 1),
      { kind: 'outdated', count: 1 },
    );
    assert.deepEqual(
      resolveAgentsSummaryBadge([{ agent_version: '0.3.0' }], '0.3.0', 0),
      { kind: 'all_up_to_date' },
    );
    assert.equal(
      resolveAgentsSummaryBadge([{ agent_version: '0.2.0' }], '', 0),
      null,
    );
    assert.equal(
      resolveAgentsSummaryBadge([{ agent_version: '' }, { agent_version: 'dev' }], '0.3.0', 0),
      null,
    );
    assert.equal(
      resolveAgentsSummaryBadge([{ agent_version: '0.3.0', disabled: true }], '0.3.0', 0),
      null,
    );
    assert.equal(
      resolveAgentsSummaryBadge([{ agent_version: '0.2.0' }], '0.3.0', 0),
      null,
    );
  });
});

describe('dashboardNav & dashboardMetrics', () => {
  it('parses monitoring and management tabs with guest fallback', () => {
    assert.equal(parseTabFromSearch('?tab=analytics', false), 'analytics');
    assert.equal(parseTabFromSearch('?tab=pricing', false), 'pricing');
    assert.equal(parseTabFromSearch('?tab=updates', false), 'updates');
    assert.equal(parseTabFromSearch('?tab=notifications', false), 'overview');
    assert.equal(parseTabFromSearch('?tab=cards', false), 'overview');
    assert.equal(parseTabFromSearch('?tab=notifications', true), 'notifications');
    assert.equal(parseTabFromSearch('?tab=cards', true), 'cards');
    assert.equal(parseTabFromSearch('?tab=unknown', true), 'overview');
    assert.equal(canAccessTab('cards', false), false);
    assert.equal(isMonitoringTab('devices'), true);
    assert.equal(isManagementTab('pricing'), true);
  });

  it('computes heatmap active days, current streak and longest streak', () => {
    const streaks = computeHeatmapStreaks(
      [
        { date: '2026-12-15', total_tokens: 100 },
        { date: '2026-12-16', total_tokens: 200 },
        { date: '2026-12-17', total_tokens: 300 },
        { date: '2026-12-18', total_tokens: 400 },
        { date: '2026-12-20', total_tokens: 50 },
        { date: '2026-12-21', total_tokens: 80 },
      ],
      '2026-12-22',
      365
    );
    assert.equal(streaks.activeDays, 6);
    assert.equal(streaks.currentStreak, 2); // counting from yesterday since today has no activity yet
    assert.equal(streaks.longestStreak, 4);
  });

  it('normalizes full ISO timestamps in computeHeatmapStreaks', () => {
    const streaks = computeHeatmapStreaks(
      [
        { date: '2026-12-20T00:00:00Z', total_tokens: 100 },
        { date: '2026-12-21T12:30:00+08:00', total_tokens: 200 },
        { date: '2026-12-22T01:00:00Z', total_tokens: 50 },
      ],
      '2026-12-22',
      365
    );
    assert.equal(streaks.activeDays, 3);
    assert.equal(streaks.currentStreak, 3);
    assert.equal(streaks.longestStreak, 3);
  });

  it('computes linear budget projections safely', () => {
    const start = '2026-12-01T00:00:00Z';
    const end = '2026-12-31T00:00:00Z';
    const mid = Date.parse('2026-12-16T00:00:00Z');
    const proj = computeBudgetProjection(25, start, end, mid);
    assert.equal(proj.remainingDays, 15);
    assert.ok(proj.projectedUsed !== null && Math.abs(proj.projectedUsed - 50) < 0.01);

    const early = computeBudgetProjection(5, start, end, Date.parse('2026-12-01T01:00:00Z'));
    assert.equal(early.projectedUsed, null);
  });
});

describe('brandIcons resolution, ID scoping, and SVG dark-mode safety', () => {
  it('prefers model-specific icons over generic parent marks and handles long-tail models', () => {
    assert.equal(resolveModelIconKey('claude-sonnet-4-5-20250929'), 'claude');
    assert.equal(resolveModelIconKey('Claude'), 'claude');
    assert.equal(resolveModelIconKey('gpt-5-codex'), 'openai');
    assert.equal(resolveModelIconKey('o3-mini'), 'openai');
    assert.equal(resolveModelIconKey('gemini-2.5-pro'), 'gemini');
    assert.equal(resolveModelIconKey('google/gemma-3-27b'), 'gemma');
    assert.equal(resolveModelIconKey('deepseek-reasoner'), 'deepseek');
    assert.equal(resolveModelIconKey('qwen3-coder'), 'qwen');
    assert.equal(resolveModelIconKey('glm-4.5'), 'glm');
    assert.equal(resolveModelIconKey('kimi-k2'), 'kimi');
    assert.equal(resolveModelIconKey('MiniMax-M1'), 'minimax');
    assert.equal(resolveModelIconKey('grok-code-fast'), 'grok');
    assert.equal(resolveModelIconKey('doubao-1.5-pro'), 'doubao');
    assert.equal(resolveModelIconKey('codestral-latest'), 'mistral');
    assert.equal(resolveModelIconKey('meta-llama/llama-3.3-70b'), 'llama');
    // Long-tail models
    assert.equal(resolveModelIconKey('step-2-16k'), 'stepfun');
    assert.equal(resolveModelIconKey('longcat-flash'), 'longcat');
    assert.equal(resolveModelIconKey('command-r-plus'), 'cohere');
    assert.equal(resolveModelIconKey('amazon.nova-pro-v1:0'), 'bedrock');
    assert.equal(resolveModelIconKey('sonar-pro'), 'perplexity');
    assert.equal(resolveModelIconKey('nvidia/llama-3.1-nemotron-70b'), 'nvidia');
    assert.equal(resolveModelIconKey('hunyuan-turbo'), 'hunyuan');
    assert.equal(resolveModelIconKey('hy4flash'), 'hunyuan');
    assert.equal(resolveModelIconKey('hy-4-flash'), 'hunyuan');
    assert.equal(resolveModelIconKey('tencent/hy-t1'), 'hunyuan');
    assert.equal(resolveModelIconKey('ernie-4.5'), 'wenxin');
    assert.equal(resolveModelIconKey('spark-max'), 'spark');
    assert.equal(resolveModelIconKey('yi-lightning'), 'yi');
    assert.equal(resolveModelIconKey('baichuan4'), 'baichuan');
    assert.equal(resolveModelIconKey('internlm3-8b'), 'internlm');
    assert.equal(resolveModelIconKey('phi-4'), 'microsoft');
    assert.equal(resolveModelIconKey('phi4'), 'microsoft');
    assert.equal(resolveModelIconKey('mai-code-2-Flash'), 'microsoft');
    assert.equal(resolveModelIconKey('MAI-Code-2'), 'microsoft');
    assert.equal(resolveModelIconKey('raptor-mini'), 'microsoft');
    assert.equal(resolveModelIconKey('seed-1.6-thinking'), 'doubao');
    assert.equal(resolveModelIconKey('qvq-max'), 'qwen');
    assert.equal(resolveModelIconKey('sonnet-4.5'), 'claude');
    assert.equal(resolveModelIconKey('mimo-v2-flash'), 'mimo');
    assert.equal(resolveModelIconKey('kwaipilot/kat-coder-pro'), 'kwaipilot');
    assert.equal(resolveModelIconKey('inclusionai/ling-1t'), 'ling');
    assert.equal(resolveModelIconKey('mercury-coder'), 'inception');
    assert.equal(resolveModelIconKey('vertex_ai/meta/muse-spark-1.3'), 'llama');
    assert.equal(resolveModelIconKey('together_ai/meta-models/Muse-Spark-Open-816B-A42B'), 'llama');
    assert.equal(resolveModelIconKey('watsonx/ibm/granite-3-8b-instruct'), 'ibm');
    assert.equal(resolveModelIconKey('ai21.jamba-1-5-large-v1:0'), 'ai21');
    assert.equal(resolveModelIconKey('vercel_ai_gateway/vercel/v0-1.5-md'), 'v0');
    assert.equal(resolveModelIconKey('nebius/NousResearch/Hermes-4-405B'), 'nousresearch');
    assert.equal(resolveModelIconKey('morph/morph-v3-fast'), 'morph');
    assert.equal(resolveModelIconKey('snowflake/reka-core'), 'reka');
    assert.equal(resolveModelIconKey('lambda_ai/lfm-40b'), 'liquid');
    assert.equal(resolveModelIconKey('computer-use-preview'), 'openai');
    assert.equal(resolveModelIconKey('davinci-002'), 'openai');
    assert.equal(resolveModelIconKey('fal_ai/google/nano-banana-latest'), 'google');
    assert.equal(resolveModelIconKey('text-unicorn@001'), 'google');
    assert.equal(resolveModelIconKey('cognition/swe-1.7-lightning'), 'cognition');
    assert.equal(resolveModelIconKey('empiriolabs/stepaudio-3-chat'), 'stepfun');
    assert.equal(resolveModelIconKey('empiriolabs/fugu-max'), 'empiriolabs');
    assert.equal(resolveModelIconKey('global.amazon.ergo-1.0'), 'bedrock');
    assert.equal(resolveModelIconKey('wandb/JetBrains/Mellum2-12B-A2.5B-Instruct'), 'jetbrains');
    assert.equal(resolveModelIconKey('baseten/reflection/Beam-1.0'), 'reflection');
    assert.equal(resolveModelIconKey('databricks/databricks-inkling'), 'databricks');
    assert.equal(resolveModelIconKey('replicate/snowflake/snowflake-arctic-instruct'), 'snowflake');
    assert.equal(resolveModelIconKey('anyscale/HuggingFaceH4/zephyr-7b-beta'), 'huggingface');
    assert.equal(resolveModelIconKey('novita/skywork/r1v4-lite'), 'skywork');
    assert.equal(resolveModelIconKey('internvl3-78b'), 'internlm');
    assert.equal(resolveModelIconKey('fireworks-ai-4.1b-to-16b'), 'fireworks');
    assert.equal(resolveModelIconKey('together-ai-4.1b-8b'), 'together');
    assert.equal(resolveModelIconKey('ollama/custom-local'), 'ollama');
    assert.equal(resolveModelIconKey('ollama/llama3.2'), 'llama');
    assert.equal(resolveModelIconKey('ollama/qwen2.5:14b'), 'qwen');
    // Unknown / Other / false-positive guards
    assert.equal(resolveModelIconKey('Other'), null);
    assert.equal(resolveModelIconKey('__other__'), null);
    assert.equal(resolveModelIconKey('my-private-internal-model'), null);
    assert.equal(resolveModelIconKey('supernova-v1'), null);
    assert.equal(resolveModelIconKey('hybrid-reasoner'), null);
    assert.equal(resolveModelIconKey('python-eval'), null);
    assert.equal(resolveModelIconKey('main-model'), null);
    assert.equal(resolveModelIconKey('dolphin-2.9'), null);
    assert.equal(resolveModelIconKey('mayacode-7b'), null);
    assert.equal(resolveModelIconKey(''), null);
    // Align modelFamily classification with ollama/codex/seed guards
    assert.equal(getModelFamily('ollama/custom-local', true).family, 'Other');
    assert.equal(getModelFamily('codex-mini-latest', true).family, 'OpenAI');
    assert.equal(getModelFamily('seed-1.6-thinking', true).family, 'Doubao');
    assert.equal(getModelFamily('qvq-max', true).family, 'Qwen');
  });

  it('resolves all built-in tools and common aliases', () => {
    for (const tool of TOOL_ICON_KEYS) {
      assert.equal(resolveToolIconKey(tool), tool);
    }
    assert.equal(resolveToolIconKey('ClaudeCode'), 'claude-code');
    assert.equal(resolveToolIconKey('github-copilot'), 'copilot');
    assert.equal(resolveToolIconKey('roocode'), 'roo-code');
    assert.equal(resolveToolIconKey('kiro-agent'), 'kiro');
    assert.equal(resolveToolIconKey('factory-droid'), 'droid');
    assert.equal(resolveToolIconKey('dimcode'), 'dim');
    assert.equal(resolveToolIconKey('oh-my-pi'), 'omp');
    assert.equal(resolveToolIconKey('slock'), 'raft');
    assert.equal(resolveToolIconKey('__other__'), null);
    assert.equal(resolveToolIconKey('unregistered-cli'), null);
    for (const protoKey of ['constructor', '__proto__', 'toString', 'valueOf', 'hasOwnProperty']) {
      assert.equal(resolveToolIconKey(protoKey), null);
    }
  });

  it('scopes SVG gradient and clipPath IDs safely per React useId instance', () => {
    const body = '<defs><linearGradient id="tp-g"><stop stop-color="#01c886"/></linearGradient></defs><path fill="url(#tp-g)" href="#tp-g" d="M0 0h1"/>';
    const scoped = scopeSvgIds(body, ':r12:');
    assert.ok(scoped.includes('id="tp-g-r12"'));
    assert.ok(scoped.includes('url(#tp-g-r12)'));
    assert.ok(scoped.includes('href="#tp-g-r12"'));
    assert.equal(scoped.includes('id="tp-g"'), false);
  });

  it('resolves notification channel and OS/distro platform icon keys (OS takes priority over docker)', () => {
    for (const channel of CHANNEL_ICON_KEYS) {
      assert.equal(resolveChannelIconKey(channel), channel);
    }
    assert.equal(resolveChannelIconKey('FEISHU'), 'feishu');
    assert.equal(resolveChannelIconKey('unknown-channel'), null);
    assert.equal(resolveChannelIconKey(''), null);

    // OS / distro takes precedence over deployMode=docker (docker renders as a corner badge)
    assert.equal(resolveOsPlatformIconKey('linux', 'docker'), 'linux');
    assert.equal(resolveOsPlatformIconKey('darwin', 'docker'), 'macos');
    assert.equal(resolveOsPlatformIconKey('linux', 'binary', 'ubuntu'), 'ubuntu');
    assert.equal(resolveOsPlatformIconKey('linux', 'binary', 'debian'), 'debian');
    assert.equal(resolveOsPlatformIconKey('linux', 'binary', 'arch'), 'arch');
    assert.equal(resolveOsPlatformIconKey('linux', 'binary', 'fedora'), 'fedora');
    assert.equal(resolveOsPlatformIconKey('linux', 'binary', 'alpine'), 'alpine');
    assert.equal(resolveOsPlatformIconKey('linux', 'binary', 'nixos'), 'nixos');
    assert.equal(resolveOsPlatformIconKey('linux', 'binary', 'opensuse-tumbleweed'), 'opensuse');
    assert.equal(resolveOsPlatformIconKey('linux', 'binary', 'rocky'), 'rocky');
    assert.equal(resolveOsPlatformIconKey('linux', 'binary', 'manjaro'), 'manjaro');
    assert.equal(resolveOsPlatformIconKey('linux', 'binary', 'unknown-custom-linux'), 'linux');
    assert.equal(resolveOsPlatformIconKey('darwin', 'binary'), 'macos');
    assert.equal(resolveOsPlatformIconKey('macOS'), 'macos');
    assert.equal(resolveOsPlatformIconKey('windows'), 'windows');
    assert.equal(resolveOsPlatformIconKey('linux'), 'linux');
    assert.equal(resolveOsPlatformIconKey('ubuntu'), 'ubuntu');
    assert.equal(resolveOsPlatformIconKey('freebsd'), 'linux');
    assert.equal(resolveOsPlatformIconKey('', 'docker'), 'docker');
    assert.equal(resolveOsPlatformIconKey(''), null);
    assert.equal(resolveOsPlatformIconKey(undefined, 'binary'), null);
  });

  it('guarantees every bundled SVG is valid, self-contained, and free of non-mask white boxes', () => {
    const brandEntries = [
      ...MODEL_ICON_KEYS.map((k) => [`model:${k}`, MODEL_ICON_SVGS[k]]),
      ...TOOL_ICON_KEYS.map((k) => [`tool:${k}`, TOOL_ICON_SVGS[k]]),
    ];
    const platformEntries = [
      ...CHANNEL_ICON_KEYS.map((k) => [`channel:${k}`, CHANNEL_ICON_SVGS[k]]),
      ...OS_PLATFORM_ICON_KEYS.map((k) => [`platform:${k}`, OS_PLATFORM_ICON_SVGS[k]]),
    ];
    for (const [label, def] of [...brandEntries, ...platformEntries]) {
      assert.ok(def && def.viewBox && def.body.length > 0, `missing SVG definition for ${label}`);
      const lower = def.body.toLowerCase();
      assert.equal(lower.includes('<script'), false, `unexpected script tag in ${label}`);
      assert.equal(lower.includes('data:image'), false, `embedded raster image in ${label}`);
      assert.equal(/\bon[a-z]+\s*=/.test(lower), false, `inline event handler in ${label}`);
      assert.equal(
        Boolean(def.fill && def.fill.includes('url(#')),
        false,
        `outer fill must not reference url(#...) before ID scoping in ${label}`
      );
      assert.ok(
        Boolean(def.fill) || /(?:fill|stroke)="/.test(def.body),
        `SVG has neither outer fill nor inner fill/stroke in ${label}`
      );
      const scoped = scopeSvgIds(def.body, ':r99:');
      const definedIds = new Set([...scoped.matchAll(/\bid="([^"]+)"/g)].map((m) => m[1]));
      for (const refMatch of scoped.matchAll(/url\(#([^)]+)\)/g)) {
        assert.ok(definedIds.has(refMatch[1]), `dangling url(#${refMatch[1]}) in ${label}`);
      }
      if (!lower.includes('<mask')) {
        assert.equal(
          /fill="(?:#fff|#ffffff|white)"/i.test(def.body),
          false,
          `non-mask white fill found in ${label}`
        );
      }
    }
    for (const [label, def] of platformEntries) {
      assert.equal(def.viewBox, '0 0 24 24', `expected 24x24 viewBox for ${label}`);
      assert.equal(def.body.toLowerCase().includes('<filter'), false, `unexpected filter in ${label}`);
    }

    assert.equal(resolveToolIconKey('deepseek-harness'), 'deepseek-harness');
    assert.equal(resolveToolIconKey('deepseek_harness'), 'deepseek-harness');
    assert.equal(TOOL_ICON_SVGS['deepseek-harness'].fill, 'currentColor');
    assert.notEqual(TOOL_ICON_SVGS['deepseek-harness'], MODEL_ICON_SVGS.deepseek);
  });
});

describe('PWA manifest and static assets', () => {
  const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
  const publicDir = path.join(webRoot, 'public');

  const readPngSize = (filePath) => {
    const buf = fs.readFileSync(filePath);
    assert.ok(buf.length >= 24, `PNG too small: ${filePath}`);
    assert.equal(buf.subarray(0, 8).toString('hex'), '89504e470d0a1a0a', `invalid PNG header: ${filePath}`);
    return `${buf.readUInt32BE(16)}x${buf.readUInt32BE(20)}`;
  };

  const readIcoSizes = (filePath) => {
    const buf = fs.readFileSync(filePath);
    assert.ok(buf.length >= 6, `ICO too small: ${filePath}`);
    assert.equal(buf.readUInt16LE(0), 0, `invalid ICO reserved field: ${filePath}`);
    assert.equal(buf.readUInt16LE(2), 1, `invalid ICO type field: ${filePath}`);
    const count = buf.readUInt16LE(4);
    assert.ok(count >= 1 && buf.length >= 6 + count * 16, `truncated ICO directory: ${filePath}`);
    const sizes = [];
    for (let i = 0; i < count; i += 1) {
      const offset = 6 + i * 16;
      const w = buf[offset] || 256;
      const h = buf[offset + 1] || 256;
      sizes.push(`${w}x${h}`);
    }
    return sizes;
  };

  it('keeps manifest.json, index.html links, and PNG/ICO icon dimensions consistent', () => {
    const html = fs.readFileSync(path.join(webRoot, 'index.html'), 'utf8');
    assert.ok(html.includes('viewport-fit=cover'), 'index.html should include viewport-fit=cover');
    assert.match(html, /<link rel="manifest" href="\/manifest\.json\?v=\d+" \/>/, 'index.html should link versioned manifest.json');
    assert.match(html, /<link rel="icon" href="\/favicon\.ico\?v=\d+" sizes="48x48" \/>/, 'index.html should link versioned favicon.ico');
    assert.match(html, /<link rel="icon" type="image\/svg\+xml" href="\/favicon\.svg\?v=\d+" \/>/, 'index.html should link versioned favicon.svg');
    assert.match(
      html,
      /<link rel="icon" type="image\/png" sizes="192x192" href="\/icon-192\.png\?v=\d+" \/>/,
      'index.html should link versioned 192x192 PNG icon'
    );
    assert.match(
      html,
      /<link rel="apple-touch-icon" sizes="180x180" href="\/apple-touch-icon\.png\?v=\d+" \/>/,
      'index.html should link versioned apple-touch-icon.png'
    );
    assert.equal(readPngSize(path.join(publicDir, 'apple-touch-icon.png')), '180x180');
    assert.deepEqual(readIcoSizes(path.join(publicDir, 'favicon.ico')), ['16x16', '32x32', '48x48']);

    const manifest = JSON.parse(fs.readFileSync(path.join(publicDir, 'manifest.json'), 'utf8'));
    assert.equal(manifest.name, 'TokenPulse');
    assert.equal(manifest.short_name, 'TokenPulse');
    assert.equal(manifest.start_url, '/');
    assert.equal(manifest.display, 'standalone');
    assert.ok(Array.isArray(manifest.icons) && manifest.icons.length >= 3);

    const purposes = new Set();
    for (const icon of manifest.icons) {
      assert.ok(icon.src.startsWith('/'), `icon src should be root-relative: ${icon.src}`);
      const [pathname, query = ''] = icon.src.split('?', 2);
      assert.match(query, /^v=\d+$/, `manifest icon should carry cache-busting version query: ${icon.src}`);
      const iconPath = path.join(publicDir, pathname.slice(1));
      assert.ok(fs.existsSync(iconPath), `missing icon asset: ${icon.src}`);
      if (icon.type === 'image/png') {
        assert.equal(readPngSize(iconPath), icon.sizes, `PNG dimension mismatch for ${icon.src}`);
      }
      if (icon.purpose) purposes.add(icon.purpose);
    }
    assert.ok(purposes.has('any'), 'manifest should declare at least one "any" icon');
    assert.ok(purposes.has('maskable'), 'manifest should declare at least one "maskable" icon');
  });
});

describe('motion helpers for smooth card expand/collapse', () => {
  it('scales duration smoothly by distance and runs collapse slightly brisker than expand', () => {
    const shortExpand = computeMotionDuration(40, 'expand');
    const medExpand = computeMotionDuration(220, 'expand');
    const tallExpand = computeMotionDuration(900, 'expand');
    assert.ok(shortExpand >= 200 && shortExpand < medExpand);
    assert.ok(medExpand < tallExpand && tallExpand <= 360);

    const medCollapse = computeMotionDuration(220, 'collapse');
    const tallCollapse = computeMotionDuration(900, 'collapse');
    assert.ok(medCollapse < medExpand);
    assert.ok(tallCollapse >= 175 && tallCollapse <= 310);

    const resizeDur = computeMotionDuration(180, 'resize');
    assert.ok(resizeDur >= 190 && resizeDur <= 320);

    assert.equal(computeMotionDuration(500, 'expand', 120), 120);
    assert.equal(computeMotionDuration(500, 'expand', -10), 0);
    assert.equal(computeMotionDuration(Number.NaN, 'expand'), 200);
  });

  it('evaluates easeOutDecel monotonically within [0, 1]', () => {
    assert.equal(easeOutDecel(-0.5), 0);
    assert.equal(easeOutDecel(0), 0);
    assert.equal(easeOutDecel(1), 1);
    assert.equal(easeOutDecel(2), 1);
    const q1 = easeOutDecel(0.25);
    const q2 = easeOutDecel(0.5);
    const q3 = easeOutDecel(0.75);
    assert.ok(q1 > 0.5 && q1 < q2 && q2 < q3 && q3 < 1);
  });

  it('parses translateY from computed 2d/3d matrix strings safely', () => {
    assert.equal(parseTranslateY('none'), 0);
    assert.equal(parseTranslateY(''), 0);
    assert.equal(parseTranslateY(null), 0);
    assert.equal(parseTranslateY('matrix(1, 0, 0, 1, 0, -4.5)'), -4.5);
    assert.equal(parseTranslateY('matrix3d(1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, -6, 0, 1)'), -6);
    assert.equal(parseTranslateY('invalid'), 0);
  });

  it('computes anchor scrollY to pin the collapse button under the pointer without overshooting page top', () => {
    assert.equal(computeAnchorScrollY(0, 480, 520), null);
    assert.equal(computeAnchorScrollY(500, 520, 520), null);
    assert.equal(computeAnchorScrollY(500, 540, 520), null);
    assert.equal(computeAnchorScrollY(500, 480, 520), 460);
    assert.equal(computeAnchorScrollY(20, 470, 520), 0);
    // Respects minScrollY floor so visible cards do not ratchet downward
    assert.equal(computeAnchorScrollY(500, 400, 520, 0.25, 450), 450);
    assert.equal(computeAnchorScrollY(450, 400, 520, 0.25, 450), null);
  });

  it('evaluates exact cubic-bezier curves and linear interpolation accurately', () => {
    assert.equal(evalCubicBezier(0, 0.22, 1, 0.36, 1), 0);
    assert.equal(evalCubicBezier(1, 0.22, 1, 0.36, 1), 1);
    // Linear bezier (0, 0, 1, 1) must match identity
    assert.ok(Math.abs(evalCubicBezier(0.35, 0, 0, 1, 1) - 0.35) < 1e-5);
    assert.ok(Math.abs(evalCubicBezier(0.8, 0, 0, 1, 1) - 0.8) < 1e-5);
    assert.equal(lerp(100, 250, 0), 100);
    assert.equal(lerp(100, 250, 0.5), 175);
    assert.equal(lerp(100, 250, 1), 250);
  });

  it('clamps clipped collapsible heights to visible slice plus scrollTop without blank stalls', () => {
    assert.equal(computeClippedCollapsibleHeight(700, 80, 0), 80);
    assert.equal(computeClippedCollapsibleHeight(700, 80, 120), 200);
    assert.equal(computeClippedCollapsibleHeight(150, 200, 0), 150);
    assert.equal(computeClippedCollapsibleHeight(700, 0, 0), 700);
    assert.equal(computeClippedCollapsibleHeight(Number.NaN, 80, 0), 0);
  });

  it('coordinates overlapping layout transitions idempotently and notifies once when settled', () => {
    let notified = 0;
    const unsubscribe = subscribeLayoutTransitionEnd(() => {
      notified += 1;
    });
    try {
      assert.equal(isLayoutTransitioning(), false);
      const end1 = beginLayoutTransition();
      const end2 = beginLayoutTransition();
      assert.equal(isLayoutTransitioning(), true);

      end1();
      // Repeated release on the same handle must be a no-op
      end1();
      assert.equal(isLayoutTransitioning(), true);
      assert.equal(notified, 0);

      end2();
      assert.equal(isLayoutTransitioning(), false);
      assert.equal(notified, 1);
    } finally {
      unsubscribe();
    }
  });
});

describe('docker hub url resolution', () => {
  it('detects loopback hostnames including the full 127/8 range', () => {
    for (const host of ['localhost', 'LOCALHOST', 'localhost.', '[::1]', '::1', 'foo.localhost', '127.0.0.1', '127.0.0.2', '127.255.255.254']) {
      assert.equal(isLoopbackHostname(host), true, host);
    }
    for (const host of ['127.999.0.1', '127.evil.example', 'localhost.localdomain', '10.0.0.1', 'example.com', '']) {
      assert.equal(isLoopbackHostname(host), false, host);
    }
  });

  it('rewrites loopback origins for Docker host gateway and preserves remote origins', () => {
    assert.deepEqual(resolveDockerHubUrl('http://localhost:8090'), {
      url: 'http://host.docker.internal:8090',
      usesHostGateway: true,
    });
    assert.deepEqual(resolveDockerHubUrl('https://127.0.0.2:9443/some/path'), {
      url: 'https://host.docker.internal:9443',
      usesHostGateway: true,
    });
    assert.deepEqual(resolveDockerHubUrl('http://[::1]:8090'), {
      url: 'http://host.docker.internal:8090',
      usesHostGateway: true,
    });
    assert.deepEqual(resolveDockerHubUrl('https://hub.example.com:8443'), {
      url: 'https://hub.example.com:8443',
      usesHostGateway: false,
    });
  });

  it('leaves malformed origins untouched', () => {
    assert.deepEqual(resolveDockerHubUrl('not a url'), {
      url: 'not a url',
      usesHostGateway: false,
    });
  });
});

describe('web audit regression guards', () => {
  const srcDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', 'src');
  const readSrc = (relPath) => fs.readFileSync(path.join(srcDir, relPath), 'utf8');

  it('calls selectedOwners useMemo before conditional return in TeamBreakdown', () => {
    const src = readSrc('components/dashboard/TeamBreakdown.tsx');
    const memoIdx = src.indexOf('const selectedOwners = React.useMemo(');
    const guardIdx = src.indexOf('if (owners.length <= 1 && !selectedOwner)');
    assert.ok(memoIdx > 0 && guardIdx > 0);
    assert.ok(memoIdx < guardIdx, 'selectedOwners hook must run before early return');
  });

  it('keeps UpdatesPage polling and reconnect effects stable across re-renders and locale switches', () => {
    const dash = readSrc('components/dashboard/Dashboard.tsx');
    assert.match(dash, /loadAnalytics\(\{\s*silent:\s*true\s*\}\)/);
    assert.doesNotMatch(dash, /onRefreshAnalytics=\{\(\)\s*=>\s*loadAnalytics\(\)\}/);

    const modal = readSrc('components/updates/UpdatesModal.tsx');
    assert.match(modal, /const tRef = React\.useRef\(t\);/);
    assert.match(modal, /const onUpdatesChangeRef = React\.useRef\(onUpdatesChange\);/);
    assert.match(modal, /const onRefreshAnalyticsRef = React\.useRef\(onRefreshAnalytics\);/);
    assert.match(modal, /\}, \[\]\);/);
    assert.match(modal, /\}, \[hasActiveUpdate, reconnecting\]\);/);
  });

  it('guards localStorage access via safeStorage and routes exports through request()', () => {
    const auth = readSrc('contexts/AuthContext.tsx');
    assert.doesNotMatch(auth, /\blocalStorage\./);
    assert.match(auth, /\bsafeStorage\./);

    const api = readSrc('lib/api.ts');
    assert.match(api, /export const safeStorage = \{/);
    const exportStart = api.indexOf('export async function downloadAnalyticsExport(');
    const exportEnd = api.indexOf('export async function fetchDevices(');
    const exportFn = api.slice(exportStart, exportEnd);
    assert.match(exportFn, /await request<Blob>\(/);
    assert.match(exportFn, /timeoutMs:\s*60000/);
    assert.match(exportFn, /window\.setTimeout\(\(\)\s*=>\s*URL\.revokeObjectURL\(url\),\s*1000\)/);
  });

  it('reuses parseNonNegative for custom model pricing and streaks in ActivityHeatmap', () => {
    const pricing = readSrc('components/pricing/PricingModal.tsx');
    const addStart = pricing.indexOf('async function handleAddCustomModel(');
    const addEnd = pricing.indexOf('async function handleSync(');
    const addFn = pricing.slice(addStart, addEnd);
    assert.match(addFn, /parseNonNegative\(newInPerM\)/);
    assert.match(addFn, /parseNonNegative\(newOutPerM\)/);

    const heatmap = readSrc('components/dashboard/ActivityHeatmap.tsx');
    assert.match(heatmap, /active:\s*streaks\.activeDays/);
    assert.match(heatmap, /streak:\s*streaks\.currentStreak/);
    assert.doesNotMatch(heatmap, /let currentStreak = 0;/);
  });

  it('keeps demo API contracts aligned with Hub behavior', () => {
    const mockApi = readSrc('demo/mockApi.ts');
    const mockManage = readSrc('demo/mockManage.ts');
    assert.doesNotMatch(mockApi, /'ecb'/);
    assert.doesNotMatch(mockManage, /'ecb'/);
    assert.doesNotMatch(mockManage, /status:\s*'queued'/);
    assert.match(mockManage, /status:\s*'pending'/);
    assert.match(mockManage, /deploy_mode:\s*isAuthed \? 'docker' : ''/);
    assert.match(mockManage, /webhook_enabled:\s*isAuthed/);
    assert.match(mockManage, /dev\.online = !body\.disabled/);
  });

  it('handles Escape and aria-label in MobileBottomNav and timer cleanup + tmpfs in AddDeviceModal', () => {
    const nav = readSrc('components/dashboard/MobileBottomNav.tsx');
    assert.match(nav, /e\.key === 'Escape'/);
    assert.match(nav, /aria-label=\{t\('nav\.more'\)\}/);

    const addDev = readSrc('components/devices/AddDeviceModal.tsx');
    assert.match(addDev, /copyTimerRef/);
    assert.match(addDev, /window\.clearTimeout\(copyTimerRef\.current\)/);
    const tmpfsMatches = addDev.match(/tmpfs:\n\s+- \/tmp/g) ?? [];
    assert.equal(tmpfsMatches.length, 2, 'both Docker Compose templates should mount /tmp tmpfs');
  });
});

describe('core utility boundary regressions', () => {
  it('counts distinct valid active days across leap day without scanning empty days', () => {
    const rows = [
      { date: '2024-03-01', total_tokens: Infinity },
      { date: '2024-02-30', total_tokens: 1 },
      { date: '2024-02-29T12:00:00Z', total_tokens: 2 },
      { date: '2024-02-28', total_tokens: 1 },
      { date: '2024-02-29', total_tokens: 1 },
      { date: '2024-02-27', total_tokens: -1 },
      { date: '2024-02-26', total_tokens: NaN },
    ];
    assert.deepEqual(computeHeatmapStreaks(rows, '2024-03-01', Number.MAX_SAFE_INTEGER), {
      activeDays: 2, totalDays: Number.MAX_SAFE_INTEGER, currentStreak: 2, longestStreak: 2,
    });
    assert.equal(computeHeatmapStreaks(rows, '2024-02-30', 3).activeDays, 0);
    for (const days of [NaN, Infinity, -1, 0, 1.5]) {
      assert.equal(computeHeatmapStreaks(rows, '2024-03-01', days).totalDays, 0);
    }
  });

  it('keeps period progress independent of invalid or overflowing usage', () => {
    const start = '2025-01-01T00:00:00Z';
    const end = '2025-01-11T00:00:00Z';
    const mid = Date.parse('2025-01-06T00:00:00Z');
    for (const used of [NaN, Infinity, -1, 0, Number.MAX_VALUE]) {
      assert.deepEqual(computeBudgetProjection(used, start, end, mid), {
        remainingDays: 5, projectedUsed: null, progressRatio: 0.5,
      });
    }
    const empty = { remainingDays: 0, projectedUsed: null, progressRatio: 0 };
    assert.deepEqual(computeBudgetProjection(10, start, start, mid), empty);
    assert.deepEqual(computeBudgetProjection(10, start, end, NaN), empty);
    assert.deepEqual(computeBudgetProjection(10, start, end, Date.parse(start) - 1), {
      remainingDays: 10, projectedUsed: null, progressRatio: 0,
    });
  });

  it('uses finite display fallbacks and preserves signed changes', () => {
    for (const value of [NaN, Infinity, -Infinity]) {
      assert.equal(formatTokens(value), '0');
      assert.equal(formatUSD(value), '$0.00');
      assert.equal(formatPercent(value), '0.0%');
    }
    assert.equal(formatPercent(Number.MAX_VALUE), '0.0%');
    assert.equal(formatTokens(-1500), '-1.5K');
    assert.equal(formatTokens(-0.4), '0');
    assert.equal(formatUSD(-0.0001), '-$0.0001');
    assert.equal(formatUSD(-0.00001), '$0.00');
    assert.equal(formatPercent(1.25), '125.0%');
    assert.equal(formatRelativeTime('invalid', 'en'), 'Unknown');
    assert.equal(formatRelativeTime('2200-01-01T00:00:00Z', 'zh'), '0秒前');
  });

  it('ignores inherited card settings and unlisted badge attributes', () => {
    const page = Object.assign(Object.create({ overview: true, badge_metrics: ['active'] }), {
      enabled: true, username: 'abc', badge: true,
    });
    for (const theme of ['auto', 'light']) {
      const { link, cards } = profileShareLinks('https://example.com', page, {
        locale: 'en', theme, skin: 'constructor', metric: 'x"><b>',
      });
      assert.doesNotMatch(link, /skin=/);
      assert.deepEqual(cards.map((card) => card.kind), ['badge']);
      assert.match(cards[0].html, /alt="TokenPulse badge"/);
      assert.doesNotMatch(cards[0].html, /<b>|metric=/);
      assert.doesNotMatch(cards[0].markdown, /<b>|metric=/);
    }
  });

  it('rejects non-string profile usernames before building share links', () => {
    const base = { enabled: true, username: 'abc', badge: true };
    for (const username of [null, undefined, 123, '', 'ab', 'Aabc', 'abc/path', 'a'.repeat(33)]) {
      assert.equal(profileShareLinks('https://example.com', { ...base, username }, {
        locale: 'en', theme: 'light',
      }), null);
    }
  });

  it('strips bidi controls while keeping metacharacters literal in quoted arguments', () => {
    const input = "\u061cA\u200e\u200f`$HOME'\"\r\nB\u0000";
    assert.equal(quoteBashSingle(input), "'A`$HOME'\\''\" B'");
    assert.equal(quotePowerShellSingle(input), "'A`$HOME''\" B'");
    assert.equal(escapeYamlDoubleQuoted(input), "A`$$HOME'\\\"\\r\\nB");
  });

  it('rejects a non-leap February 29 and counts only today in a one-day window', () => {
    const rows = [
      { date: '2026-02-28', total_tokens: 1 },
      { date: '2026-02-29', total_tokens: 1 },
      { date: '2026-03-01', total_tokens: 1 },
    ];
    assert.deepEqual(computeHeatmapStreaks(rows, '2026-02-29', 1), {
      activeDays: 0, totalDays: 1, currentStreak: 0, longestStreak: 0,
    });
    assert.deepEqual(computeHeatmapStreaks(rows, '2026-03-01', 1), {
      activeDays: 1, totalDays: 1, currentStreak: 1, longestStreak: 1,
    });
  });
});

describe('demo cards and management requests', async () => {
  // Load the actual demo modules with their TypeScript imports and @ alias.
  async function loadDemo(name) {
    const src = fileURLToPath(new URL('../src', import.meta.url));
    const { module } = await runnerImport(path.join(src, 'demo', name), {
      configFile: false,
      envDir: false,
      resolve: { alias: { '@': src } },
    });
    return module;
  }

  const { cacheHit } = await loadDemo('profileCardBuilder.ts');
  const { handleManageRequest } = await loadDemo('mockManage.ts');
  const { handleAnalyticsRequest } = await loadDemo('mockAnalytics.ts');
  const { createDemoState, PROJECTS } = await loadDemo('mockSeed.ts');

  function freezeClock(t, now = '2024-03-11T09:37:00Z') {
    t.mock.timers.enable({ apis: ['Date'], now: Date.parse(now) });
  }

  const sum = (rows, field) => rows.reduce((total, row) => total + row[field], 0);
  function assertCost(actual, expected) {
    assert.ok(Math.abs(actual - expected) < 1e-9, `expected ${expected}, got ${actual}`);
  }

  function entry(model, inT, tool = 'cli', { outT = 0, crT = 0, cwT = 0, rec = 1 } = {}) {
    return { device: 'd1', tool, model, inT, outT, crT, cwT, rec, totT: inT + outT + crT + cwT };
  }

  async function analytics(days, params = {}, prices = [], start = '2024-01-31') {
    const dayRecords = days.map((entries, i) => {
      const date = new Date(Date.parse(start) + i * 86400000);
      return { date, dateKey: date.toISOString().slice(0, 10), isoWeekday: (date.getUTCDay() + 6) % 7, entries };
    });
    const state = {
      dayRecords, todayStart: dayRecords.at(-1).date, demoUser: { id: 'one' },
      devices: [...new Set(['d1', ...days.flat().map((row) => row.device)])].map((id) => ({
        id, online: true, tools: ['cli'], tags: [], lastSeenMinAgo: 0,
      })),
      pricingState: new Map(prices.map(([model, input]) =>
        [model, { input, output: 2, cacheRead: 0.5, cacheWrite: 1 }])),
    };
    return queryAnalytics(state, params);
  }

  async function queryAnalytics(state, params) {
    const query = new URLSearchParams({ range: 'all', tz: 'UTC', ...params });
    const response = handleAnalyticsRequest(state, '/api/tokenpulse/analytics', query, true);
    assert.equal(response.status, 200);
    return response.json();
  }

  function groupState(names, teamGroup) {
    const date = new Date('2024-01-31');
    const devices = names.map((group_name, i) => ({
      id: 'dev' + i, group_name, online: true, tools: ['cli'], tags: [], lastSeenMinAgo: 0,
    }));
    const entries = devices.map(({ id }, i) => ({ ...entry('fixture', 1 << i), device: id }));
    return {
      devices, demoUser: { id: 'one', team_group: teamGroup }, todayStart: date, pricingState: new Map(),
      dayRecords: [{ date, dateKey: '2024-01-31', isoWeekday: 2, entries }],
    };
  }

  it('filters comma groups consistently in demo analytics and exports without exposing team groups to guests', async () => {
    const state = groupState(['A,B', 'A', 'B'], 'Team,Only');
    for (const [query, authed, tokens, count] of [
      ['group=&group=A%2CB', true, 1, 1], ['group=A%2CB', true, 6, 2],
      ['group=&group=A&group=A%2CB&group=B', true, 7, 3], ['group=&group=a%2Cb', false, 1, 1],
      ['group=&group=Team%2COnly', false, 0, 0], ['group=&group=Team%2COnly', true, 7, 3],
    ]) {
      for (const suffix of ['', '/export']) {
        const params = new URLSearchParams('range=all&tz=UTC&format=json&' + query);
        const response = handleAnalyticsRequest(state, '/api/tokenpulse/analytics' + suffix, params, authed);
        const data = await response.json();
        assert.equal(data.kpi.total_tokens, tokens, query);
        assert.equal(data.by_device.length, count, query);
        assert.equal(data.filters.devices.length, 3);
        assert.equal(data.filters.groups.includes('Team,Only'), authed);
        if (!authed) assert.ok(!JSON.stringify(data).includes('Team,Only'));
      }
    }
    for (const bad of ['group=&group=A&group=', 'group=' + Array.from({ length: 17 }, (_, i) => 'g' + i).join(',')]) {
      const invalid = new URLSearchParams(bad);
      assert.equal(handleAnalyticsRequest(state, '/api/tokenpulse/analytics', invalid, true).status, 400);
    }
  });

  async function filteredGroups(state, names, authed = true, target = 'api') {
    const query = setDimensionValues({ range: 'all', tz: 'UTC' }, 'group', names);
    const params = buildAnalyticsParams(query, target);
    if (target === 'export') params.set('format', 'json');
    const path = '/api/tokenpulse/analytics' + (target === 'export' ? '/export' : '');
    const response = handleAnalyticsRequest(state, path, params, authed);
    assert.equal(response.status, 200);
    return response.json();
  }

  it('intersects group, device IDs and mixed-case tags while keeping all device options', async () => {
    const state = groupState(['A', 'A', 'A', 'B'], 'Team');
    state.devices[0].name = 'dev1';
    state.devices[3].online = false;
    state.devices.forEach((d, i) => { d.tags = [i === 2 ? 'other' : 'work']; });
    for (const [group, ids, tokens] of [['A', ['dev1'], 2], ['Team', ['dev1', 'dev3'], 10]]) {
      const data = await queryAnalytics(state, { group, device: 'dev1,dev2,dev3', tag: 'WoRk' });
      assert.deepEqual(data.by_device.map((d) => d.device_id), ids);
      assert.equal(data.kpi.total_tokens, tokens);
      assert.equal(data.kpi.active_devices, 1);
      assert.equal(data.by_owner[0].device_count, ids.length);
      assert.equal(data.by_owner[0].online_devices, 1);
      assert.deepEqual(data.filters.devices.map((d) => d.device_id), ['dev0', 'dev1', 'dev2', 'dev3']);
    }
  });

  it('omits demo owners when a device filter or visible group matches nothing', async () => {
    const state = groupState(['A'], 'Team');
    for (const target of ['api', 'export']) {
      for (const [name, authed] of [['Missing', true], ['Team', false]]) {
        const data = await filteredGroups(state, [name], authed, target);
        assert.ok(!Object.hasOwn(data, 'by_owner'));
        assert.equal(data.kpi.active_devices, 0);
        assert.deepEqual(data.by_device, []);
        assert.equal(data.filters.devices.length, 1);
      }
    }
    for (const params of [{ device: 'missing' }, { group: 'Team', tag: 'missing' }]) {
      assert.ok(!Object.hasOwn(await queryAnalytics(state, params), 'by_owner'));
    }
    const emptyTeam = await filteredGroups(groupState([], 'Team'), ['team']);
    assert.equal(emptyTeam.by_owner[0].device_count, 0);
  });

  it('matches whole demo tags using Unicode simple folding, literal punctuation and Go whitespace', async () => {
    const tags = ['\u0085ΟΣ.*\u2003', 'οσZZ', 'ſ', 'ß', '\uFEFFS'];
    const state = groupState(tags.map(() => 'A'));
    state.devices.forEach((d, i) => { d.tags = [tags[i]]; });
    for (const [tag, tokens, count] of [
      ['ος.*', 1, 1], ['\u0085S,ẞ', 12, 2], ['SS', 0, 0], ['\uFEFFs', 16, 1],
    ]) {
      const data = await queryAnalytics(state, { tag });
      assert.equal(data.kpi.total_tokens, tokens, tag);
      assert.equal(data.by_device.length, count, tag);
      assert.equal(data.kpi.active_devices, count, tag);
    }
  });

  it('matches whole device groups with Unicode simple folding and literal punctuation', async () => {
    const symbols = 'A.*+?^${}()|[]\\,T';
    const state = groupState(['ΟΣ,Α', 'οσ,α', 'ſ,T', 'ß,T', 'İ,T', symbols, 'A.*,T', 'AX,T', 'prefixA.*,T']);
    for (const [names, tokens] of [
      [['ΟΣ,Α'], 3], [['οσ,α'], 3], [['ος,α'], 3], [['S,T', 'ẞ,T'], 12],
      [['SS,T'], 0], [['i\u0307,T'], 0], [[symbols], 32], [['a.*,t'], 64], [['AX'], 0],
    ]) {
      const data = await filteredGroups(state, names);
      assert.equal(data.kpi.total_tokens, tokens, JSON.stringify(names));
    }
  });

  it('trims Go whitespace but keeps BOM distinct in demo group options and exports', async () => {
    const state = groupState(['\uFEFFQ,T', 'Q,T', '\u0085R,T\u2003']);
    for (const [name, tokens] of [['\uFEFFQ,T', 1], ['Q,T', 2], ['R,T', 4]]) {
      const data = await filteredGroups(state, [name], false, 'export');
      assert.equal(data.kpi.total_tokens, tokens, name);
      assert.deepEqual(data.filters.groups.toSorted(), ['Q,T', 'R,T', '\uFEFFQ,T']);
    }
  });

  it('folds visible team groups like device groups without expanding guest visibility', async () => {
    const team = '\uFEFFΟΣ,Team';
    const state = groupState(['A,B', 'C,D'], '\u0085' + team + '\u2003');
    for (const target of ['api', 'export']) {
      const member = await filteredGroups(state, ['\uFEFFοσ,team'], true, target);
      assert.equal(member.kpi.total_tokens, 3);
      assert.ok(member.filters.groups.includes(team));
      assert.equal((await filteredGroups(state, ['οσ,team'], true, target)).kpi.total_tokens, 0);
      const guest = await filteredGroups(state, ['\uFEFFοσ,team', 'a,b'], false, target);
      assert.equal(guest.kpi.total_tokens, 1);
      assert.ok(!JSON.stringify(guest).includes('ΟΣ,Team'));
    }
  });

  it('filters and merges display aliases while preferring each raw model price', async () => {
    const raw = 'route/us.openai.gpt-5-20260101-high';
    const days = [[
      entry(raw, 1_000_000, ' cli '), entry('gpt-5:latest', 2_000_000),
      entry('unrelated', 7), entry('gpt-5', 11, 'excluded'),
    ]];
    const prices = [[raw, 5], ['gpt-5', 2]];
    const result = await analytics(days, { model: 'gpt-5', tool: 'cli' }, prices);
    const historical = await analytics(days, { model: raw, tool: 'cli' }, prices);
    assert.deepEqual(historical.by_tool_model, result.by_tool_model);
    assert.deepEqual(result.by_model.map((row) => row.key), ['gpt-5']);
    assert.deepEqual(result.by_tool.map((row) => row.key), ['cli']);
    assert.deepEqual(result.by_tool_model.map((row) => [row.tool, row.model]), [['cli', 'gpt-5']]);
    for (const row of [result.by_model[0], result.by_tool[0], result.by_tool_model[0], result.heatmap[0]]) {
      assert.equal(row.total_tokens, 3_000_000);
      assert.equal(row.cost_usd, 9);
    }
    assert.equal(result.kpi.total_cost_usd, 9);
    assert.equal(result.pricing_coverage.coverage_rate, 1);
    assert.deepEqual(result.model_timeseries.map((s) => s.key), ['gpt-5']);
  });

  it('sorts tied breakdowns and retains every trend tail at seven and eight dimensions', async () => {
    for (const count of [7, 8]) {
      const keys = ['z', 'a', 'b', 'c', 'd', 'e', 'f', 'g'].slice(0, count);
      const rows = keys.map((key, i) => entry(key, i === 0 ? 9 : i < 6 ? 3 : 1, key));
      const data = await analytics([rows.reverse()]);
      assert.deepEqual(data.by_model.map((row) => row.key), keys);
      assert.deepEqual(data.by_tool.map((row) => row.key), keys);
      assert.deepEqual(data.by_tool_model.map((row) => [row.tool, row.model]), keys.map((key) => [key, key]));
      assert.deepEqual(data.pricing_coverage.unpriced_models.map((row) => row.model), keys);
      for (const series of [data.model_timeseries, data.tool_timeseries]) {
        assert.deepEqual(series.map((s) => s.key), count === 7 ? keys : [...keys.slice(0, 6), '__other__']);
        assert.equal(series.at(-1).points[0].total_tokens, count - 6);
        assert.equal(series.at(-1).points[0].cost_unavailable, true);
        assert.equal(series.reduce((sum, s) => sum + s.points[0].total_tokens, 0), data.kpi.total_tokens);
      }
    }
  });

  it('conserves each trend bucket when different tools and models contribute to the folded tail', async (t) => {
    freezeClock(t);
    const keys = ['a', 'b', 'c', 'd', 'e', 'f', 'g', 'h'];
    const days = ['g', 'h'].map((tail, i) => [
      ...keys.slice(0, 6).map((key) => entry(key, 10, key)), entry(tail, i + 1, tail),
    ]);
    const data = await analytics(days, {}, keys.map((key, i) => [key, i + 1]));
    assert.deepEqual(data.timeseries.map((bucket) => bucket.total_tokens), [61, 62]);
    for (const series of [data.tool_timeseries, data.model_timeseries]) {
      assert.deepEqual(series.map((row) => row.key), [...keys.slice(0, 6), '__other__']);
      assert.deepEqual(series.at(-1).points.map((row) => row.total_tokens), [1, 2]);
      for (const [i, bucket] of data.timeseries.entries()) {
        const points = series.map((row) => row.points[i]);
        assert.ok(points.every((point) => point.timestamp === bucket.timestamp));
        assert.equal(sum(points, 'total_tokens'), bucket.total_tokens);
        assertCost(sum(points, 'cost_usd'), bucket.cost_usd);
      }
    }
  });

  it('weights pricing coverage by tokens when priced and missing models have equal record counts', async () => {
    const days = [[entry('gpt-5', 3_000_000), entry('gpt-5-low', 1_000_000)]];
    const { kpi, pricing_coverage } = await analytics(days, {}, [['gpt-5-low', 3]]);
    assert.equal(kpi.record_count, 2);
    assert.equal(kpi.total_tokens, 4_000_000);
    assert.equal(pricing_coverage.estimated_tokens, 1_000_000);
    assert.equal(pricing_coverage.unpriced_tokens, 3_000_000);
    assert.equal(pricing_coverage.coverage_rate, 0.25);
  });

  it('separates partial, unavailable and empty pricing coverage across demo rollups', async () => {
    const days = [[entry('gpt-5', 1_000_000), entry('gpt-5-low', 1_000_000)]];
    for (const price of [3, 0]) {
      const data = await analytics(days, {}, [['gpt-5-low', price]]);
      assert.equal(data.pricing_coverage.coverage_rate, 0.5);
      assert.equal(data.kpi.total_cost_usd, price);
      for (const row of [data.kpi, data.by_device[0], data.by_tool[0], data.by_model[0], data.by_tool_model[0]]) {
        assert.equal(row.partial_cost, price > 0);
        assert.equal(row.cost_unavailable, price === 0);
      }
      assert.equal(data.model_timeseries[0].points[0].cost_unavailable, price === 0);
    }
    const empty = await analytics(days, { model: 'absent' });
    assert.equal(empty.pricing_coverage.coverage_rate, null);
    assert.equal(empty.kpi.cost_unavailable, false);
    assert.equal(empty.kpi.partial_cost, false);
  });

  it('conserves all token components, records and costs across a two-day hourly window', async () => {
    const days = [
      [entry('m', 1000)],
      [entry('m', 13, 'cli', { outT: 7, crT: 19, cwT: 3, rec: 5 })],
      [entry('m', 11, 'cli', { outT: 2, crT: 1, cwT: 1, rec: 2 })],
      [entry('m', 2000)],
    ];
    const data = await analytics(days, { range: 'custom', from: '2024-02-01', to: '2024-02-02' }, [['m', 3]]);
    assert.equal(data.period.bucket, 'hour');
    assert.equal(data.timeseries.length, 24);
    for (const [field, expected] of Object.entries({
      input_tokens: 24, output_tokens: 9, cache_read_tokens: 20, cache_write_tokens: 4, total_tokens: 57,
    })) {
      assert.equal(sum(data.timeseries, field), expected, field);
      assert.equal(data.kpi[field], expected, field);
      assert.ok(data.timeseries.every((point) => Number.isInteger(point[field]) && point[field] >= 0));
    }
    for (const point of data.timeseries) {
      assert.equal(point.total_tokens,
        point.input_tokens + point.output_tokens + point.cache_read_tokens + point.cache_write_tokens);
    }
    for (const rows of [data.timeseries, data.activity_rhythm, data.model_timeseries[0].points, data.tool_timeseries[0].points]) {
      assert.equal(sum(rows, 'total_tokens'), 57);
      assert.ok(Math.abs(sum(rows, 'cost_usd') - 104 / 1e6) < 1e-12);
    }
    assert.equal(sum(data.activity_rhythm, 'record_count'), 7);
    assert.equal(data.kpi.record_count, 7);
  });

  it('keeps integer project shares per entry when drilling into large and single-token rows', async (t) => {
    freezeClock(t);
    const project = PROJECTS[0].hash;
    for (const [amounts, expected] of [[[100], 52], [[1], 1], [[1, 1], 2]]) {
      const days = [amounts.map((n) => entry('m', n, 'codex'))];
      const all = await analytics(days);
      const selected = await analytics(days, { project });
      assert.equal(all.by_project.find((row) => row.key === project).total_tokens, expected);
      assert.equal(selected.kpi.total_tokens, expected);
      assert.equal(selected.by_project[0].total_tokens, expected);
      assert.equal(selected.timeseries[0].total_tokens, expected);
    }
  });

  it('conserves project subset tokens, costs and records without scaling twice', async (t) => {
    freezeClock(t);
    const days = [[entry('m', 101, 'cli', { outT: 43, crT: 19, cwT: 7, rec: 23 }), entry('m', 57, 'codex', { rec: 9 })]];
    const prices = [['m', 4]];
    const all = await analytics(days, {}, prices);
    const rows = all.by_project.slice(0, 2);
    assert.equal(rows.length, 2);
    assert.equal(all.kpi.total_tokens, 227);
    assert.equal(all.kpi.record_count, 32);
    assertCost(all.kpi.total_cost_usd, (158 * 4 + 43 * 2 + 19 * 0.5 + 7) / 1e6);
    const subset = await analytics(days, { project: rows.map((row) => row.key).join(',') }, prices);
    assert.deepEqual(subset.by_project, rows);
    for (const [data, parts] of [[all, all.by_project], [subset, rows]]) {
      for (const key of ['input_tokens', 'output_tokens', 'cache_read_tokens', 'cache_write_tokens', 'total_tokens', 'record_count']) {
        assert.equal(data.kpi[key], sum(parts, key), key);
      }
      assertCost(data.kpi.total_cost_usd, sum(parts, 'cost_usd'));
      assert.equal(sum(data.by_session, 'record_count'), data.kpi.record_count);
    }
  });

  it('never assigns rounding remainders to absent cache components at a 34 percent share', async (t) => {
    freezeClock(t);
    const days = [[entry('m', 1, 'cli', { outT: 1 })]];
    const all = await analytics(days, {}, [['m', 4]]);
    const selected = await analytics(days, { project: PROJECTS[0].hash, range: 'today' }, [['m', 4]]);
    assert.equal(selected.kpi.total_tokens, 1);
    assert.equal(selected.kpi.cache_savings_usd, 0);
    const fields = ['input_tokens', 'output_tokens', 'cache_read_tokens', 'cache_write_tokens'];
    assert.deepEqual(fields.map((field) => sum(all.by_project, field)), [1, 1, 0, 0]);
    for (const row of [...all.by_project, selected.kpi, ...selected.timeseries]) {
      assert.ok(fields.every((field) => row[field] === 0 || row[field] === 1));
      assert.equal(row.cache_read_tokens, 0);
      assert.equal(row.cache_write_tokens, 0);
      assert.equal(row.input_tokens + row.output_tokens, row.total_tokens);
    }
  });

  it('allocates records only to nonempty projects, days, activity slots and sessions', async (t) => {
    freezeClock(t);
    const project = PROJECTS[0].hash;
    for (const [tokens, params, expected] of [[0, {}, 0], [1, { project }, 0], [100, { project }, 34]]) {
      const data = await analytics([[entry('m', tokens)]], params);
      assert.equal(data.kpi.total_tokens, expected);
      assert.equal(data.kpi.record_count, 0);
      assert.equal(data.heatmap.length, 1);
      assert.equal(data.heatmap[0].total_tokens, expected);
      assert.equal(sum(data.activity_rhythm, 'total_tokens'), expected);
      assert.equal(sum(data.heatmap, 'record_count'), 0);
      assert.equal(sum(data.activity_rhythm, 'record_count'), 0);
      assert.deepEqual(data.by_session, []);
    }
    const one = await analytics([[entry('m', 1), entry('other', 800, 'cli', { rec: 20 })]], { model: 'm', range: 'today' });
    assert.equal(one.kpi.record_count, 1);
    for (const rows of [one.by_project, one.heatmap, one.activity_rhythm, one.by_session]) {
      assert.equal(sum(rows, 'record_count'), 1);
      assert.ok(rows.every((row) => row.record_count === 0 || row.total_tokens > 0));
    }
    assert.equal(one.by_session.length, 1);
    assert.equal(one.by_session[0].record_count, 1);
  });

  async function checkProjectActivity(query) {
    const all = await query({});
    assert.equal(all.period.bucket, 'day');
    assert.equal(all.activity_rhythm.length, 168);
    assert.ok(all.kpi.total_cost_usd > 0);
    const parts = await Promise.all(PROJECTS.map(({ hash }) => query({ project: hash })));
    const cells = parts.map(({ activity_rhythm }) => {
      const slots = new Map(activity_rhythm.map((row) => [row.weekday * 24 + row.hour, row]));
      assert.equal(slots.size, 168);
      return slots;
    });
    for (const slot of all.activity_rhythm) {
      const index = slot.weekday * 24 + slot.hour;
      const rows = cells.map((part) => part.get(index));
      assert.equal(sum(rows, 'total_tokens'), slot.total_tokens, `tokens at slot ${index}`);
      assert.equal(sum(rows, 'record_count'), slot.record_count, `records at slot ${index}`);
      assertCost(sum(rows, 'cost_usd'), slot.cost_usd);
    }
    assert.equal(sum(all.activity_rhythm, 'total_tokens'), all.kpi.total_tokens);
    assert.equal(sum(all.activity_rhythm, 'record_count'), all.kpi.record_count);
    assertCost(sum(all.activity_rhythm, 'cost_usd'), all.kpi.total_cost_usd);
  }

  it('adds daily activity cell by cell across projects for fixture and seeded seven-day data', async (t) => {
    freezeClock(t);
    const days = [[entry('m', 101, 'cli', { outT: 33, rec: 13 })], [entry('m', 79, 'codex', { crT: 17, rec: 9 })]];
    await checkProjectActivity((params) => analytics(days, params, [['m', 3]]));
    const state = createDemoState();
    await checkProjectActivity((params) => queryAnalytics(state, { range: '7d', ...params }));
  });

  it('slices adjacent rolling 24h windows from independent Saturday, Sunday and Monday hours', async (t) => {
    freezeClock(t);
    const days = [[entry('sat', 12000)], [entry('sun', 24000)], [entry('mon', 48000)]];
    const query = (params) => analytics(days, params, [], '2024-03-09');
    const natural = [];
    for (const [date, weekday, total] of [['2024-03-09', 5, 12000], ['2024-03-10', 6, 24000], ['2024-03-11', 0, 48000]]) {
      const day = await query({ range: 'custom', from: date, to: date });
      assert.equal(day.timeseries.length, 24);
      assert.equal(sum(day.timeseries, 'total_tokens'), total);
      const active = day.activity_rhythm.filter((slot) => slot.total_tokens);
      assert.equal(sum(active, 'total_tokens'), total);
      assert.ok(active.every((slot) => slot.weekday === weekday));
      for (const slot of active) assert.equal(slot.total_tokens, day.timeseries[slot.hour].total_tokens);
      natural.push(...day.timeseries);
    }
    const current = await query({ range: '24h', compare: 'previous' });
    assert.equal(current.period.to, '2024-03-11T10:00:00.000Z');
    assert.equal(current.period.from, '2024-03-10T10:00:00.000Z');
    assert.equal(current.previous.period.to, current.period.from);
    assert.equal(current.previous.period.from, '2024-03-09T10:00:00.000Z');
    for (const [window, start] of [[current.previous, 10], [current, 34]]) {
      const expected = natural.slice(start, start + 24);
      assert.deepEqual(window.timeseries, expected);
      assert.equal(window.kpi.total_tokens, sum(expected, 'total_tokens'));
    }
    for (const [weekday, hours] of [[6, current.timeseries.slice(0, 14)], [0, current.timeseries.slice(14)]]) {
      const slots = current.activity_rhythm.filter((slot) => slot.weekday === weekday);
      assert.equal(sum(slots, 'total_tokens'), sum(hours, 'total_tokens'));
    }
    const sunday = await query({ range: '24h', model: 'sun' });
    assert.ok(sunday.kpi.total_tokens > 0);
    assert.equal(sunday.kpi.total_tokens, sum(natural.slice(34, 48), 'total_tokens'));
    assert.equal(sunday.by_device[0].total_tokens, sunday.kpi.total_tokens);
  });

  it('uses elapsed hours for burn rates on 23-hour and 25-hour New York days', async (t) => {
    freezeClock(t, '2024-11-04T09:37:00Z');
    for (const [date, hours] of [['2024-03-10', 23], ['2024-11-03', 25]]) {
      const data = await analytics([[entry('m', 24000)]], { range: 'today', tz: 'America/New_York' }, [], date);
      assert.equal(data.timeseries.length, hours);
      assert.equal(data.kpi.total_tokens, 24000);
      assert.equal(data.kpi.burn_rate_tokens_per_hour, Math.round(24000 / hours));
    }
  });

  it('reuses actual New York hours in seeded daily activity, skipping 02 and merging both 01 hours', async (t) => {
    freezeClock(t);
    for (const [monday, hours] of [['2024-03-11', 23], ['2024-11-04', 25]]) {
      t.mock.timers.setTime(Date.parse(monday + 'T09:37:00Z'));
      const state = createDemoState();
      const tz = 'America/New_York';
      const daily = await queryAnalytics(state, { range: '7d', tz });
      const hourly = await queryAnalytics(state, { range: 'yesterday', tz });
      assert.equal(daily.period.bucket, 'day');
      assert.equal(hourly.timeseries.length, hours);
      const sunday = (data) => data.activity_rhythm.filter((slot) => slot.weekday === 6);
      assert.equal(sunday(daily).length, 24);
      assert.deepEqual(sunday(daily), sunday(hourly));
      const slot = sunday(daily).find((row) => row.hour === (hours === 23 ? 2 : 1));
      if (hours === 23) {
        assert.equal(slot.total_tokens, 0);
        assert.equal(slot.record_count, 0);
        assert.equal(slot.cost_usd, 0);
      } else {
        const repeated = hourly.timeseries.slice(1, 3);
        assert.ok(repeated.every((row) => row.total_tokens > 0));
        assert.equal(slot.total_tokens, sum(repeated, 'total_tokens'));
        assertCost(slot.cost_usd, sum(repeated, 'cost_usd'));
      }
    }
  });

  it('limits session records and tokens to each filtered tool and device quota', async (t) => {
    freezeClock(t);
    const days = [[
      entry('m', 900000, 'cli', { rec: 90 }), entry('m', 10000, 'codex'),
      { ...entry('m', 1000, 'cli'), device: 'd2' }, entry('other', 500000, 'codex', { rec: 60 }),
    ]];
    for (const [params, count] of [[{ device: 'd1' }, 91], [{}, 92], [{ tool: 'codex' }, 1]]) {
      const data = await analytics(days, { model: 'm', ...params });
      assert.equal(data.kpi.record_count, count);
      assert.ok(data.by_session.every((row) => row.record_count > 0 && row.total_tokens > 0));
      assert.equal(sum(data.by_session, 'record_count'), count);
      assert.equal(sum(data.by_session, 'total_tokens') + data.detail.unidentified_session_tokens, data.kpi.total_tokens);
      for (const [tool, device, records, tokens] of [['cli', 'd1', 90, 900000], ['codex', 'd1', 1, 10000], ['cli', 'd2', 1, 1000]]) {
        const rows = data.by_session.filter((row) => row.tool === tool && row.device_id === device);
        const excluded = (params.device && params.device !== device) || (params.tool && params.tool !== tool);
        assert.equal(sum(rows, 'record_count'), excluded ? 0 : records);
        assert.ok(rows.length <= records);
        assert.ok(sum(rows, 'total_tokens') <= tokens);
      }
    }
  });

  it('bounds every seeded session by the exclusive yesterday, last month and seven-day windows', async (t) => {
    freezeClock(t);
    const state = createDemoState();
    for (const range of ['yesterday', 'last_month', '7d']) {
      const data = await queryAnalytics(state, { range });
      assert.ok(data.by_session.length > 0);
      const from = Date.parse(data.period.from);
      const to = Date.parse(data.period.to);
      for (const row of [...data.by_session, data.detail]) {
        const first = Date.parse(row.first_at);
        const last = Date.parse(row.last_at);
        assert.ok(from <= first && first <= last && last < to, `${range}: ${row.first_at} .. ${row.last_at}`);
      }
    }
  });

  it('uses inclusive custom dates and an exclusive end for adjacent daily comparison windows', async () => {
    const days = [1, 2, 4, 8, 16, 32, 64].map((n) => [entry('m', n)]);
    const data = await analytics(days, {
      range: 'custom', from: '2024-02-03', to: '2024-02-05', compare: 'previous',
    });
    assert.equal(data.period.bucket, 'day');
    assert.equal(data.period.from, '2024-02-03T00:00:00.000Z');
    assert.equal(data.period.to, '2024-02-06T00:00:00.000Z');
    assert.equal(data.previous.period.to, data.period.from);
    assert.equal(data.previous.kpi.total_tokens, 7);
    assert.equal(data.kpi.total_tokens, 56);
  });

  it('limits last month to leap February without including January 31', async (t) => {
    t.mock.timers.enable({ apis: ['Date'], now: Date.UTC(2024, 2, 1, 12) });
    const days = Array.from({ length: 61 }, () => [entry('m', 1)]);
    const data = await analytics(days, { range: 'last_month', compare: 'previous' }, [], '2024-01-01');
    assert.equal(data.period.from, '2024-02-01T00:00:00.000Z');
    assert.equal(data.period.to, '2024-03-01T00:00:00.000Z');
    assert.equal(data.kpi.total_tokens, 29);
    assert.equal(data.previous.period.from, '2024-01-01T00:00:00.000Z');
    assert.equal(data.previous.period.to, data.period.from);
    assert.equal(data.previous.kpi.total_tokens, 31);
  });

  it('anchors the same demo seed to different local months across UTC midnight', async (t) => {
    freezeClock(t, '2024-03-01T00:30:00Z');
    const state = createDemoState();
    for (const [tz, today, from, to, days] of [
      ['America/Los_Angeles', '2024-02-29', '2024-01-01T08:00:00.000Z', '2024-02-01T08:00:00.000Z', 31],
      ['Asia/Tokyo', '2024-03-01', '2024-01-31T15:00:00.000Z', '2024-02-29T15:00:00.000Z', 29],
    ]) {
      const data = await queryAnalytics(state, { range: 'last_month', tz, compare: 'previous' });
      assert.equal(data.heatmap.at(-1).date, today);
      assert.equal(data.period.from, from);
      assert.equal(data.period.to, to);
      assert.equal(data.previous.period.to, from);
      assert.equal(data.timeseries.length, days);
      assert.equal(data.timeseries.at(-1).timestamp, days === 31 ? '2024-01-31' : '2024-02-29');
      assert.equal(sum(data.timeseries, 'total_tokens'), data.kpi.total_tokens);
    }
  });

  it('leaves historical windows before the ledger empty without borrowing the latest day', async (t) => {
    freezeClock(t);
    const data = await analytics([[entry('m', 100)]], {
      range: 'custom', from: '2024-01-01', to: '2024-01-01', compare: 'previous',
    });
    assert.equal(data.period.from, '2024-01-01T00:00:00.000Z');
    assert.equal(data.period.to, '2024-01-02T00:00:00.000Z');
    assert.equal(data.previous.period.to, data.period.from);
    assert.equal(data.previous.available, false);
    for (const window of [data, data.previous]) {
      assert.equal(window.kpi.total_tokens, 0);
      assert.equal(window.kpi.record_count, 0);
      assert.equal(window.pricing_coverage.coverage_rate, null);
      assert.deepEqual(window.timeseries, []);
    }
    assert.deepEqual(data.activity_rhythm, []);
    assert.deepEqual(data.by_session, []);
  });

  it('counts input, cache reads and writes but excludes output from the hit rate', () => {
    const activity = { inputTokens: 1, cacheReadTokens: 4, cacheWriteTokens: 3, outputTokens: 100 };
    assert.equal(cacheHit(activity), 0.5);
    assert.equal(cacheHit({ ...activity, cacheReadTokens: 0 }), 0);
    assert.equal(cacheHit({ ...activity, inputTokens: 0, cacheReadTokens: 0, cacheWriteTokens: 0 }), null);
  });

  it('keeps the hit rate finite for huge counts and ignores invalid counts', () => {
    const max = Number.MAX_VALUE;
    assert.equal(cacheHit({ inputTokens: max, cacheReadTokens: max, cacheWriteTokens: max }), 1 / 3);
    assert.equal(cacheHit({ inputTokens: NaN, cacheReadTokens: 8, cacheWriteTokens: -1 }), 1);
    assert.equal(cacheHit({ inputTokens: 3, cacheReadTokens: -1, cacheWriteTokens: Infinity }), 0);
    assert.equal(cacheHit({ inputTokens: -1, cacheReadTokens: NaN, cacheWriteTokens: Infinity }), null);
  });

  function request(state, method, route, body) {
    return handleManageRequest(state, method, `/api/tokenpulse/${route}`, new URLSearchParams(), true, body);
  }

  it('rejects invalid profile skins and accents without changing the saved page', () => {
    const state = { publicPageState: {} };
    const save = (body) => request(state, 'PUT', 'me/page', body);
    assert.equal(save({ skin: 'github', accent: 'Aa12fF' }).status, 200);
    const saved = { skin: 'github', accent: 'Aa12fF', enabled: true };
    assert.deepEqual(state.publicPageState, saved);
    for (const body of [{ skin: 'unknown' }, { accent: '#123456' }, { accent: '12345g' }, { accent: 'abc' }]) {
      assert.equal(save({ ...body, nickname: 'changed' }).status, 400);
      assert.deepEqual(state.publicPageState, saved);
    }
    assert.equal(save({ skin: '', accent: '' }).status, 200);
  });

  it('validates budget thresholds on both create and update without partial writes', () => {
    const state = { budgetsState: [] };
    const route = 'notify/budgets';
    const create = (body) => request(state, 'POST', route, body);
    assert.equal(create({ limit: 10, thresholds: [200, 1, 101, 100] }).status, 200);
    const [budget] = state.budgetsState;
    assert.equal(budget.limit, 10);
    assert.deepEqual(budget.thresholds, [1, 100, 101, 200]);
    const update = (body) => request(state, 'PATCH', `${route}/${budget.id}`, body);
    const saved = structuredClone(state.budgetsState);
    for (const body of [
      { scope: 'unknown' }, { metric: 'requests' }, { period: 'year' },
      { limit: -1 }, { limit: '10' }, { limit: Infinity },
      { thresholds: [] }, { thresholds: [0, 100] }, { thresholds: [1, 201] },
      { thresholds: [80.5] }, { thresholds: [1, 2, 3, 4, 5, 6] }, { thresholds: ['80'] },
      { channel_ids: [1] }, { enabled: 'false' },
    ]) {
      assert.equal(create(body).status, 400, JSON.stringify(body));
      assert.equal(update({ ...body, name: 'changed' }).status, 400);
      assert.deepEqual(state.budgetsState, saved);
    }
    assert.equal(update({ thresholds: [80, 120] }).status, 200);
    assert.deepEqual(state.budgetsState[0].thresholds, [80, 120]);
    assert.equal(update({ limit: 10, enabled: false }).status, 200);
    assert.equal(state.budgetsState[0].limit, 10);
    assert.equal(state.budgetsState[0].enabled, false);
  });

  it('returns 404 for unknown device operations while preserving existing devices', () => {
    const device = {
      id: 'dev-known', name: 'known', online: true, disabled: false, lastSeenMinAgo: 1,
      tools: ['claude-code'], group_name: '', tags: [], agent_version: 'v0.5.2',
    };
    const state = { devices: [device] };
    const before = structuredClone(state.devices);
    for (const [method, route] of [
      ['GET', 'devices/missing'], ['GET', 'devices/missing/health'],
      ['POST', 'devices/missing/update'], ['POST', 'devices/missing/rotate-token'],
      ['PATCH', 'devices/missing'], ['DELETE', 'devices/missing'],
    ]) {
      assert.equal(request(state, method, route, {}).status, 404, `${method} ${route}`);
      assert.deepEqual(state.devices, before);
    }
    assert.equal(request(state, 'GET', 'devices/dev-known', {}).status, 200);
    assert.equal(request(state, 'GET', 'devices/dev-known/health', {}).status, 200);
    assert.equal(request(state, 'POST', 'devices/dev-known/rotate-token', {}).status, 200);
    assert.equal(request(state, 'PATCH', 'devices/dev-known/unknown', {}).status, 404);
    assert.equal(request(state, 'DELETE', 'devices/dev-known/unknown', {}).status, 404);
    assert.deepEqual(state.devices, before);
  });

  it('validates profile usernames and badge metrics before saving the demo page', () => {
    const state = { publicPageState: {} };
    const save = (body) => request(state, 'PUT', 'me/page', body);
    assert.equal(save({ username: 'valid_user-1', badge_metrics: ['tokens', 'active'] }).status, 200);
    const saved = structuredClone(state.publicPageState);
    for (const body of [
      { username: '' }, { username: 'ab' }, { username: 'Auser' }, { username: 'a'.repeat(33) },
      { username: 'user/path' }, { username: null }, { username: 123 },
      { badge_metrics: [['tokens']] }, { badge_metrics: [1] },
    ]) {
      assert.equal(save({ ...body, nickname: 'changed' }).status, 400, JSON.stringify(body));
      assert.deepEqual(state.publicPageState, saved);
    }
    assert.equal(save({ username: 'abc', badge_metrics: ['tokens'] }).status, 200);
  });

  it('protects report and device alert DTO fields and rejects invalid values without writes', () => {
    const state = { reportsState: [], deviceAlertsState: [] };
    const reportCreate = request(state, 'POST', 'notify/reports', {
      id: 'server-id', name: 'Digest', scope: 'personal', frequency: 'monthly', hour: 23,
      weekday: 7, month_day: 28, tz: 'UTC', include_cost: true, locale: 'en', channel_ids: [], enabled: true,
      last_error: 'client-field', unknown: 'ignored',
    });
    assert.equal(reportCreate.status, 200);
    const report = state.reportsState[0];
    assert.notEqual(report.id, 'server-id');
    assert.equal(report.unknown, undefined);
    assert.equal(report.last_error, undefined);
    const reportsSaved = structuredClone(state.reportsState);
    for (const body of [{ hour: 24 }, { weekday: 0 }, { month_day: 29 }, { hour: 1.5 }, { enabled: 'true' }, { channel_ids: Array.from({ length: 11 }, (_, i) => `ch-${i}`) }]) {
      assert.equal(request(state, 'POST', 'notify/reports', body).status, 400);
      assert.equal(request(state, 'PATCH', `notify/reports/${report.id}`, { ...body, name: 'changed' }).status, 400);
      assert.deepEqual(state.reportsState, reportsSaved);
    }
    assert.equal(request(state, 'PATCH', `notify/reports/${report.id}`, { id: 'changed-id', hour: 0, unknown: 'ignored' }).status, 200);
    assert.equal(state.reportsState[0].id, report.id);
    assert.equal(state.reportsState[0].hour, 0);
    assert.equal(state.reportsState[0].unknown, undefined);

    const alertCreate = request(state, 'POST', 'notify/device-alerts', {
      id: 'server-alert-id', name: 'Health', scope: 'personal', device_ids: [], offline_minutes: 1440,
      notify_recovery: true, include_health_errors: false, tz: 'UTC', locale: 'zh', channel_ids: [], enabled: true,
      last_error: 'client-field', unknown: 'ignored',
    });
    assert.equal(alertCreate.status, 200);
    const alert = state.deviceAlertsState[0];
    assert.notEqual(alert.id, 'server-alert-id');
    assert.equal(alert.unknown, undefined);
    assert.equal(alert.last_error, undefined);
    const alertsSaved = structuredClone(state.deviceAlertsState);
    for (const body of [{ offline_minutes: 4 }, { offline_minutes: 1441 }, { offline_minutes: 5.5 }, { device_ids: [1] }, { channel_ids: Array.from({ length: 11 }, (_, i) => `ch-${i}`) }]) {
      assert.equal(request(state, 'POST', 'notify/device-alerts', body).status, 400);
      assert.equal(request(state, 'PATCH', `notify/device-alerts/${alert.id}`, { ...body, name: 'changed' }).status, 400);
      assert.deepEqual(state.deviceAlertsState, alertsSaved);
    }
    assert.equal(request(state, 'PATCH', `notify/device-alerts/${alert.id}`, { id: 'changed-id', offline_minutes: 5, unknown: 'ignored' }).status, 200);
    assert.equal(state.deviceAlertsState[0].id, alert.id);
    assert.equal(state.deviceAlertsState[0].offline_minutes, 5);
    assert.equal(state.deviceAlertsState[0].unknown, undefined);
  });
});

describe('pricing refresh, decimal limits and demo round trips', async () => {
  // Keep the real page, API client and demo handler. Capture the latest render
  // including form submissions, toolbar actions and text in both layouts.
  const entry = 'virtual:pricing-boundaries';
  const { module: { PricingPage, handleManageRequest, view } } = await runnerImport(entry, {
    configFile: false, envDir: false,
    resolve: { alias: [
      { find: '@/contexts/I18nContext', replacement: entry + '/view' },
      { find: '@', replacement: fileURLToPath(new URL('../src', import.meta.url)) },
    ] },
    oxc: { jsx: { importSource: entry } },
    plugins: [{
      name: 'pricing-boundaries',
      resolveId(id) {
        if (id === entry) return id;
        if (id.startsWith(entry + '/')) return entry + '/view';
      },
      load(id) {
        if (id === entry) return `
          export { PricingPage } from '@/components/pricing/PricingModal';
          export { handleManageRequest } from '@/demo/mockManage';
          export { view } from '${entry}/view';
        `;
        if (id === entry + '/view') return `
          const t = key => key;
          export const useI18n = () => ({ t }), view = {}, Fragment = Symbol();
          let items = [];
          function capture(type, props) {
            items.push(props);
            if (props.title === 'pricing.title') {
              view.items = items;
              items = [];
            }
            return null;
          }
          export { capture as jsx, capture as jsxs, capture as jsxDEV };
        `;
      },
    }],
  });

  const endpoint = '/api/tokenpulse/pricing';
  const request = (state, method, body = {}, url = endpoint) => {
    const [pathname, query] = url.split('?');
    return handleManageRequest(state, method, pathname, new URLSearchParams(query), true, body);
  };
  const matches = (label) => view.items.filter((p) =>
    p['aria-label'] === label || [p.children].flat().join('') === label);
  const click = (label, index = 0) => act(async () => matches(label)[index].onClick());
  const change = (label, value) => act(async () => matches(label)[0].onChange({ target: { value } }));
  const submit = () => act(async () => view.items.find((p) => p.onSubmit).onSubmit({ preventDefault() {} }));
  const edit = 'pricing.overrideRate';
  const input = 'A pricing.colInput';

  async function mount(t) {
    const state = { pricingState: new Map() };
    request(state, 'PUT', {
      model: 'A', input_cost_per_token: 9.345794392523365e-9, output_cost_per_token: 9.345794392523365e-9,
      cache_read_cost_per_token: 4e-11, cache_write_cost_per_token: 0,
    });
    request(state, 'PUT', { model: 'B', input_cost_per_token: 1e-6 });
    const puts = [];
    let gate;
    t.mock.method(globalThis, 'fetch', async (url, { method = 'GET', body }) => {
      const data = body ? JSON.parse(body) : {};
      if (method === 'PUT') puts.push(data);
      if (gate) await gate.promise;
      return request(state, method, data, url);
    });
    const win = globalThis.window;
    const prevAct = globalThis.IS_REACT_ACT_ENVIRONMENT;
    globalThis.window = { setTimeout, clearTimeout, HTMLIFrameElement: class {} };
    globalThis.IS_REACT_ACT_ENVIRONMENT = true;
    const root = createRoot(Object.assign(new EventTarget(), {
      nodeType: 1, tagName: 'DIV', ownerDocument: new EventTarget(),
    }));
    t.after(async () => {
      await act(async () => root.unmount());
      if (win === undefined) delete globalThis.window;
      else globalThis.window = win;
      if (prevAct === undefined) delete globalThis.IS_REACT_ACT_ENVIRONMENT;
      else globalThis.IS_REACT_ACT_ENVIRONMENT = prevAct;
    });
    await act(async () => root.render(createElement(PricingPage)));
    async function pause(label) {
      gate = Promise.withResolvers();
      let done;
      await act(async () => { done = matches(label)[0].onClick(); });
      return () => act(async () => {
        gate.resolve();
        gate = undefined;
        await done;
      });
    }
    return { state, puts, pause };
  }

  it('locks both edit buttons and handlers during refresh, sync, reset and save', async (t) => {
    const { pause } = await mount(t);
    await click(edit);
    await change(input, '2.5');
    for (const action of ['common.refresh', 'pricing.syncLitellm', 'common.save', 'pricing.resetOverride']) {
      const finish = await pause(action);
      const buttons = matches(edit);
      assert.equal(buttons.length, action === 'pricing.resetOverride' ? 4 : 2);
      assert.ok(buttons.every((p) => p.disabled));
      await act(async () => buttons.at(-1).onClick());
      assert.equal(matches('B pricing.colInput').length, 0);
      await finish();
      assert.ok(matches(edit).every((p) => !p.disabled));
      if (action === 'common.refresh' || action === 'pricing.syncLitellm') {
        assert.equal(matches(input)[1].value, '2.5');
      }
    }
  });

  it('keeps a later edit session when an earlier save resolves, even for the same row', async (t) => {
    const { pause } = await mount(t);
    const [openA, openB] = matches(edit).map((p) => p.onClick);
    await click(edit);
    const finishA = await pause('common.save');
    // Simulate an event already dispatched from the preceding render.
    await act(async () => openB());
    await change('B pricing.colInput', '7');
    await finishA();
    assert.equal(matches('B pricing.colInput')[1].value, '7');
    await act(async () => openA());
    const finishAgain = await pause('common.save');
    await act(async () => openA());
    await change(input, '8');
    await finishAgain();
    assert.equal(matches(input)[0].value, '8');
  });

  it('keeps unrelated drafts and invalidates changed or deleted snapshots when reloading', async (t) => {
    const { state, puts } = await mount(t);
    await click(edit);
    await change(input, '3');
    await click('pricing.resetOverride');
    assert.equal(matches(input)[0].value, '3');
    const row = state.pricingState.get('A');
    row.perToken.input_cost_per_token = 2e-6;
    await click('common.refresh');
    assert.equal(matches('common.save').length, 0);
    await click(edit);
    assert.equal(matches(input)[0].value, '2');
    state.pricingState.delete('A');
    await click('pricing.syncLitellm');
    state.pricingState.set('A', row);
    await click('common.refresh');
    assert.equal(matches(input).length, 0);
    assert.equal(puts.length, 0);
  });

  it('distinguishes tiny cache rates from zero and preserves equivalent decimal edits exactly', async (t) => {
    const { puts } = await mount(t);
    assert.equal(matches('$0.00004').length, 2);
    await click(edit);
    await change(input, matches(input)[0].value + '0');
    await change('A pricing.colOutput', '+0009.34579439252336600e-3');
    await change('A pricing.colCacheWrite', '1000000.0000000001');
    await click('common.save');
    assert.equal(puts.length, 0);
    assert.equal(matches('pricing.invalidPrice').length, 1);
    await change('A pricing.colCacheWrite', '10.000e+5');
    await click('common.save', 1);
    assert.equal(puts[0].input_cost_per_token, 9.345794392523365e-9);
    assert.equal(puts[0].output_cost_per_token, 9.345794392523365e-9);
    assert.equal(puts[0].cache_write_cost_per_token, 1);
  });

  it('applies exact scaling, underflow and upper bounds to custom prices before PUT', async (t) => {
    const { puts } = await mount(t);
    await click('pricing.addCustom');
    await change('pricing.colModel', 'custom');
    await change('pricing.colInput', '0.47');
    await change('pricing.colOutput', '1.23456');
    await change('pricing.colCacheWrite', '0');
    for (const invalid of ['1e-320', '1.0000000000000001e6', '1000000.0000000001']) {
      await change('pricing.colCacheRead', invalid);
      await submit();
      assert.equal(puts.length, 0);
      assert.equal(matches('pricing.invalidPrice').length, 1);
    }
    await change('pricing.colCacheRead', '4e-5');
    await submit();
    assert.deepEqual(puts, [{
      model: 'custom', input_cost_per_token: 4.7e-7, output_cost_per_token: 1.23456e-6,
      cache_read_cost_per_token: 4e-11, cache_read_price_set: true, cache_write_cost_per_token: 0,
      is_override: true,
    }]);
  });

  it('returns original demo prices on PUT and GET and rejects each excessive rate without mutation', async () => {
    const state = { pricingState: new Map() };
    const rates = {
      input_cost_per_token: 4.7e-7, output_cost_per_token: 1.23456e-6,
      cache_read_cost_per_token: 4e-11, cache_write_cost_per_token: 9.345794392523365e-9,
    };
    const body = { model: 'test-model', ...rates };
    const saved = await request(state, 'PUT', body).json();
    for (const field of Object.keys(rates)) {
      assert.equal(saved[field], rates[field]);
      assert.equal(request(state, 'PUT', { ...body, [field]: 1 + Number.EPSILON }).status, 400);
    }
    assert.deepEqual(await request(state, 'GET').json(), [saved]);
    assert.equal(request(state, 'PUT', { ...body, input_cost_per_token: 1 }).status, 200);
  });

  it('accepts exactly 1000000 per million and rejects a decimal just above it before PUT', async (t) => {
    const { puts } = await mount(t);
    await click(edit);
    await change(input, '1000000');
    await click('common.save');
    assert.equal(puts.length, 1);
    assert.equal(puts[0].input_cost_per_token, 1);

    await click(edit);
    await change(input, '1000000.0000000001');
    await click('common.save');
    assert.equal(puts.length, 1);
    assert.equal(matches('pricing.invalidPrice').length, 1);
    assert.equal(matches(input)[0].value, '1000000.0000000001');
  });

  it('saves explicit zero and cleared cache prices and exits both edit layouts after each save', async (t) => {
    const { puts } = await mount(t);
    const cache = 'A pricing.colCacheRead';
    for (const [value, isSet] of [['0', true], ['', false]]) {
      await click(edit);
      if (!isSet) assert.equal(matches(cache)[0].value, '0');
      await change(cache, value);
      await click('common.save');
      assert.equal(puts.at(-1).cache_read_cost_per_token, 0);
      assert.equal(puts.at(-1).cache_read_price_set, isSet);
      assert.equal(matches(cache).length, 0);
      assert.equal(matches('common.save').length, 0);
      assert.equal(matches(edit).length, 4);
    }
    assert.equal(puts.length, 2);
    await click(edit);
    assert.equal(matches(cache)[0].value, '');
  });

  it('keeps the active draft through a failed save and allows a corrected retry', async (t) => {
    const { puts } = await mount(t);
    await click(edit);
    await change(input, '2.75');
    await change('A pricing.colCacheRead', '0');
    const pending = Promise.withResolvers();
    globalThis.fetch.mock.mockImplementationOnce(() => pending.promise);
    let saving;
    await act(async () => { saving = matches('common.save')[0].onClick(); });
    assert.ok(matches(edit).every((p) => p.disabled));
    await click(edit);
    await act(async () => {
      pending.resolve(Response.json({ message: 'Price update failed' }, { status: 500 }));
      await saving;
    });
    assert.equal(matches('Price update failed').length, 1);
    assert.deepEqual(matches(input).map((p) => p.value), ['2.75', '2.75']);
    assert.equal(matches('A pricing.colCacheRead')[0].value, '0');
    assert.ok(matches('common.save').every((p) => !p.disabled));
    await change(input, '2.5');
    await click('common.save', 1);
    assert.equal(puts.length, 1);
    assert.equal(puts[0].model, 'A');
    assert.equal(puts[0].input_cost_per_token, 2.5e-6);
    assert.equal(puts[0].cache_read_price_set, true);
    assert.equal(matches('Price update failed').length, 0);
    assert.equal(matches(input).length, 0);
  });

  it('lets only the latest overlapping load unlock editing or change prices, drafts and errors', async (t) => {
    const { state } = await mount(t);
    await click(edit);
    await change(input, '2.75');
    const refresh = matches('common.refresh')[0].onClick;
    async function startLoad() {
      const pending = Promise.withResolvers();
      globalThis.fetch.mock.mockImplementationOnce(() => pending.promise);
      let done;
      await act(async () => { done = refresh(); });
      return (response) => act(async () => {
        pending.resolve(response);
        await done;
      });
    }

    const early = await startLoad();
    const late = await startLoad();
    const latest = await startLoad();
    await early(Response.json({ message: 'Stale load failed' }, { status: 500 }));
    assert.equal(matches('Stale load failed').length, 0);
    assert.equal(matches('common.refresh')[0].disabled, true);
    assert.ok(matches('common.save').every((p) => p.disabled));

    request(state, 'PUT', { model: 'B', input_cost_per_token: 3e-6 });
    await latest(request(state, 'GET'));
    assert.equal(matches('common.refresh')[0].disabled, false);
    assert.equal(matches('$3').length, 2);
    await late(Response.json([]));
    assert.equal(matches('$3').length, 2);
    assert.deepEqual(matches(input).map((p) => p.value), ['2.75', '2.75']);
  });

  it('disables both edit layouts and all custom model fields while saving', async (t) => {
    const { pause } = await mount(t);
    const fields = ['pricing.colInput', 'pricing.colOutput', 'pricing.colCacheRead', 'pricing.colCacheWrite'];
    await click(edit);
    const finish = await pause('common.save');
    for (const field of fields) {
      assert.deepEqual(matches('A ' + field).map((p) => p.disabled), [true, true], field);
    }
    await finish();

    await click('pricing.addCustom');
    await change('pricing.colModel', 'custom');
    await change('pricing.colInput', '1');
    await change('pricing.colOutput', '2');
    const pending = Promise.withResolvers();
    globalThis.fetch.mock.mockImplementationOnce(() => pending.promise);
    let saving;
    await act(async () => {
      saving = view.items.find((p) => p.onSubmit).onSubmit({ preventDefault() {} });
    });
    for (const field of ['pricing.colModel', ...fields]) assert.equal(matches(field)[0].disabled, true, field);
    await act(async () => {
      pending.resolve(Response.json({ message: 'Save failed' }, { status: 500 }));
      await saving;
    });
    for (const field of ['pricing.colModel', ...fields]) assert.equal(matches(field)[0].disabled, false, field);
    assert.equal(matches('pricing.colModel')[0].value, 'custom');
  });

  it('shows a positive cache estimate in both layouts for the smallest positive input rate', async (t) => {
    const { state } = await mount(t);
    request(state, 'PUT', { model: 'B', input_cost_per_token: Number.MIN_VALUE });
    await click('common.refresh');
    const estimate = Number.MIN_VALUE * 1_000_000 * 0.25;
    assert.equal(matches('≈$' + estimate).length, 2);
  });

  it('removes deleted device usage from all days and balances demo totals with and without a team filter', async () => {
    const src = fileURLToPath(new URL('../src', import.meta.url));
    const { module: { handleAnalyticsRequest } } = await runnerImport(path.join(src, 'demo/mockAnalytics.ts'), {
      configFile: false, envDir: false, resolve: { alias: { '@': src } },
    });
    const devices = ['keep', 'remove', 'other'].map((id) => ({
      id, tools: ['cli'], tags: [], online: true, lastSeenMinAgo: 0,
    }));
    const dayRecords = ['2024-01-01', '2024-01-02'].map((dateKey, isoWeekday) => ({
      dateKey, date: new Date(dateKey), isoWeekday,
      entries: devices.map(({ id }, i) => {
        const inT = (i + 1) * 1_000_000;
        return { device: id, tool: 'cli', model: 'A', inT, outT: 0, crT: 0, cwT: 0, totT: inT, rec: 1 };
      }),
    }));
    const state = {
      devices, dayRecords, todayStart: dayRecords.at(-1).date,
      demoUser: { id: 'one', team_group: 'core' }, pricingState: new Map(),
    };
    request(state, 'PUT', { model: 'A', input_cost_per_token: 3e-6 });
    const before = structuredClone({ devices, dayRecords });
    assert.equal(request(state, 'DELETE', {}, '/api/tokenpulse/devices/missing').status, 404);
    assert.deepEqual(state.devices, before.devices);
    assert.deepEqual(state.dayRecords, before.dayRecords);

    assert.equal(request(state, 'DELETE', {}, '/api/tokenpulse/devices/remove').status, 204);
    assert.deepEqual(state.devices, before.devices.filter((d) => d.id !== 'remove'));
    assert.deepEqual(state.dayRecords, before.dayRecords.map((day) => ({
      ...day, entries: day.entries.filter((e) => e.device !== 'remove'),
    })));
    for (const filter of [{}, { group: 'core' }]) {
      const params = new URLSearchParams({ range: 'all', tz: 'UTC', ...filter });
      const res = handleAnalyticsRequest(state, '/api/tokenpulse/analytics', params, true);
      assert.equal(res.status, 200);
      const { kpi, by_device } = await res.json();
      assert.equal(by_device.length, 2);
      assert.deepEqual(Object.fromEntries(by_device.map((d) => [d.device_id, [d.total_tokens, d.cost_usd]])), {
        keep: [2_000_000, 6], other: [6_000_000, 18],
      });
      assert.equal(kpi.total_tokens, 8_000_000);
      assert.equal(kpi.total_cost_usd, 24);
      assert.equal(kpi.record_count, 4);
      assert.equal(kpi.total_tokens, by_device.reduce((sum, d) => sum + d.total_tokens, 0));
      assert.equal(kpi.total_cost_usd, by_device.reduce((sum, d) => sum + d.cost_usd, 0));
    }
  });

  it('keeps the latest load error, prices and draft when an older request succeeds later', async (t) => {
    const { state, pause } = await mount(t);
    await click(edit);
    await change(input, '2.75');
    const refresh = matches('common.refresh')[0].onClick;
    const finishOlder = await pause('common.refresh');
    globalThis.fetch.mock.mockImplementationOnce(() => Promise.reject(new Error('Latest load failed')));
    await act(async () => refresh());

    function assertLatestFailure() {
      assert.equal(matches('Latest load failed').length, 1);
      assert.equal(matches('common.refresh')[0].disabled, false);
      assert.equal(matches('$1').length, 2);
      assert.deepEqual(matches(input).map((p) => p.value), ['2.75', '2.75']);
    }
    assertLatestFailure();
    state.pricingState.clear();
    await finishOlder();
    assertLatestFailure();
  });
});
