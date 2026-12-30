package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/DYD-Tech/superlight-uma/internal/store"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func day(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse(store.DayLayout, s)
	if err != nil {
		t.Fatal(err)
	}
	return d.Add(12 * time.Hour)
}

func hb(t *testing.T, s *Store, app, dev, d string) {
	t.Helper()
	if err := s.RecordHeartbeat(context.Background(), store.Heartbeat{AppID: app, DeviceID: dev, At: day(t, d)}); err != nil {
		t.Fatal(err)
	}
}

func TestStatsWindows(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	// d1 active today (twice), d2 3 days ago, d3 20 days ago, d4 40 days ago.
	hb(t, s, "app", "d1", "2026-03-31")
	hb(t, s, "app", "d1", "2026-03-31")
	hb(t, s, "app", "d2", "2026-03-28")
	hb(t, s, "app", "d3", "2026-03-11")
	hb(t, s, "app", "d4", "2026-02-19")
	hb(t, s, "other", "d1", "2026-03-31")

	got, err := s.Stats(ctx, "app", "2026-03-31")
	if err != nil {
		t.Fatal(err)
	}
	want := store.Stats{AppID: "app", Day: "2026-03-31", DAU: 1, WAU: 2, MAU: 3, Total: 4, NewDevices: 1}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}

	// Total as of an earlier day only counts devices first seen by then.
	got, _ = s.Stats(ctx, "app", "2026-03-01")
	if got.Total != 1 || got.DAU != 0 || got.MAU != 1 {
		t.Fatalf("historic stats: %+v", got)
	}
}

func TestRollupHistoryPrune(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	hb(t, s, "app", "d1", "2026-01-01")
	hb(t, s, "app", "d1", "2026-01-02")
	hb(t, s, "app", "d2", "2026-01-02")
	for _, d := range []string{"2026-01-01", "2026-01-02"} {
		if _, err := s.Rollup(ctx, "app", d); err != nil {
			t.Fatal(err)
		}
	}
	// Re-rollup is idempotent (upsert).
	if _, err := s.Rollup(ctx, "app", "2026-01-02"); err != nil {
		t.Fatal(err)
	}
	h, err := s.History(ctx, "app", "2026-01-01")
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 2 || h[0].Day != "2026-01-01" || h[1].DAU != 2 || h[1].Total != 2 {
		t.Fatalf("history: %+v", h)
	}

	n, err := s.PruneActivity(ctx, "2026-01-02")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("pruned %d rows, want 1", n)
	}
	// Summaries and device totals survive pruning.
	h, _ = s.History(ctx, "app", "2000-01-01")
	if len(h) != 2 {
		t.Fatalf("history after prune: %+v", h)
	}
	st, _ := s.Stats(ctx, "app", "2026-01-02")
	if st.Total != 2 || st.DAU != 2 {
		t.Fatalf("stats after prune: %+v", st)
	}
}

func TestDeviceMetadataKeptWhenOmitted(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	at := day(t, "2026-05-01")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.RecordHeartbeat(ctx, store.Heartbeat{AppID: "a", DeviceID: "d", Version: "1.0", Platform: "mac", At: at}))
	must(s.RecordHeartbeat(ctx, store.Heartbeat{AppID: "a", DeviceID: "d", At: at.Add(time.Hour)}))
	var v, p string
	var first, last int64
	must(s.db.QueryRow(`SELECT version, platform, first_seen, last_seen FROM devices`).Scan(&v, &p, &first, &last))
	if v != "1.0" || p != "mac" || first != at.Unix() || last != at.Add(time.Hour).Unix() {
		t.Fatalf("device row: %s %s %d %d", v, p, first, last)
	}
}

