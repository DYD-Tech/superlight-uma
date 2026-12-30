package sqlite

import (
	"context"

	"github.com/DYD-Tech/superlight-uma/internal/store"
)

// PlatformHistory returns the per-platform history keyed by day. dau, wau, mau
// and total come from daily_platform_summary; new_devices counts devices whose
// first_day is that day, grouped by their currently stored platform. These are
// the same definitions as History and HistoryByPlatform.
func (s *Store) PlatformHistory(ctx context.Context, appID, since, platform string, filtered bool) (map[string][]store.PlatformStat, error) {
	f := 0
	if filtered {
		f = 1
	}
	rows, err := s.db.QueryContext(ctx, `
		WITH nd AS (
			SELECT first_day AS day, platform, COUNT(*) AS n FROM devices
			WHERE app_id = ?1 AND first_day >= ?2 AND (?3 = 0 OR platform = ?4)
			GROUP BY first_day, platform
		),
		sm AS (
			SELECT day, platform, dau, wau, mau, total FROM daily_platform_summary
			WHERE app_id = ?1 AND day >= ?2 AND (?3 = 0 OR platform = ?4)
		),
		keys AS (
			SELECT day, platform FROM sm
			UNION
			SELECT day, platform FROM nd
		)
		SELECT keys.day, keys.platform,
			COALESCE(sm.dau, 0), COALESCE(sm.wau, 0), COALESCE(sm.mau, 0), COALESCE(sm.total, 0),
			COALESCE(nd.n, 0)
		FROM keys
		LEFT JOIN sm ON sm.day = keys.day AND sm.platform = keys.platform
		LEFT JOIN nd ON nd.day = keys.day AND nd.platform = keys.platform
		ORDER BY keys.day, keys.platform`, appID, since, f, platform)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]store.PlatformStat{}
	for rows.Next() {
		var day string
		var p store.PlatformStat
		if err := rows.Scan(&day, &p.Platform, &p.DAU, &p.WAU, &p.MAU, &p.Total, &p.NewDevices); err != nil {
			return nil, err
		}
		out[day] = append(out[day], p)
	}
	return out, rows.Err()
}
