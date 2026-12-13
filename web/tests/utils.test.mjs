import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { alignPeriods, formatChange, trendBuckets } from '../.tmp-test/lib/trend.js';
import {
  buildAnalyticsParams, clearDimensions, formatPeriod, guestAnalyticsQuery, parseAnalyticsQuery, queryInZone,
  validDateRange, withDimension, withPreset, zonedDate,
} from '../.tmp-test/lib/analyticsQuery.js';
import { escapeYamlDoubleQuoted, quoteBashSingle, quotePowerShellSingle } from '../.tmp-test/lib/shellEscape.js';
import { canViewDeviceHealth, createSvgPreviewUrl, deviceHealthState, formatPercent, formatRelativeTime, formatTokens, formatUSD, localDayAsUtcMs } from '../.tmp-test/lib/utils.js';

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
