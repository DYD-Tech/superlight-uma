// UTC date helpers and chart-series bucketing. Days are "YYYY-MM-DD".
// Counting is not done here: values come from daily_summary snapshots
// (and today's live /v1/stats). A week/month point is the WAU/MAU already
// stored on a day (7-day / 30-day distinct count ending that day), never
// a sum of daily values.
//
// new_devices (devices first seen that day) is counted by the server from
// devices.first_day, so /v1/stats/history also returns days that have new
// devices but no saved summary yet; those rows carry new_devices with
// dau/wau/mau/total = 0. Such a row is not a real snapshot, so it is kept
// for the daily new-devices series but skipped when a week/month bucket
// falls back to "latest snapshot in the bucket". A real summary always has
// total > 0 once any device exists (and an all-zero summary carries no more
// information than a missing one), so "all four are 0" is a safe test.
// Older servers without new_devices: it is read as 0.

const DAY_MS = 86400000;

export function parseDay(day) {
  const [y, m, d] = day.split("-").map(Number);
  return Date.UTC(y, m - 1, d);
}

export function formatDay(ms) {
  const t = new Date(ms);
  const y = t.getUTCFullYear();
  const m = String(t.getUTCMonth() + 1).padStart(2, "0");
  const d = String(t.getUTCDate()).padStart(2, "0");
  return `${y}-${m}-${d}`;
}

export function utcToday(now = Date.now()) {
  return formatDay(now);
}

export function addDays(day, n) {
  return formatDay(parseDay(day) + n * DAY_MS);
}

export function daysBetween(a, b) {
  return Math.round((parseDay(b) - parseDay(a)) / DAY_MS);
}

export function shortDay(day) {
  const [, m, d] = day.split("-");
  return `${Number(m)}/${Number(d)}`;
}

// The chart and the daily table both show the last 30 days.
export function historyRangeDays() {
  return 30;
}

export function indexByDay(rows) {
  const map = new Map();
  for (const r of rows || []) {
    if (!r?.day) continue;
    const dau = r.dau ?? 0;
    const wau = r.wau ?? 0;
    const mau = r.mau ?? 0;
    const total = r.total ?? 0;
    map.set(r.day, {
      day: r.day,
      dau,
      wau,
      mau,
      total,
      new_devices: r.new_devices ?? 0,
      platforms: Array.isArray(r.platforms) ? r.platforms : null,
      snapshot: Boolean(dau || wau || mau || total),
    });
  }
  return map;
}

// Overwrite (or insert) today's live /v1/stats so the current bucket is
// not missing or stale before the hourly rollup runs.
export function mergeLive(byDay, live) {
  if (!live?.day) return byDay;
  byDay.set(live.day, {
    day: live.day,
    dau: live.dau ?? 0,
    wau: live.wau ?? 0,
    mau: live.mau ?? 0,
    total: live.total ?? 0,
    new_devices: live.new_devices ?? 0,
    platforms: Array.isArray(live.platforms) ? live.platforms : null,
    snapshot: true,
  });
  return byDay;
}

export function dailyTable(byDay, today, count = 30) {
  const rows = [];
  const start = addDays(today, -(count - 1));
  for (let d = start; d <= today; d = addDays(d, 1)) {
    const r = byDay.get(d);
    rows.push({
      day: d,
      tick: shortDay(d),
      label: d,
      dau: r?.dau ?? 0,
      wau: r?.wau ?? 0,
      mau: r?.mau ?? 0,
      total: r?.total ?? 0,
      new_devices: r?.new_devices ?? 0,
      platforms: r ? (r.platforms ?? null) : [],
    });
  }
  return rows;
}

export function buildDashboardSeries(historyDays, live, today) {
  const day = live?.day || today;
  const byDay = mergeLive(indexByDay(historyDays), live);
  const daily = dailyTable(byDay, day, 30);
  return { today: day, daily };
}
