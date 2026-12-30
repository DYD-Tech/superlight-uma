// Package sqlite implements store.Store on SQLite via the pure-Go modernc driver.
package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/DYD-Tech/superlight-uma/internal/store"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

const schema = `
CREATE TABLE IF NOT EXISTS devices (
	app_id     TEXT    NOT NULL,
	device_id  TEXT    NOT NULL,
	first_seen INTEGER NOT NULL,
	last_seen  INTEGER NOT NULL,
	first_day  TEXT    NOT NULL,
	version    TEXT    NOT NULL DEFAULT '',
	platform   TEXT    NOT NULL DEFAULT '',
	country    TEXT    NOT NULL DEFAULT '',
	PRIMARY KEY (app_id, device_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS devices_first_day ON devices (app_id, first_day);

CREATE TABLE IF NOT EXISTS daily_activity (
	app_id    TEXT NOT NULL,
	day       TEXT NOT NULL,
	device_id TEXT NOT NULL,
	PRIMARY KEY (app_id, day, device_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS daily_activity_day ON daily_activity (day);

CREATE TABLE IF NOT EXISTS daily_summary (
	app_id     TEXT    NOT NULL,
	day        TEXT    NOT NULL,
	dau        INTEGER NOT NULL,
	wau        INTEGER NOT NULL,
	mau        INTEGER NOT NULL,
	total      INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (app_id, day)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS daily_platform_summary (
	app_id     TEXT    NOT NULL,
	day        TEXT    NOT NULL,
	platform   TEXT    NOT NULL,
	dau        INTEGER NOT NULL,
	wau        INTEGER NOT NULL,
	mau        INTEGER NOT NULL,
	total      INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (app_id, day, platform)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS daily_platform_summary_platform
	ON daily_platform_summary (app_id, platform, day);

-- heartbeats is the raw log: one row per accepted heartbeat, exactly the
-- normalized fields the client sent plus the server receive time (unix
-- seconds, UTC). Never pruned. No IP is stored; country is the 2-letter
-- country code resolved from the client IP in memory ("" = unknown).
CREATE TABLE IF NOT EXISTS heartbeats (
	id        INTEGER PRIMARY KEY AUTOINCREMENT,
	at        INTEGER NOT NULL,
	app_id    TEXT    NOT NULL,
	device_id TEXT    NOT NULL,
	version   TEXT    NOT NULL DEFAULT '',
	platform  TEXT    NOT NULL DEFAULT '',
	country   TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS heartbeats_app_at ON heartbeats (app_id, at);
CREATE INDEX IF NOT EXISTS heartbeats_app_device_at ON heartbeats (app_id, device_id, at);
`

// Store is a SQLite-backed store.Store.
type Store struct {
	db *sql.DB
}

var _ store.Store = (*Store)(nil)

// Open opens (creating if needed) the database at path and applies the schema.
// Use ":memory:" for an in-memory database (tests).
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite allows one writer at a time; a single connection keeps things
	// simple and is plenty for heartbeat traffic. It also keeps ":memory:" sane.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return &Store{db: db}, nil
}

// migrate applies additive schema changes to databases created by older
// versions. Every step is idempotent.
func migrate(db *sql.DB) error {
	for _, table := range []string{"daily_summary", "daily_platform_summary"} {
		has, err := hasColumn(db, table, "new_devices")
		if err != nil {
			return err
		}
		if has {
			continue
		}
		if _, err := db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN new_devices INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add %s.new_devices: %w", table, err)
		}
	}
	for _, table := range []string{"devices", "heartbeats"} {
		has, err := hasColumn(db, table, "country")
		if err != nil {
			return err
		}
		if has {
			continue
		}
		if _, err := db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN country TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add %s.country: %w", table, err)
		}
	}
	// Backfill rows still at the default from devices.first_day. Cheap
	// (indexed on (app_id, first_day)) and a no-op once filled.
	if _, err := db.Exec(`
		UPDATE daily_summary SET new_devices = (
			SELECT COUNT(*) FROM devices d
			WHERE d.app_id = daily_summary.app_id AND d.first_day = daily_summary.day)
		WHERE new_devices = 0`); err != nil {
		return fmt.Errorf("backfill daily_summary.new_devices: %w", err)
	}
	if _, err := db.Exec(`
		UPDATE daily_platform_summary SET new_devices = (
			SELECT COUNT(*) FROM devices d
			WHERE d.app_id = daily_platform_summary.app_id
				AND d.first_day = daily_platform_summary.day
				AND d.platform = daily_platform_summary.platform)
		WHERE new_devices = 0`); err != nil {
		return fmt.Errorf("backfill daily_platform_summary.new_devices: %w", err)
	}
	return nil
}