func hbMeta(t *testing.T, s *Store, app, dev, d, version, platform string) {
	t.Helper()
	if err := s.RecordHeartbeat(context.Background(), store.Heartbeat{
		AppID: app, DeviceID: dev, Version: version, Platform: platform, At: day(t, d),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRawHeartbeatLog(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	// Same device, same day, two versions; another device without metadata;
	// an old report that will fall outside activity retention.
	hbMeta(t, s, "app", "d1", "2026-04-10", "1.0", "windows")
	hbMeta(t, s, "app", "d1", "2026-04-10", "1.1", "windows")
	hbMeta(t, s, "app", "d2", "2026-04-10", "", "")
	hbMeta(t, s, "app", "d3", "2026-01-01", "0.9", "android")
	hbMeta(t, s, "other", "d1", "2026-04-10", "2.0", "mac")

	raw, err := s.RawHeartbeats(ctx, "app")
	if err != nil {
		t.Fatal(err)
	}
	at := day(t, "2026-04-10").Unix()
	want := []RawHeartbeat{
		{At: at, AppID: "app", DeviceID: "d1", Version: "1.0", Platform: "windows"},
		{At: at, AppID: "app", DeviceID: "d1", Version: "1.1", Platform: "windows"},
		{At: at, AppID: "app", DeviceID: "d2"},
		{At: day(t, "2026-01-01").Unix(), AppID: "app", DeviceID: "d3", Version: "0.9", Platform: "android"},
	}
	if len(raw) != len(want) {
		t.Fatalf("raw: %+v", raw)
	}
	for i := range want {
		want[i].ID = raw[i].ID
		if raw[i] != want[i] {
			t.Errorf("raw[%d] = %+v want %+v", i, raw[i], want[i])
		}
	}
	if all, _ := s.RawHeartbeats(ctx, ""); len(all) != 5 {
		t.Fatalf("all apps: %d rows", len(all))
	}

	// Activity is still deduplicated per device per day.
	var act int64
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM daily_activity WHERE app_id='app' AND day='2026-04-10'`).Scan(&act); err != nil {
		t.Fatal(err)
	}
	if act != 2 {
		t.Fatalf("activity rows: %d", act)
	}
	st, _ := s.Stats(ctx, "app", "2026-04-10")
	if st.DAU != 2 || st.Total != 3 || st.NewDevices != 2 {
		t.Fatalf("stats: %+v", st)
	}

	// Pruning activity never touches the raw log.
	if _, err := s.PruneActivity(ctx, "2026-04-01"); err != nil {
		t.Fatal(err)
	}
	if after, _ := s.RawHeartbeats(ctx, "app"); len(after) != 4 {
		t.Fatalf("raw rows after prune: %d", len(after))
	}
}

func TestPlatformBreakdownAndFilter(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	// today: w1 (windows), a1 (android), e1 (empty platform)
	// 3 days ago: w2 (windows) — in WAU
	// 20 days ago: w3 (windows) — in MAU only
	// 40 days ago: w4 (windows) — total only
	// other app must not leak in
	hbMeta(t, s, "app", "w1", "2026-03-31", "1.0", "windows")
	hbMeta(t, s, "app", "w1", "2026-03-31", "1.0", "windows") // same device, same day
	hbMeta(t, s, "app", "a1", "2026-03-31", "1.0", "android")
	hbMeta(t, s, "app", "e1", "2026-03-31", "", "")
	hbMeta(t, s, "app", "w2", "2026-03-28", "1.0", "windows")
	hbMeta(t, s, "app", "w3", "2026-03-11", "1.0", "windows")
	hbMeta(t, s, "app", "w4", "2026-02-19", "1.0", "windows")
	hbMeta(t, s, "other", "w1", "2026-03-31", "1.0", "windows")

	got, err := s.Stats(ctx, "app", "2026-03-31")
	if err != nil {
		t.Fatal(err)
	}
	if want := (store.Stats{AppID: "app", Day: "2026-03-31", DAU: 3, WAU: 4, MAU: 5, Total: 6, NewDevices: 3}); got != want {
		t.Fatalf("overall: got %+v want %+v", got, want)
	}

	plats, err := s.PlatformBreakdown(ctx, "app", "2026-03-31")
	if err != nil {
		t.Fatal(err)
	}
	wantPlats := []store.PlatformStat{
		{Platform: "windows", DAU: 1, WAU: 2, MAU: 3, Total: 4, NewDevices: 1},
		{Platform: "", DAU: 1, WAU: 1, MAU: 1, Total: 1, NewDevices: 1},
		{Platform: "android", DAU: 1, WAU: 1, MAU: 1, Total: 1, NewDevices: 1},
	}
	if len(plats) != len(wantPlats) {
		t.Fatalf("platforms: %+v", plats)
	}
	for i, want := range wantPlats {
		if plats[i] != want {
			t.Fatalf("platforms[%d]: got %+v want %+v\nall: %+v", i, plats[i], want, plats)
		}
	}

	win, err := s.StatsByPlatform(ctx, "app", "2026-03-31", "windows")
	if err != nil {
		t.Fatal(err)
	}
	if want := (store.Stats{AppID: "app", Day: "2026-03-31", DAU: 1, WAU: 2, MAU: 3, Total: 4, NewDevices: 1}); win != want {
		t.Fatalf("windows: got %+v want %+v", win, want)
	}
	empty, err := s.StatsByPlatform(ctx, "app", "2026-03-31", "")
	if err != nil {
		t.Fatal(err)
	}
	if want := (store.Stats{AppID: "app", Day: "2026-03-31", DAU: 1, WAU: 1, MAU: 1, Total: 1, NewDevices: 1}); empty != want {
		t.Fatalf("empty platform: got %+v want %+v", empty, want)
	}
	none, err := s.StatsByPlatform(ctx, "app", "2026-03-31", "linux")
	if err != nil {
		t.Fatal(err)
	}
	if want := (store.Stats{AppID: "app", Day: "2026-03-31", DAU: 0, WAU: 0, MAU: 0, Total: 0}); none != want {
		t.Fatalf("unknown platform: got %+v want %+v", none, want)
	}

	// Historic day only counts devices first seen by then (w4).
	early, err := s.PlatformBreakdown(ctx, "app", "2026-03-01")
	if err != nil {
		t.Fatal(err)
	}
	if len(early) != 1 || early[0] != (store.PlatformStat{Platform: "windows", DAU: 0, WAU: 0, MAU: 1, Total: 1}) {
		t.Fatalf("historic breakdown: %+v", early)
	}
}

func TestRollupPlatformHistory(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	hbMeta(t, s, "app", "w1", "2026-01-01", "1.0", "windows")
	hbMeta(t, s, "app", "a1", "2026-01-02", "1.0", "android")
	hbMeta(t, s, "app", "w1", "2026-01-02", "1.0", "windows")
	hbMeta(t, s, "app", "e1", "2026-01-02", "", "")
	for _, d := range []string{"2026-01-01", "2026-01-02"} {
		if _, err := s.Rollup(ctx, "app", d); err != nil {
			t.Fatal(err)
		}
	}
	// Re-rollup is idempotent and replaces per-platform rows.
	if _, err := s.Rollup(ctx, "app", "2026-01-02"); err != nil {
		t.Fatal(err)
	}

	h, err := s.History(ctx, "app", "2026-01-01")
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 2 || h[0].DAU != 1 || h[1].DAU != 3 || h[1].Total != 3 {
		t.Fatalf("overall history: %+v", h)
	}

	win, err := s.HistoryByPlatform(ctx, "app", "2026-01-01", "windows")
	if err != nil {
		t.Fatal(err)
	}
	if len(win) != 2 || win[0] != (store.Stats{AppID: "app", Day: "2026-01-01", DAU: 1, WAU: 1, MAU: 1, Total: 1, NewDevices: 1}) {
		t.Fatalf("windows day1: %+v", win)
	}
	if win[1] != (store.Stats{AppID: "app", Day: "2026-01-02", DAU: 1, WAU: 1, MAU: 1, Total: 1}) {
		t.Fatalf("windows day2: %+v", win)
	}

	andH, err := s.HistoryByPlatform(ctx, "app", "2026-01-01", "android")
	if err != nil {
		t.Fatal(err)
	}
	// android first appears on 2026-01-02, so only one summary row.
	if len(andH) != 1 || andH[0] != (store.Stats{AppID: "app", Day: "2026-01-02", DAU: 1, WAU: 1, MAU: 1, Total: 1, NewDevices: 1}) {
		t.Fatalf("android history: %+v", andH)
	}

	empty, err := s.HistoryByPlatform(ctx, "app", "2026-01-01", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 1 || empty[0].Day != "2026-01-02" || empty[0].DAU != 1 || empty[0].Total != 1 {
		t.Fatalf("empty platform history: %+v", empty)
	}

	none, err := s.HistoryByPlatform(ctx, "app", "2026-01-01", "linux")
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Fatalf("unknown platform history: %+v", none)
	}

	// A later heartbeat that fills in a previously empty platform is reflected after re-rollup.
	hbMeta(t, s, "app", "e1", "2026-01-02", "", "linux")
	if _, err := s.Rollup(ctx, "app", "2026-01-02"); err != nil {
		t.Fatal(err)
	}
	empty, _ = s.HistoryByPlatform(ctx, "app", "2026-01-01", "")
	if len(empty) != 0 {
		t.Fatalf("empty platform should be gone after update: %+v", empty)
	}
	linux, err := s.HistoryByPlatform(ctx, "app", "2026-01-01", "linux")
	if err != nil {
		t.Fatal(err)
	}
	if len(linux) != 1 || linux[0].DAU != 1 || linux[0].Total != 1 {
		t.Fatalf("linux history after update: %+v", linux)
	}
}

func TestNewDevices(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	// 2026-04-01: w1 (windows), a1 (android). 2026-04-03: w2 (windows), e1 (no platform).
	// 2026-04-05: w1 again (not new), a2 (android). Nothing is rolled up yet.
	hbMeta(t, s, "app", "w1", "2026-04-01", "1.0", "windows")
	hbMeta(t, s, "app", "a1", "2026-04-01", "1.0", "android")
	hbMeta(t, s, "app", "w2", "2026-04-03", "1.0", "windows")
	hbMeta(t, s, "app", "e1", "2026-04-03", "", "")
	hbMeta(t, s, "app", "w1", "2026-04-05", "1.0", "windows")
	hbMeta(t, s, "app", "a2", "2026-04-05", "1.0", "android")
	hbMeta(t, s, "other", "x1", "2026-04-05", "1.0", "windows")

	// Live stats: only devices whose first_day is the day.
	for _, c := range []struct {
		day      string
		platform *string
		want     int64
	}{
		{"2026-04-01", nil, 2},
		{"2026-04-02", nil, 0},
		{"2026-04-03", nil, 2},
		{"2026-04-05", nil, 1},
		{"2026-04-03", ptr("windows"), 1},
		{"2026-04-03", ptr(""), 1},
		{"2026-04-05", ptr("windows"), 0},
		{"2026-04-05", ptr("android"), 1},
	} {
		var st store.Stats
		var err error
		if c.platform == nil {
			st, err = s.Stats(ctx, "app", c.day)
		} else {
			st, err = s.StatsByPlatform(ctx, "app", c.day, *c.platform)
		}
		if err != nil {
			t.Fatal(err)
		}
		if st.NewDevices != c.want {
			t.Errorf("new_devices %s platform=%v: got %d want %d", c.day, c.platform, st.NewDevices, c.want)
		}
	}
	plats, err := s.PlatformBreakdown(ctx, "app", "2026-04-05")
	if err != nil {
		t.Fatal(err)
	}
	gotNew := map[string]int64{}
	for _, p := range plats {
		gotNew[p.Platform] = p.NewDevices
	}
	if gotNew["android"] != 1 || gotNew["windows"] != 0 || gotNew[""] != 0 || len(gotNew) != 3 {
		t.Fatalf("breakdown new_devices: %+v", plats)
	}

	// History with no summaries at all: every first_day appears with only new_devices.
	h, err := s.History(ctx, "app", "2026-04-01")
	if err != nil {
		t.Fatal(err)
	}
	want := []store.Stats{
		{AppID: "app", Day: "2026-04-01", NewDevices: 2},
		{AppID: "app", Day: "2026-04-03", NewDevices: 2},
		{AppID: "app", Day: "2026-04-05", NewDevices: 1},
	}
	if len(h) != len(want) {
		t.Fatalf("history: %+v", h)
	}
	for i := range want {
		if h[i] != want[i] {
			t.Fatalf("history[%d]: got %+v want %+v", i, h[i], want[i])
		}
	}
	// since is respected.
	if h, _ := s.History(ctx, "app", "2026-04-02"); len(h) != 2 || h[0].Day != "2026-04-03" {
		t.Fatalf("history since: %+v", h)
	}

	// Roll up only 04-05: that row gets real metrics, the others keep new_devices.
	if _, err := s.Rollup(ctx, "app", "2026-04-05"); err != nil {
		t.Fatal(err)
	}
	h, _ = s.History(ctx, "app", "2026-04-01")
	if len(h) != 3 || h[2] != (store.Stats{AppID: "app", Day: "2026-04-05", DAU: 2, WAU: 5, MAU: 5, Total: 5, NewDevices: 1}) || h[0].NewDevices != 2 {
		t.Fatalf("history after partial rollup: %+v", h)
	}
	// A summarised day with zero new devices still appears.
	if _, err := s.Rollup(ctx, "app", "2026-04-04"); err != nil {
		t.Fatal(err)
	}
	h, _ = s.History(ctx, "app", "2026-04-04")
	if len(h) != 2 || h[0] != (store.Stats{AppID: "app", Day: "2026-04-04", DAU: 0, WAU: 4, MAU: 4, Total: 4, NewDevices: 0}) {
		t.Fatalf("history zero-new day: %+v", h)
	}

	wh, err := s.HistoryByPlatform(ctx, "app", "2026-04-01", "windows")
	if err != nil {
		t.Fatal(err)
	}
	wantW := []store.Stats{
		{AppID: "app", Day: "2026-04-01", NewDevices: 1},
		{AppID: "app", Day: "2026-04-03", NewDevices: 1},
		{AppID: "app", Day: "2026-04-04", DAU: 0, WAU: 2, MAU: 2, Total: 2, NewDevices: 0},
		{AppID: "app", Day: "2026-04-05", DAU: 1, WAU: 2, MAU: 2, Total: 2, NewDevices: 0},
	}
	if len(wh) != len(wantW) {
		t.Fatalf("windows history: %+v", wh)
	}
	for i := range wantW {
		if wh[i] != wantW[i] {
			t.Fatalf("windows history[%d]: got %+v want %+v", i, wh[i], wantW[i])
		}
	}
	eh, _ := s.HistoryByPlatform(ctx, "app", "2026-04-01", "")
	if len(eh) != 3 || eh[0] != (store.Stats{AppID: "app", Day: "2026-04-03", NewDevices: 1}) {
		t.Fatalf("empty platform history: %+v", eh)
	}

	// Rollup persists new_devices in both summary tables.
	var n int64
	if err := s.db.QueryRow(`SELECT new_devices FROM daily_summary WHERE app_id = 'app' AND day = '2026-04-05'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("daily_summary.new_devices = %d, %v", n, err)
	}
	if err := s.db.QueryRow(`SELECT new_devices FROM daily_platform_summary WHERE app_id = 'app' AND day = '2026-04-05' AND platform = 'android'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("daily_platform_summary.new_devices = %d, %v", n, err)
	}
}

func ptr(s string) *string { return &s }

// A database created before new_devices existed is migrated in place and
// its existing summary rows are backfilled from devices.first_day.
func TestMigrateAddsNewDevices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE devices (app_id TEXT NOT NULL, device_id TEXT NOT NULL, first_seen INTEGER NOT NULL,
			last_seen INTEGER NOT NULL, first_day TEXT NOT NULL, version TEXT NOT NULL DEFAULT '',
			platform TEXT NOT NULL DEFAULT '', PRIMARY KEY (app_id, device_id)) WITHOUT ROWID`,
		`CREATE TABLE daily_summary (app_id TEXT NOT NULL, day TEXT NOT NULL, dau INTEGER NOT NULL,
			wau INTEGER NOT NULL, mau INTEGER NOT NULL, total INTEGER NOT NULL, updated_at INTEGER NOT NULL,
			PRIMARY KEY (app_id, day)) WITHOUT ROWID`,
		`CREATE TABLE daily_platform_summary (app_id TEXT NOT NULL, day TEXT NOT NULL, platform TEXT NOT NULL,
			dau INTEGER NOT NULL, wau INTEGER NOT NULL, mau INTEGER NOT NULL, total INTEGER NOT NULL,
			updated_at INTEGER NOT NULL, PRIMARY KEY (app_id, day, platform)) WITHOUT ROWID`,
		`INSERT INTO devices VALUES ('app','d1',0,0,'2026-02-01','','mac'), ('app','d2',0,0,'2026-02-01','',''),
			('app','d3',0,0,'2026-02-02','','mac')`,
		`INSERT INTO daily_summary VALUES ('app','2026-02-01',2,2,2,2,0), ('app','2026-02-02',1,3,3,3,0)`,
		`INSERT INTO daily_platform_summary VALUES ('app','2026-02-01','mac',1,1,1,1,0), ('app','2026-02-01','',1,1,1,1,0)`,
	} {
		if _, err := old.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	old.Close()

	for i := 0; i < 2; i++ { // second Open must be a no-op
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		var a, b, c int64
		if err := s.db.QueryRow(`SELECT
			(SELECT new_devices FROM daily_summary WHERE day = '2026-02-01'),
			(SELECT new_devices FROM daily_summary WHERE day = '2026-02-02'),
			(SELECT new_devices FROM daily_platform_summary WHERE day = '2026-02-01' AND platform = 'mac')`).Scan(&a, &b, &c); err != nil {
			t.Fatal(err)
		}
		if a != 2 || b != 1 || c != 1 {
			t.Fatalf("open %d backfill: %d %d %d", i, a, b, c)
		}
		h, err := s.History(context.Background(), "app", "2026-01-01")
		if err != nil {
			t.Fatal(err)
		}
		if len(h) != 2 || h[0].NewDevices != 2 || h[0].DAU != 2 || h[1].NewDevices != 1 || h[1].Total != 3 {
			t.Fatalf("open %d history: %+v", i, h)
		}
		// The raw log table is added empty: nothing is synthesized from devices.
		raw, err := s.RawHeartbeats(context.Background(), "")
		if err != nil {
			t.Fatalf("open %d raw: %v", i, err)
		}
		if len(raw) != i {
			t.Fatalf("open %d raw rows: %d", i, len(raw))
		}
		if i == 0 {
			hbMeta(t, s, "app", "d1", "2026-02-03", "1.0", "mac")
		}
		s.Close()
	}
}

func sumVersions(vs []store.VersionStat) store.Stats {
	var s store.Stats
	for _, v := range vs {
		s.DAU += v.DAU
		s.WAU += v.WAU
		s.MAU += v.MAU
		s.Total += v.Total
		s.NewDevices += v.NewDevices
	}
	return s
}

func TestVersionBreakdown(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	const today = "2026-03-31"
	// u1: first seen 40 days ago on 1.0, upgraded today to 1.1 -> counted as 1.1.
	// u2: today, new, 1.1 android.
	// u3: 3 days ago 1.0 windows, then a heartbeat without version -> stays 1.0.
	// u4: 20 days ago, no version ever (MAU only).
	// u5: 40 days ago 1.0 (total only).
	// other app never leaks in.
	hbMeta(t, s, "app", "u1", "2026-02-19", "1.0", "windows")
	hbMeta(t, s, "app", "u1", today, "1.1", "windows")
	hbMeta(t, s, "app", "u2", today, "1.1", "android")
	hbMeta(t, s, "app", "u3", "2026-03-28", "1.0", "windows")
	hbMeta(t, s, "app", "u3", "2026-03-29", "", "")
	hbMeta(t, s, "app", "u4", "2026-03-11", "", "windows")
	hbMeta(t, s, "app", "u5", "2026-02-19", "1.0", "")
	hbMeta(t, s, "other", "u1", today, "9.9", "windows")

	vers, err := s.VersionBreakdown(ctx, "app", today, "", false)
	if err != nil {
		t.Fatal(err)
	}
	want := []store.VersionStat{
		{Version: "1.0", DAU: 0, WAU: 1, MAU: 1, Total: 2, NewDevices: 0},
		{Version: "1.1", DAU: 2, WAU: 2, MAU: 2, Total: 2, NewDevices: 1},
		{Version: "", DAU: 0, WAU: 0, MAU: 1, Total: 1, NewDevices: 0},
	}
	if len(vers) != len(want) {
		t.Fatalf("versions: %+v", vers)
	}
	for i := range want {
		if vers[i] != want[i] {
			t.Fatalf("versions[%d]: got %+v want %+v", i, vers[i], want[i])
		}
	}
	st, err := s.Stats(ctx, "app", today)
	if err != nil {
		t.Fatal(err)
	}
	sum := sumVersions(vers)
	if sum.DAU != st.DAU || sum.WAU != st.WAU || sum.MAU != st.MAU || sum.Total != st.Total || sum.NewDevices != st.NewDevices {
		t.Fatalf("sum %+v != stats %+v", sum, st)
	}

	for _, plat := range []string{"windows", "android", "", "linux"} {
		vers, err := s.VersionBreakdown(ctx, "app", today, plat, true)
		if err != nil {
			t.Fatal(err)
		}
		st, err := s.StatsByPlatform(ctx, "app", today, plat)
		if err != nil {
			t.Fatal(err)
		}
		sum := sumVersions(vers)
		if sum.DAU != st.DAU || sum.WAU != st.WAU || sum.MAU != st.MAU || sum.Total != st.Total || sum.NewDevices != st.NewDevices {
			t.Fatalf("platform %q: sum %+v != stats %+v", plat, sum, st)
		}
	}
	win, _ := s.VersionBreakdown(ctx, "app", today, "windows", true)
	wantWin := []store.VersionStat{
		{Version: "", DAU: 0, WAU: 0, MAU: 1, Total: 1, NewDevices: 0},
		{Version: "1.0", DAU: 0, WAU: 1, MAU: 1, Total: 1, NewDevices: 0},
		{Version: "1.1", DAU: 1, WAU: 1, MAU: 1, Total: 1, NewDevices: 0},
	}
	if len(win) != len(wantWin) {
		t.Fatalf("windows versions: %+v", win)
	}
	for i := range wantWin {
		if win[i] != wantWin[i] {
			t.Fatalf("windows versions[%d]: got %+v want %+v", i, win[i], wantWin[i])
		}
	}
	empty, _ := s.VersionBreakdown(ctx, "app", today, "", true)
	if len(empty) != 1 || empty[0] != (store.VersionStat{Version: "1.0", Total: 1}) {
		t.Fatalf("empty-platform versions: %+v", empty)
	}
	none, _ := s.VersionBreakdown(ctx, "app", today, "linux", true)
	if none == nil || len(none) != 0 {
		t.Fatalf("linux versions should be empty slice: %#v", none)
	}
	if _, err := s.VersionBreakdown(ctx, "app", "bad", "", false); err == nil {
		t.Fatal("expected bad day error")
	}
}

func TestCountryStoredAndKept(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	at := day(t, "2026-05-01")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.RecordHeartbeat(ctx, store.Heartbeat{AppID: "a", DeviceID: "d", Platform: "android", Country: "GB", At: at}))
	// A later heartbeat whose country could not be resolved must not wipe GB.
	must(s.RecordHeartbeat(ctx, store.Heartbeat{AppID: "a", DeviceID: "d", At: at.Add(time.Hour)}))
	var c string
	must(s.db.QueryRow(`SELECT country FROM devices`).Scan(&c))
	if c != "GB" {
		t.Fatalf("device country after empty: %q", c)
	}
	// A device first seen without a country gets it on a later heartbeat.
	must(s.RecordHeartbeat(ctx, store.Heartbeat{AppID: "a", DeviceID: "e", At: at}))
	must(s.RecordHeartbeat(ctx, store.Heartbeat{AppID: "a", DeviceID: "e", Country: "JP", At: at.Add(time.Hour)}))
	must(s.db.QueryRow(`SELECT country FROM devices WHERE device_id = 'e'`).Scan(&c))
	if c != "JP" {
		t.Fatalf("device e country: %q", c)
	}
	// Travel: latest resolved country wins.
	must(s.RecordHeartbeat(ctx, store.Heartbeat{AppID: "a", DeviceID: "d", Country: "US", At: at.Add(2 * time.Hour)}))
	must(s.db.QueryRow(`SELECT country FROM devices WHERE device_id = 'd'`).Scan(&c))
	if c != "US" {
		t.Fatalf("device d country after move: %q", c)
	}
	raw, err := s.RawHeartbeats(ctx, "a")
	must(err)
	want := []string{"GB", "", "", "JP", "US"}
	if len(raw) != len(want) {
		t.Fatalf("raw rows: %+v", raw)
	}
	for i := range want {
		if raw[i].Country != want[i] {
			t.Errorf("raw[%d].Country = %q, want %q", i, raw[i].Country, want[i])
		}
	}

	all, err := s.CountryBreakdown(ctx, "a", "2026-05-01", "", false)
	must(err)
	if len(all) != 2 {
		t.Fatalf("countries: %+v", all)
	}
}

func TestCountryBreakdown(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	rec := func(dev, d, platform, country string) {
		t.Helper()
		if err := s.RecordHeartbeat(ctx, store.Heartbeat{AppID: "a", DeviceID: dev, Platform: platform, Country: country, At: day(t, d)}); err != nil {
			t.Fatal(err)
		}
	}
	rec("d1", "2026-05-01", "android", "CN")
	rec("d2", "2026-05-01", "windows", "CN")
	rec("d3", "2026-04-10", "android", "US")
	rec("d3", "2026-05-01", "android", "")
	rec("d4", "2026-05-01", "android", "")

	got, err := s.CountryBreakdown(ctx, "a", "2026-05-01", "", false)
	if err != nil {
		t.Fatal(err)
	}
	// d3 was last resolved to US on 04-10; its unresolved heartbeat on 05-01 keeps US.
	var sum store.Stats
	for _, c := range got {
		sum.DAU += c.DAU
		sum.WAU += c.WAU
		sum.MAU += c.MAU
		sum.Total += c.Total
		sum.NewDevices += c.NewDevices
	}
	st, _ := s.Stats(ctx, "a", "2026-05-01")
	if sum.DAU != st.DAU || sum.WAU != st.WAU || sum.MAU != st.MAU || sum.Total != st.Total || sum.NewDevices != st.NewDevices {
		t.Fatalf("country sums %+v != stats %+v", sum, st)
	}
	names := map[string]int64{}
	for _, c := range got {
		names[c.Country] = c.Total
	}
	if names["CN"] != 2 || names["US"] != 1 || names[""] != 1 || len(got) != 3 {
		t.Fatalf("countries: %+v", got)
	}
	if got[0].Country != "CN" {
		t.Fatalf("order: %+v", got)
	}

	win, err := s.CountryBreakdown(ctx, "a", "2026-05-01", "windows", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(win) != 1 || win[0].Country != "CN" || win[0].Total != 1 {
		t.Fatalf("windows countries: %+v", win)
	}
}

func TestMigrateAddsCountry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE devices (app_id TEXT NOT NULL, device_id TEXT NOT NULL, first_seen INTEGER NOT NULL,
			last_seen INTEGER NOT NULL, first_day TEXT NOT NULL, version TEXT NOT NULL DEFAULT '',
			platform TEXT NOT NULL DEFAULT '', PRIMARY KEY (app_id, device_id)) WITHOUT ROWID`,
		`CREATE TABLE heartbeats (id INTEGER PRIMARY KEY AUTOINCREMENT, at INTEGER NOT NULL, app_id TEXT NOT NULL,
			device_id TEXT NOT NULL, version TEXT NOT NULL DEFAULT '', platform TEXT NOT NULL DEFAULT '')`,
		`INSERT INTO devices VALUES ('app','d1',0,0,'2026-02-01','1.0','mac')`,
		`INSERT INTO heartbeats (at, app_id, device_id, version, platform) VALUES (1, 'app', 'd1', '1.0', 'mac')`,
	} {
		if _, err := old.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	old.Close()

	for i := 0; i < 2; i++ { // second Open must be a no-op
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{"devices", "heartbeats"} {
			has, err := hasColumn(s.db, table, "country")
			if err != nil || !has {
				t.Fatalf("open %d: %s.country missing (%v)", i, table, err)
			}
		}
		var nd, nh int64
		var cd, ch string
		if err := s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM devices), (SELECT COUNT(*) FROM heartbeats),
			(SELECT country FROM devices), (SELECT country FROM heartbeats)`).Scan(&nd, &nh, &cd, &ch); err != nil {
			t.Fatal(err)
		}
		if nd != 1 || nh != 1 || cd != "" || ch != "" {
			t.Fatalf("open %d: rows %d %d countries %q %q", i, nd, nh, cd, ch)
		}
		s.Close()
	}
}

