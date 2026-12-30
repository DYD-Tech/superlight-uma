import assert from "node:assert/strict";
import {
  addDays,
  buildDashboardSeries,
  dailyTable,
  daysBetween,
  formatDay,
  historyRangeDays,
  indexByDay,
  mergeLive,
  parseDay,
  utcToday,
} from "../web/series.js";

function row(day, wau = 0, mau = 0, dau = 0, total = 0) {
  return { day, dau, wau, mau, total };
}

// --- date helpers (all UTC) ---
assert.equal(formatDay(parseDay("2026-11-27")), "2026-11-27");
assert.equal(addDays("2026-11-27", 1), "2026-11-28");
assert.equal(addDays("2026-12-31", 1), "2027-01-01");
assert.equal(daysBetween("2025-12-01", "2026-11-28"), 362);
assert.equal(utcToday(Date.UTC(2026, 10, 28, 23, 30)), "2026-11-28");
// Local-looking evening in a UTC+0 / UTC+8 TZ must still use UTC.
assert.equal(utcToday(Date.UTC(2026, 10, 28, 0, 30)), "2026-11-28");

// 2026-11-27 is a Friday; 2026-11-23 Mon .. 2026-11-29 Sun.
assert.equal(historyRangeDays(), 30);

// --- merge live overwrites today's rollup ---
const byDay = mergeLive(
  indexByDay([row("2026-11-27", 4, 4, 4, 4), row("2026-11-28", 4, 4, 4, 4)]),
  { day: "2026-11-28", dau: 5, wau: 5, mau: 5, total: 5 },
);
assert.equal(byDay.get("2026-11-28").dau, 5);
assert.equal(byDay.get("2026-11-27").dau, 4);

// --- daily 30-day window is fixed and zero-filled ---
const daily = dailyTable(byDay, "2026-11-28", 30);
assert.equal(daily.length, 30);
assert.equal(daily[0].day, "2026-10-30");
assert.equal(daily[0].dau, 0);
assert.equal(daily[daily.length - 2].day, "2026-11-27");
assert.equal(daily[daily.length - 2].dau, 4);
assert.equal(daily[daily.length - 1].day, "2026-11-28");
assert.equal(daily[daily.length - 1].dau, 5);
assert.equal(daily.filter((r) => r.dau === 0).length, 28);

// Full builder: 30 daily points, live today applied
const built = buildDashboardSeries(
  [row("2026-11-27", 4, 4, 4, 4)],
  { day: "2026-11-28", dau: 5, wau: 5, mau: 5, total: 5 },
  "2026-11-28",
);
assert.equal(built.daily.length, 30);
assert.equal(built.daily[29].total, 5);
// Axis must start on the first window day, not the first data day (11/27).
assert.equal(built.daily[0].day, "2026-10-30");
assert.equal(built.daily[0].dau, 0);

// --- new_devices (daily, first_day based) ---
// History rows from new servers: real summaries plus new_devices-only rows
// (days with first-seen devices but no saved summary).
const nd = buildDashboardSeries(
  [
    { day: "2026-11-01", dau: 0, wau: 0, mau: 0, total: 0, new_devices: 3 }, // before the 30-day window
    { day: "2026-11-10", dau: 0, wau: 0, mau: 0, total: 0, new_devices: 2 }, // no summary row
    { day: "2026-11-15", dau: 4, wau: 6, mau: 7, total: 7, new_devices: 1 },
    { day: "2026-11-20", dau: 3, wau: 6, mau: 8, total: 8 }, // old server: no new_devices
  ],
  { day: "2026-11-28", dau: 5, wau: 5, mau: 9, total: 10, new_devices: 2 },
  "2026-11-28",
);
assert.equal(nd.daily.length, 30);
assert.equal(nd.daily[0].day, "2026-10-30");
assert.equal(nd.daily[0].new_devices, 0);
const ndBy = Object.fromEntries(nd.daily.map((r) => [r.day, r]));
assert.equal(ndBy["2026-11-01"].new_devices, 3);
assert.equal(ndBy["2026-11-10"].new_devices, 2);
assert.equal(ndBy["2026-11-10"].dau, 0);
assert.equal(ndBy["2026-11-15"].new_devices, 1);
assert.equal(ndBy["2026-11-20"].new_devices, 0); // missing field → 0
assert.equal(ndBy["2026-11-21"].new_devices, 0); // empty day → 0
assert.equal(nd.daily[29].new_devices, 2); // today from live /v1/stats

// Old server rows (no new_devices) still work and read as 0.
const oldMap = indexByDay([row("2026-11-27", 4, 4, 4, 4)]);
assert.equal(oldMap.get("2026-11-27").new_devices, 0);
assert.equal(mergeLive(new Map(), { day: "2026-11-28", dau: 1 }).get("2026-11-28").new_devices, 0);


// --- per-platform chart points ---
{
  const A = (dau, wau, mau, total = mau, nd = 0) => ({ platform: "android", dau, wau, mau, total, new_devices: nd });
  const W = (dau, wau, mau, total = mau, nd = 0) => ({ platform: "windows", dau, wau, mau, total, new_devices: nd });
  const b = buildDashboardSeries(
    [
      { day: "2026-11-20", dau: 3, wau: 5, mau: 7, total: 7, new_devices: 1, platforms: [A(2, 3, 4, 4, 1), W(1, 2, 3)] },
      { day: "2026-11-27", dau: 5, wau: 6, mau: 8, total: 8, new_devices: 0, platforms: [A(3, 4, 5), W(2, 2, 3)] },
    ],
    { day: "2026-12-02", dau: 4, wau: 5, mau: 9, total: 9, new_devices: 0, platforms: [A(2, 3, 5), W(2, 2, 4)] },
    "2026-12-02",
  );
  const day = (d) => b.daily.find((r) => r.day === d);
  assert.deepEqual(day("2026-11-27").platforms.map((p) => p.dau), [3, 2]);
  assert.deepEqual(day("2026-12-02").platforms.map((p) => p.mau), [5, 4]); // live today
  assert.deepEqual(day("2026-11-25").platforms, []); // missing day -> zero
  for (const [rows, key] of [[b.daily, "dau"], [b.daily, "wau"], [b.daily, "mau"], [b.daily, "total"], [b.daily, "new_devices"]]) {
    for (const r of rows) {
      assert.equal(r.platforms.reduce((sum, p) => sum + p[key], 0), r[key], key + " " + r.day);
    }
  }
}

console.log("series tests ok");