func hasColumn(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) Close() error                   { return s.db.Close() }
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *Store) RecordHeartbeat(ctx context.Context, hb store.Heartbeat) error {
	day := store.Day(hb.At)
	ts := hb.At.Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO heartbeats (at, app_id, device_id, version, platform, country) VALUES (?, ?, ?, ?, ?, ?)`,
		ts, hb.AppID, hb.DeviceID, hb.Version, hb.Platform, hb.Country); err != nil {
		return fmt.Errorf("insert heartbeat: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO devices (app_id, device_id, first_seen, last_seen, first_day, version, platform, country)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (app_id, device_id) DO UPDATE SET
			last_seen = MAX(last_seen, excluded.last_seen),
			version   = CASE WHEN excluded.version  <> '' THEN excluded.version  ELSE version  END,
			platform  = CASE WHEN excluded.platform <> '' THEN excluded.platform ELSE platform END,
			country   = CASE WHEN excluded.country  <> '' THEN excluded.country  ELSE country  END`,
		hb.AppID, hb.DeviceID, ts, ts, day, hb.Version, hb.Platform, hb.Country); err != nil {
		return fmt.Errorf("upsert device: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO daily_activity (app_id, day, device_id) VALUES (?, ?, ?)`,
		hb.AppID, day, hb.DeviceID); err != nil {
		return fmt.Errorf("insert activity: %w", err)
	}
	return tx.Commit()
}

// RawHeartbeat is one stored row of the raw heartbeat log.
type RawHeartbeat struct {
	ID       int64
	At       int64
	AppID    string
	DeviceID string
	Version  string
	Platform string
	Country  string
}

// RawHeartbeats returns the raw log rows for appID ("" = all apps) in insert
// order. Intended for tests and offline analysis; not used by the HTTP API.
func (s *Store) RawHeartbeats(ctx context.Context, appID string) ([]RawHeartbeat, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, at, app_id, device_id, version, platform, country FROM heartbeats
		WHERE ?1 = '' OR app_id = ?1 ORDER BY id`, appID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RawHeartbeat
	for rows.Next() {
		var r RawHeartbeat
		if err := rows.Scan(&r.ID, &r.At, &r.AppID, &r.DeviceID, &r.Version, &r.Platform, &r.Country); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) Stats(ctx context.Context, appID, day string) (store.Stats, error) {
	d, err := time.Parse(store.DayLayout, day)
	if err != nil {
		return store.Stats{}, fmt.Errorf("bad day %q: %w", day, err)
	}
	from7 := d.AddDate(0, 0, -6).Format(store.DayLayout)
	from30 := d.AddDate(0, 0, -29).Format(store.DayLayout)
	st := store.Stats{AppID: appID, Day: day}
	err = s.db.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM daily_activity WHERE app_id = ?1 AND day = ?2),
			(SELECT COUNT(DISTINCT device_id) FROM daily_activity WHERE app_id = ?1 AND day BETWEEN ?3 AND ?2),
			(SELECT COUNT(DISTINCT device_id) FROM daily_activity WHERE app_id = ?1 AND day BETWEEN ?4 AND ?2),
			(SELECT COUNT(*) FROM devices WHERE app_id = ?1 AND first_day <= ?2),
			(SELECT COUNT(*) FROM devices WHERE app_id = ?1 AND first_day = ?2)`,
		appID, day, from7, from30).Scan(&st.DAU, &st.WAU, &st.MAU, &st.Total, &st.NewDevices)
	if err != nil {
		return store.Stats{}, err
	}
	return st, nil
}