func TestPlatformCountryBreakdownAndDeviceList(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	rec := func(dev, d, platform, country string) {
		t.Helper()
		if err := s.RecordHeartbeat(ctx, store.Heartbeat{AppID: "a", DeviceID: dev, Platform: platform, Country: country, Version: "1", At: day(t, d)}); err != nil {
			t.Fatal(err)
		}
	}
	const today = "2026-05-20"
	rec("d1", "2026-05-20", "android", "GB") // today, new
	rec("d2", "2026-05-18", "android", "GB") // within 7d
	rec("d3", "2026-05-01", "android", "")   // within 30d
	rec("d4", "2026-03-01", "android", "US") // older
	rec("d5", "2026-05-20", "windows", "GB") // today, new
	rec("d6", "2026-05-15", "windows", "CN")
	rec("d7", "2026-04-25", "windows", "")
	rec("d8", "2026-05-19", "", "FR")

	pcs, err := s.PlatformCountryBreakdown(ctx, "a", today, "", false)
	if err != nil {
		t.Fatal(err)
	}
	plats, err := s.PlatformBreakdown(ctx, "a", today)
	if err != nil {
		t.Fatal(err)
	}
	countries, err := s.CountryBreakdown(ctx, "a", today, "", false)
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.Stats(ctx, "a", today)
	if err != nil {
		t.Fatal(err)
	}
	type m struct{ dau, wau, mau, total, nd int64 }
	add := func(a m, p store.PlatformCountryStat) m {
		return m{a.dau + p.DAU, a.wau + p.WAU, a.mau + p.MAU, a.total + p.Total, a.nd + p.NewDevices}
	}
	byPlat := map[string]m{}
	byCountry := map[string]m{}
	var all m
	for _, p := range pcs {
		byPlat[p.Platform] = add(byPlat[p.Platform], p)
		byCountry[p.Country] = add(byCountry[p.Country], p)
		all = add(all, p)
	}
	// Cross-table 合计 row per platform column == platform breakdown (KPI cards).
	for _, p := range plats {
		if got, want := byPlat[p.Platform], (m{p.DAU, p.WAU, p.MAU, p.Total, p.NewDevices}); got != want {
			t.Errorf("platform %q: cross-table column %+v != platform %+v", p.Platform, got, want)
		}
	}
	if len(byPlat) != len(plats) {
		t.Errorf("platforms: %d in cross table, %d in breakdown", len(byPlat), len(plats))
	}
	// 合计 column per country == countries array.
	for _, c := range countries {
		if got, want := byCountry[c.Country], (m{c.DAU, c.WAU, c.MAU, c.Total, c.NewDevices}); got != want {
			t.Errorf("country %q: cross-table row %+v != countries %+v", c.Country, got, want)
		}
	}
	// Grand total == overall metrics.
	if want := (m{st.DAU, st.WAU, st.MAU, st.Total, st.NewDevices}); all != want {
		t.Errorf("grand total %+v != stats %+v", all, want)
	}

	// Platform filter: only that platform, and column sums == StatsByPlatform.
	win, err := s.PlatformCountryBreakdown(ctx, "a", today, "windows", true)
	if err != nil {
		t.Fatal(err)
	}
	wst, _ := s.StatsByPlatform(ctx, "a", today, "windows")
	var wm m
	for _, p := range win {
		if p.Platform != "windows" {
			t.Errorf("filtered row platform %q", p.Platform)
		}
		wm = add(wm, p)
	}
	if want := (m{wst.DAU, wst.WAU, wst.MAU, wst.Total, wst.NewDevices}); wm != want {
		t.Errorf("filtered %+v != StatsByPlatform %+v", wm, want)
	}

	// Device list flags agree with the aggregate sets.
	devs, err := s.ListDevices(ctx, "a", today)
	if err != nil {
		t.Fatal(err)
	}
	var dau, wau, mau, nd int64
	bucket := map[string]string{}
	for i, d := range devs {
		if i > 0 && devs[i-1].LastSeen < d.LastSeen {
			t.Errorf("devices not ordered by last_seen desc")
		}
		if d.ActiveToday {
			dau++
		}
		if d.Active7d {
			wau++
		}
		if d.Active30d {
			mau++
		}
		if d.NewToday {
			nd++
		}
		bucket[d.DeviceID] = d.Activity
	}
	if int64(len(devs)) != st.Total || dau != st.DAU || wau != st.WAU || mau != st.MAU || nd != st.NewDevices {
		t.Errorf("device flags n=%d dau=%d wau=%d mau=%d new=%d vs stats %+v", len(devs), dau, wau, mau, nd, st)
	}
	want := map[string]string{"d1": "today", "d2": "7d", "d3": "30d", "d4": "older", "d5": "today", "d6": "7d", "d7": "30d", "d8": "7d"}
	for k, v := range want {
		if bucket[k] != v {
			t.Errorf("device %s bucket %q want %q", k, bucket[k], v)
		}
	}
}
