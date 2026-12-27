export interface HeatmapStreaks {
  activeDays: number;
  totalDays: number;
  currentStreak: number;
  longestStreak: number;
}

const DAY_MS = 86_400_000;

function utcDayNumber(value: string): number {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return NaN;
  const timestamp = Date.parse(`${value}T00:00:00.000Z`);
  if (!Number.isFinite(timestamp) || new Date(timestamp).toISOString().slice(0, 10) !== value) return NaN;
  return timestamp / DAY_MS;
}

/**
 * Computes active days, current streak (counting from today, or yesterday if today has no activity yet),
 * and longest streak over a rolling 365-day window ending at `todayIso` (YYYY-MM-DD).
 */
export function computeHeatmapStreaks(
  data: ReadonlyArray<{ date: string; total_tokens: number }>,
  todayIso: string,
  windowDays = 365
): HeatmapStreaks {
  const totalDays = Number.isSafeInteger(windowDays) && windowDays > 0 ? windowDays : 0;
  const today = utcDayNumber(todayIso);
  if (!Number.isFinite(today) || !totalDays) {
    return { activeDays: 0, totalDays, currentStreak: 0, longestStreak: 0 };
  }
  const activeSet = new Set<number>();
  const start = today - (totalDays - 1);
  for (const row of data) {
    if (!Number.isFinite(row.total_tokens) || row.total_tokens <= 0 || typeof row.date !== 'string') continue;
    const day = utcDayNumber(row.date.slice(0, 10));
    if (day >= start && day <= today) activeSet.add(day);
  }

  let longest = 0;
  let current = 0;
  // Visit each streak from its first active day, even for very sparse windows.
  for (const day of activeSet) {
    if (activeSet.has(day - 1)) continue;
    let end = day;
    while (activeSet.has(end + 1)) end++;
    const length = end - day + 1;
    longest = Math.max(longest, length);
    if (end >= today - 1) current = length;
  }

  return {
    activeDays: activeSet.size,
    totalDays,
    currentStreak: current,
    longestStreak: longest,
  };
}

export interface BudgetProjection {
  remainingDays: number;
  projectedUsed: number | null;
  progressRatio: number;
}

/**
 * Estimates end-of-period usage via linear extrapolation once at least 5% of the period has elapsed.
 */
export function computeBudgetProjection(
  used: number,
  periodStartIso: string,
  periodEndIso: string,
  nowMs: number = Date.now()
): BudgetProjection {
  const startMs = Date.parse(periodStartIso);
  const endMs = Date.parse(periodEndIso);
  if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || !Number.isFinite(nowMs) || endMs <= startMs) {
    return { remainingDays: 0, projectedUsed: null, progressRatio: 0 };
  }
  const totalMs = endMs - startMs;
  const elapsedMs = Math.max(0, Math.min(totalMs, nowMs - startMs));
  const remainingDays = Math.ceil((totalMs - elapsedMs) / DAY_MS);
  const progressRatio = elapsedMs / totalMs;
  if (!Number.isFinite(used) || used <= 0 || progressRatio < 0.05) {
    return { remainingDays, projectedUsed: null, progressRatio };
  }
  const projectedUsed = used / progressRatio;
  return {
    remainingDays,
    projectedUsed: Number.isFinite(projectedUsed) ? projectedUsed : null,
    progressRatio,
  };
}