func (s *Store) StatsByPlatform(ctx context.Context, appID, day, platform string) (store.Stats, error) {
	d, err := time.Parse(store.DayLayout, day)
	if err != nil {
		return store.Stats{}, fmt.Errorf("bad day %q: %w", day, err)
	}
	from7 := d.AddDate(0, 0, -6).Format(store.DayLayout)
	from30 := d.AddDate(0, 0, -29).Format(store.DayLayout)
	st := store.Stats{AppID: appID, Day: day}
	err = s.db.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM daily_activity a
				JOIN devices d ON d.app_id = a.app_id AND d.device_id = a.device_id
				WHERE a.app_id = ?1 AND a.day = ?2 AND d.platform = ?5),
			(SELECT COUNT(DISTINCT a.device_id) FROM daily_activity a
				JOIN devices d ON d.app_id = a.app_id AND d.device_id = a.device_id
				WHERE a.app_id = ?1 AND a.day BETWEEN ?3 AND ?2 AND d.platform = ?5),
			(SELECT COUNT(DISTINCT a.device_id) FROM daily_activity a
				JOIN devices d ON d.app_id = a.app_id AND d.device_id = a.device_id
				WHERE a.app_id = ?1 AND a.day BETWEEN ?4 AND ?2 AND d.platform = ?5),
			(SELECT COUNT(*) FROM devices WHERE app_id = ?1 AND first_day <= ?2 AND platform = ?5),
			(SELECT COUNT(*) FROM devices WHERE app_id = ?1 AND first_day = ?2 AND platform = ?5)`,
		appID, day, from7, from30, platform).Scan(&st.DAU, &st.WAU, &st.MAU, &st.Total, &st.NewDevices)
	if err != nil {
		return store.Stats{}, err
	}
	return st, nil
}

func (s *Store) PlatformBreakdown(ctx context.Context, appID, day string) ([]store.PlatformStat, error) {
	d, err := time.Parse(store.DayLayout, day)
	if err != nil {
		return nil, fmt.Errorf("bad day %q: %w", day, err)
	}
	from7 := d.AddDate(0, 0, -6).Format(store.DayLayout)
	from30 := d.AddDate(0, 0, -29).Format(store.DayLayout)
	rows, err := s.db.QueryContext(ctx, `
		WITH plat AS (
			SELECT platform, COUNT(*) AS total,
				SUM(CASE WHEN first_day = ?2 THEN 1 ELSE 0 END) AS new_devices
			FROM devices
			WHERE app_id = ?1 AND first_day <= ?2
			GROUP BY platform
		),
		dau AS (
			SELECT d.platform, COUNT(*) AS n
			FROM daily_activity a
			JOIN devices d ON d.app_id = a.app_id AND d.device_id = a.device_id
			WHERE a.app_id = ?1 AND a.day = ?2
			GROUP BY d.platform
		),
		wau AS (
			SELECT d.platform, COUNT(DISTINCT a.device_id) AS n
			FROM daily_activity a
			JOIN devices d ON d.app_id = a.app_id AND d.device_id = a.device_id
			WHERE a.app_id = ?1 AND a.day BETWEEN ?3 AND ?2
			GROUP BY d.platform
		),
		mau AS (
			SELECT d.platform, COUNT(DISTINCT a.device_id) AS n
			FROM daily_activity a
			JOIN devices d ON d.app_id = a.app_id AND d.device_id = a.device_id
			WHERE a.app_id = ?1 AND a.day BETWEEN ?4 AND ?2
			GROUP BY d.platform
		)
		SELECT plat.platform,
			COALESCE(dau.n, 0),
			COALESCE(wau.n, 0),
			COALESCE(mau.n, 0),
			plat.total,
			plat.new_devices
		FROM plat
		LEFT JOIN dau ON dau.platform = plat.platform
		LEFT JOIN wau ON wau.platform = plat.platform
		LEFT JOIN mau ON mau.platform = plat.platform
		ORDER BY plat.total DESC, plat.platform ASC`,
		appID, day, from7, from30)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.PlatformStat{}
	for rows.Next() {
		var p store.PlatformStat
		if err := rows.Scan(&p.Platform, &p.DAU, &p.WAU, &p.MAU, &p.Total, &p.NewDevices); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) VersionBreakdown(ctx context.Context, appID, day, platform string, filtered bool) ([]store.VersionStat, error) {
	d, err := time.Parse(store.DayLayout, day)
	if err != nil {
		return nil, fmt.Errorf("bad day %q: %w", day, err)
	}
	from7 := d.AddDate(0, 0, -6).Format(store.DayLayout)
	from30 := d.AddDate(0, 0, -29).Format(store.DayLayout)
	f := 0
	if filtered {
		f = 1
	}
	// ?5 = filter on/off, ?6 = platform. Every metric's device set is a subset
	// of "devices with first_day <= day", so grouping that set by version
	// covers every version that can appear in any metric.
	rows, err := s.db.QueryContext(ctx, `
		WITH dev AS (
			SELECT device_id, version, first_day FROM devices
			WHERE app_id = ?1 AND first_day <= ?2 AND (?5 = 0 OR platform = ?6)
		),
		ver AS (
			SELECT version, COUNT(*) AS total,
				SUM(CASE WHEN first_day = ?2 THEN 1 ELSE 0 END) AS new_devices
			FROM dev GROUP BY version
		),
		dau AS (
			SELECT dev.version, COUNT(*) AS n
			FROM daily_activity a JOIN dev ON dev.device_id = a.device_id
			WHERE a.app_id = ?1 AND a.day = ?2
			GROUP BY dev.version
		),
		wau AS (
			SELECT dev.version, COUNT(DISTINCT a.device_id) AS n
			FROM daily_activity a JOIN dev ON dev.device_id = a.device_id
			WHERE a.app_id = ?1 AND a.day BETWEEN ?3 AND ?2
			GROUP BY dev.version
		),
		mau AS (
			SELECT dev.version, COUNT(DISTINCT a.device_id) AS n
			FROM daily_activity a JOIN dev ON dev.device_id = a.device_id
			WHERE a.app_id = ?1 AND a.day BETWEEN ?4 AND ?2
			GROUP BY dev.version
		)
		SELECT ver.version,
			COALESCE(dau.n, 0), COALESCE(wau.n, 0), COALESCE(mau.n, 0),
			ver.total, ver.new_devices
		FROM ver
		LEFT JOIN dau ON dau.version = ver.version
		LEFT JOIN wau ON wau.version = ver.version
		LEFT JOIN mau ON mau.version = ver.version
		ORDER BY ver.total DESC, ver.version ASC`,
		appID, day, from7, from30, f, platform)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.VersionStat{}
	for rows.Next() {
		var v store.VersionStat
		if err := rows.Scan(&v.Version, &v.DAU, &v.WAU, &v.MAU, &v.Total, &v.NewDevices); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) CountryBreakdown(ctx context.Context, appID, day, platform string, filtered bool) ([]store.CountryStat, error) {
	d, err := time.Parse(store.DayLayout, day)
	if err != nil {
		return nil, fmt.Errorf("bad day %q: %w", day, err)
	}
	from7 := d.AddDate(0, 0, -6).Format(store.DayLayout)
	from30 := d.AddDate(0, 0, -29).Format(store.DayLayout)
	f := 0
	if filtered {
		f = 1
	}
	// ?5 = filter on/off, ?6 = platform. Every metric's device set is a subset
	// of "devices with first_day <= day", so grouping that set by country
	// covers every country that can appear in any metric.
	rows, err := s.db.QueryContext(ctx, `
		WITH dev AS (
			SELECT device_id, country, first_day FROM devices
			WHERE app_id = ?1 AND first_day <= ?2 AND (?5 = 0 OR platform = ?6)
		),
		ver AS (
			SELECT country, COUNT(*) AS total,
				SUM(CASE WHEN first_day = ?2 THEN 1 ELSE 0 END) AS new_devices
			FROM dev GROUP BY country
		),
		dau AS (
			SELECT dev.country, COUNT(*) AS n
			FROM daily_activity a JOIN dev ON dev.device_id = a.device_id
			WHERE a.app_id = ?1 AND a.day = ?2
			GROUP BY dev.country
		),
		wau AS (
			SELECT dev.country, COUNT(DISTINCT a.device_id) AS n
			FROM daily_activity a JOIN dev ON dev.device_id = a.device_id
			WHERE a.app_id = ?1 AND a.day BETWEEN ?3 AND ?2
			GROUP BY dev.country
		),
		mau AS (
			SELECT dev.country, COUNT(DISTINCT a.device_id) AS n
			FROM daily_activity a JOIN dev ON dev.device_id = a.device_id
			WHERE a.app_id = ?1 AND a.day BETWEEN ?4 AND ?2
			GROUP BY dev.country
		)
		SELECT ver.country,
			COALESCE(dau.n, 0), COALESCE(wau.n, 0), COALESCE(mau.n, 0),
			ver.total, ver.new_devices
		FROM ver
		LEFT JOIN dau ON dau.country = ver.country
		LEFT JOIN wau ON wau.country = ver.country
		LEFT JOIN mau ON mau.country = ver.country
		ORDER BY ver.total DESC, ver.country ASC`,
		appID, day, from7, from30, f, platform)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.CountryStat{}
	for rows.Next() {
		var v store.CountryStat
		if err := rows.Scan(&v.Country, &v.DAU, &v.WAU, &v.MAU, &v.Total, &v.NewDevices); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) Rollup(ctx context.Context, appID, day string) (store.Stats, error) {
	st, err := s.Stats(ctx, appID, day)
	if err != nil {
		return st, err
	}
	plats, err := s.PlatformBreakdown(ctx, appID, day)
	if err != nil {
		return st, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return st, err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO daily_summary (app_id, day, dau, wau, mau, total, new_devices, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (app_id, day) DO UPDATE SET
			dau = excluded.dau, wau = excluded.wau, mau = excluded.mau,
			total = excluded.total, new_devices = excluded.new_devices,
			updated_at = excluded.updated_at`,
		appID, day, st.DAU, st.WAU, st.MAU, st.Total, st.NewDevices, now); err != nil {
		return st, err
	}
	if _, err = tx.ExecContext(ctx,
		`DELETE FROM daily_platform_summary WHERE app_id = ? AND day = ?`,
		appID, day); err != nil {
		return st, err
	}
	for _, p := range plats {
		if _, err = tx.ExecContext(ctx, `
			INSERT INTO daily_platform_summary
				(app_id, day, platform, dau, wau, mau, total, new_devices, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			appID, day, p.Platform, p.DAU, p.WAU, p.MAU, p.Total, p.NewDevices, now); err != nil {
			return st, err
		}
	}
	return st, tx.Commit()
}

// History merges saved summaries with new-device counts taken directly from
// devices.first_day, so new_devices is correct for every day (including days
// before the column existed and days the rollup has not written yet). A day
// with new devices but no summary row appears with only new_devices set.
func (s *Store) History(ctx context.Context, appID, since string) ([]store.Stats, error) {
	return s.history(ctx, `
		WITH nd AS (
			SELECT first_day AS day, COUNT(*) AS n FROM devices
			WHERE app_id = ?1 AND first_day >= ?2
			GROUP BY first_day
		),
		sm AS (
			SELECT day, dau, wau, mau, total FROM daily_summary
			WHERE app_id = ?1 AND day >= ?2
		),
		days AS (SELECT day FROM sm UNION SELECT day FROM nd)
		SELECT days.day,
			COALESCE(sm.dau, 0), COALESCE(sm.wau, 0), COALESCE(sm.mau, 0), COALESCE(sm.total, 0),
			COALESCE(nd.n, 0)
		FROM days
		LEFT JOIN sm ON sm.day = days.day
		LEFT JOIN nd ON nd.day = days.day
		ORDER BY days.day`, appID, since)
}

// HistoryByPlatform is History for one platform. new_devices uses the
// device's currently stored platform, matching StatsByPlatform.
func (s *Store) HistoryByPlatform(ctx context.Context, appID, since, platform string) ([]store.Stats, error) {
	return s.history(ctx, `
		WITH nd AS (
			SELECT first_day AS day, COUNT(*) AS n FROM devices
			WHERE app_id = ?1 AND first_day >= ?2 AND platform = ?3
			GROUP BY first_day
		),
		sm AS (
			SELECT day, dau, wau, mau, total FROM daily_platform_summary
			WHERE app_id = ?1 AND day >= ?2 AND platform = ?3
		),
		days AS (SELECT day FROM sm UNION SELECT day FROM nd)
		SELECT days.day,
			COALESCE(sm.dau, 0), COALESCE(sm.wau, 0), COALESCE(sm.mau, 0), COALESCE(sm.total, 0),
			COALESCE(nd.n, 0)
		FROM days
		LEFT JOIN sm ON sm.day = days.day
		LEFT JOIN nd ON nd.day = days.day
		ORDER BY days.day`, appID, since, platform)
}

func (s *Store) history(ctx context.Context, query, appID string, args ...any) ([]store.Stats, error) {
	rows, err := s.db.QueryContext(ctx, query, append([]any{appID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.Stats{}
	for rows.Next() {
		st := store.Stats{AppID: appID}
		if err := rows.Scan(&st.Day, &st.DAU, &st.WAU, &st.MAU, &st.Total, &st.NewDevices); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *Store) PruneActivity(ctx context.Context, before string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM daily_activity WHERE day < ?`, before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) PlatformCountryBreakdown(ctx context.Context, appID, day, platform string, filtered bool) ([]store.PlatformCountryStat, error) {
	d, err := time.Parse(store.DayLayout, day)
	if err != nil {
		return nil, fmt.Errorf("bad day %q: %w", day, err)
	}
	from7 := d.AddDate(0, 0, -6).Format(store.DayLayout)
	from30 := d.AddDate(0, 0, -29).Format(store.DayLayout)
	f := 0
	if filtered {
		f = 1
	}
	// Same device set as CountryBreakdown / VersionBreakdown, grouped by the
	// (platform, country) pair.
	rows, err := s.db.QueryContext(ctx, `
		WITH dev AS (
			SELECT device_id, platform, country, first_day FROM devices
			WHERE app_id = ?1 AND first_day <= ?2 AND (?5 = 0 OR platform = ?6)
		),
		grp AS (
			SELECT platform, country, COUNT(*) AS total,
				SUM(CASE WHEN first_day = ?2 THEN 1 ELSE 0 END) AS new_devices
			FROM dev GROUP BY platform, country
		),
		dau AS (
			SELECT dev.platform, dev.country, COUNT(*) AS n
			FROM daily_activity a JOIN dev ON dev.device_id = a.device_id
			WHERE a.app_id = ?1 AND a.day = ?2
			GROUP BY dev.platform, dev.country
		),
		wau AS (
			SELECT dev.platform, dev.country, COUNT(DISTINCT a.device_id) AS n
			FROM daily_activity a JOIN dev ON dev.device_id = a.device_id
			WHERE a.app_id = ?1 AND a.day BETWEEN ?3 AND ?2
			GROUP BY dev.platform, dev.country
		),
		mau AS (
			SELECT dev.platform, dev.country, COUNT(DISTINCT a.device_id) AS n
			FROM daily_activity a JOIN dev ON dev.device_id = a.device_id
			WHERE a.app_id = ?1 AND a.day BETWEEN ?4 AND ?2
			GROUP BY dev.platform, dev.country
		)
		SELECT grp.platform, grp.country,
			COALESCE(dau.n, 0), COALESCE(wau.n, 0), COALESCE(mau.n, 0),
			grp.total, grp.new_devices
		FROM grp
		LEFT JOIN dau ON dau.platform = grp.platform AND dau.country = grp.country
		LEFT JOIN wau ON wau.platform = grp.platform AND wau.country = grp.country
		LEFT JOIN mau ON mau.platform = grp.platform AND mau.country = grp.country
		ORDER BY grp.platform ASC, grp.total DESC, grp.country ASC`,
		appID, day, from7, from30, f, platform)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.PlatformCountryStat{}
	for rows.Next() {
		var p store.PlatformCountryStat
		if err := rows.Scan(&p.Platform, &p.Country, &p.DAU, &p.WAU, &p.MAU, &p.Total, &p.NewDevices); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) PlatformVersionBreakdown(ctx context.Context, appID, day, platform string, filtered bool) ([]store.PlatformVersionStat, error) {
	d, err := time.Parse(store.DayLayout, day)
	if err != nil {
		return nil, fmt.Errorf("bad day %q: %w", day, err)
	}
	from7 := d.AddDate(0, 0, -6).Format(store.DayLayout)
	from30 := d.AddDate(0, 0, -29).Format(store.DayLayout)
	f := 0
	if filtered {
		f = 1
	}
	// Same device set as PlatformCountryBreakdown, grouped by the
	// (platform, version) pair.
	rows, err := s.db.QueryContext(ctx, `
		WITH dev AS (
			SELECT device_id, platform, version, first_day FROM devices
			WHERE app_id = ?1 AND first_day <= ?2 AND (?5 = 0 OR platform = ?6)
		),
		grp AS (
			SELECT platform, version, COUNT(*) AS total,
				SUM(CASE WHEN first_day = ?2 THEN 1 ELSE 0 END) AS new_devices
			FROM dev GROUP BY platform, version
		),
		dau AS (
			SELECT dev.platform, dev.version, COUNT(*) AS n
			FROM daily_activity a JOIN dev ON dev.device_id = a.device_id
			WHERE a.app_id = ?1 AND a.day = ?2
			GROUP BY dev.platform, dev.version
		),
		wau AS (
			SELECT dev.platform, dev.version, COUNT(DISTINCT a.device_id) AS n
			FROM daily_activity a JOIN dev ON dev.device_id = a.device_id
			WHERE a.app_id = ?1 AND a.day BETWEEN ?3 AND ?2
			GROUP BY dev.platform, dev.version
		),
		mau AS (
			SELECT dev.platform, dev.version, COUNT(DISTINCT a.device_id) AS n
			FROM daily_activity a JOIN dev ON dev.device_id = a.device_id
			WHERE a.app_id = ?1 AND a.day BETWEEN ?4 AND ?2
			GROUP BY dev.platform, dev.version
		)
		SELECT grp.platform, grp.version,
			COALESCE(dau.n, 0), COALESCE(wau.n, 0), COALESCE(mau.n, 0),
			grp.total, grp.new_devices
		FROM grp
		LEFT JOIN dau ON dau.platform = grp.platform AND dau.version = grp.version
		LEFT JOIN wau ON wau.platform = grp.platform AND wau.version = grp.version
		LEFT JOIN mau ON mau.platform = grp.platform AND mau.version = grp.version
		ORDER BY grp.platform ASC, grp.total DESC, grp.version ASC`,
		appID, day, from7, from30, f, platform)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.PlatformVersionStat{}
	for rows.Next() {
		var p store.PlatformVersionStat
		if err := rows.Scan(&p.Platform, &p.Version, &p.DAU, &p.WAU, &p.MAU, &p.Total, &p.NewDevices); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) ListDevices(ctx context.Context, appID, day string) ([]store.DeviceRow, error) {
	d, err := time.Parse(store.DayLayout, day)
	if err != nil {
		return nil, fmt.Errorf("bad day %q: %w", day, err)
	}
	from7 := d.AddDate(0, 0, -6).Format(store.DayLayout)
	from30 := d.AddDate(0, 0, -29).Format(store.DayLayout)
	rows, err := s.db.QueryContext(ctx, `
		SELECT d.device_id, d.platform, d.country, d.version, d.first_seen, d.last_seen, d.first_day,
			EXISTS (SELECT 1 FROM daily_activity a WHERE a.app_id = d.app_id AND a.device_id = d.device_id AND a.day = ?2),
			EXISTS (SELECT 1 FROM daily_activity a WHERE a.app_id = d.app_id AND a.device_id = d.device_id AND a.day BETWEEN ?3 AND ?2),
			EXISTS (SELECT 1 FROM daily_activity a WHERE a.app_id = d.app_id AND a.device_id = d.device_id AND a.day BETWEEN ?4 AND ?2)
		FROM devices d
		WHERE d.app_id = ?1 AND d.first_day <= ?2
		ORDER BY d.last_seen DESC, d.device_id ASC`,
		appID, day, from7, from30)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.DeviceRow{}
	for rows.Next() {
		var r store.DeviceRow
		if err := rows.Scan(&r.DeviceID, &r.Platform, &r.Country, &r.Version, &r.FirstSeen, &r.LastSeen, &r.FirstDay,
			&r.ActiveToday, &r.Active7d, &r.Active30d); err != nil {
			return nil, err
		}
		r.NewToday = r.FirstDay == day
		switch {
		case r.ActiveToday:
			r.Activity = "today"
		case r.Active7d:
			r.Activity = "7d"
		case r.Active30d:
			r.Activity = "30d"
		default:
			r.Activity = "older"
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
