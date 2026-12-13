import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { escapeYamlDoubleQuoted, quoteBashSingle, quotePowerShellSingle } from '../.tmp-test/shellEscape.js';
import { canViewDeviceHealth, deviceHealthState, formatPercent, formatRelativeTime, formatTokens, formatUSD, localDayAsUtcMs } from '../.tmp-test/utils.js';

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
