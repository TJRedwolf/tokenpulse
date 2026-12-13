import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { escapeYamlDoubleQuoted, quoteBashSingle, quotePowerShellSingle } from '../.tmp-test/shellEscape.js';
import { formatPercent, formatRelativeTime, formatTokens, formatUSD, localDayAsUtcMs, createSvgPreviewUrl } from '../.tmp-test/utils.js';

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
