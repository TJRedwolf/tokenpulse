export interface HeatmapStreaks {
  activeDays: number;
  totalDays: number;
  currentStreak: number;
  longestStreak: number;
}

function addDaysUTC(isoDate: string, delta: number): string {
  const parts = isoDate.split('-').map(Number);
  if (parts.length !== 3 || parts.some((n) => !Number.isFinite(n))) return isoDate;
  const d = new Date(Date.UTC(parts[0], parts[1] - 1, parts[2] + delta));
  return d.toISOString().slice(0, 10);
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
  if (!todayIso || windowDays <= 0) {
    return { activeDays: 0, totalDays: Math.max(0, windowDays), currentStreak: 0, longestStreak: 0 };
  }
  const activeSet = new Set<string>();
  const startIso = addDaysUTC(todayIso, -(windowDays - 1));
  for (const row of data) {
    const day = row.date.slice(0, 10);
    if (row.total_tokens > 0 && day >= startIso && day <= todayIso) {
      activeSet.add(day);
    }
  }

  let longest = 0;
  let running = 0;
  for (let i = 0; i < windowDays; i++) {
    const day = addDaysUTC(startIso, i);
    if (activeSet.has(day)) {
      running++;
      if (running > longest) longest = running;
    } else {
      running = 0;
    }
  }

  let current = 0;
  let cursor = activeSet.has(todayIso) ? todayIso : addDaysUTC(todayIso, -1);
  while (cursor >= startIso && activeSet.has(cursor)) {
    current++;
    cursor = addDaysUTC(cursor, -1);
  }

  return {
    activeDays: activeSet.size,
    totalDays: windowDays,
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
  if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || endMs <= startMs) {
    return { remainingDays: 0, projectedUsed: null, progressRatio: 0 };
  }
  const totalMs = endMs - startMs;
  const elapsedMs = Math.max(0, Math.min(totalMs, nowMs - startMs));
  const remainingMs = Math.max(0, endMs - nowMs);
  const remainingDays = Math.ceil(remainingMs / (24 * 60 * 60 * 1000));
  const progressRatio = elapsedMs / totalMs;
  if (used <= 0 || progressRatio < 0.05) {
    return { remainingDays, projectedUsed: null, progressRatio };
  }
  return {
    remainingDays,
    projectedUsed: used / progressRatio,
    progressRatio,
  };
}
