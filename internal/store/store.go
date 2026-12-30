// Package store defines the storage abstraction used by the service.
//
// Days are always UTC calendar days formatted as "2006-01-02".
package store

import (
	"context"
	"time"
)

// DayLayout is the canonical format of a day key.
const DayLayout = "2006-01-02"

// Day returns the UTC day key for t.
func Day(t time.Time) string { return t.UTC().Format(DayLayout) }

// Heartbeat is one device report.
type Heartbeat struct {
	AppID    string
	DeviceID string
	Version  string
	Platform string
	At       time.Time
	// Country is the 2-letter ISO 3166-1 alpha-2 country code resolved from the
	// client IP when the heartbeat arrived, or "" if unknown. The IP itself is
	// never stored.
	Country string
}

// Stats is the active-device snapshot for one app on one day.
type Stats struct {
	AppID string `json:"app_id"`
	Day   string `json:"day"`
	DAU   int64  `json:"dau"`
	WAU   int64  `json:"wau"`
	MAU   int64  `json:"mau"`
	Total int64  `json:"total"`
	// NewDevices is the number of devices first seen on Day (devices.first_day = Day).
	NewDevices int64 `json:"new_devices"`
}

// PlatformStat is the active-device snapshot for one platform of an app on one day.
type PlatformStat struct {
	Platform string `json:"platform"`
	DAU      int64  `json:"dau"`
	WAU      int64  `json:"wau"`
	MAU      int64  `json:"mau"`
	Total    int64  `json:"total"`
	// NewDevices is the number of devices of this platform first seen on the day.
	NewDevices int64 `json:"new_devices"`
}

// VersionStat is the active-device snapshot for one stored version string of
// an app on one day. Version is each device's latest non-empty reported
// version (devices.version), not the version at first sight or at activity
// time; "" means the device never reported one.
type VersionStat struct {
	Version string `json:"version"`
	DAU     int64  `json:"dau"`
	WAU     int64  `json:"wau"`
	MAU     int64  `json:"mau"`
	Total   int64  `json:"total"`
	// NewDevices is the number of devices of this version first seen on the day.
	NewDevices int64 `json:"new_devices"`
}

// CountryStat is the active-device snapshot for one country of an app on one
// day. Country is each device's latest resolved country (devices.country);
// "" means the country is unknown (e.g. devices last seen before country
// tracking started).
type CountryStat struct {
	Country string `json:"country"`
	DAU     int64  `json:"dau"`
	WAU     int64  `json:"wau"`
	MAU     int64  `json:"mau"`
	Total   int64  `json:"total"`
	// NewDevices is the number of devices of this country first seen on the day.
	NewDevices int64 `json:"new_devices"`
}

// PlatformCountryStat is the active-device snapshot for one (platform, country)
// pair of an app on one day. Same device sets as PlatformStat / CountryStat.
type PlatformCountryStat struct {
	Platform string `json:"platform"`
	Country  string `json:"country"`
	DAU      int64  `json:"dau"`
	WAU      int64  `json:"wau"`
	MAU      int64  `json:"mau"`
	Total    int64  `json:"total"`
	// NewDevices is the number of devices of this pair first seen on the day.
	NewDevices int64 `json:"new_devices"`
}

// PlatformVersionStat is the active-device snapshot for one (platform, version)
// pair of an app on one day. Same device sets as PlatformStat / VersionStat.
// Version is the device's stored version; "" means it never reported one.
type PlatformVersionStat struct {
	Platform string `json:"platform"`
	Version  string `json:"version"`
	DAU      int64  `json:"dau"`
	WAU      int64  `json:"wau"`
	MAU      int64  `json:"mau"`
	Total    int64  `json:"total"`
	// NewDevices is the number of devices of this pair first seen on the day.
	NewDevices int64 `json:"new_devices"`
}

// DeviceRow is one device as shown in the admin device list. It carries no IP
// (none is stored).
type DeviceRow struct {
	DeviceID string `json:"device_id"`
	Platform string `json:"platform"`
	Country  string `json:"country"`
	Version  string `json:"version"`
	// FirstSeen / LastSeen are unix seconds (UTC).
	FirstSeen int64  `json:"first_seen"`
	LastSeen  int64  `json:"last_seen"`
	FirstDay  string `json:"first_day"`
	// ActiveToday / Active7d / Active30d: the device is in the DAU / WAU / MAU
	// set of Day (daily_activity within the same 1 / 7 / 30 day windows).
	ActiveToday bool `json:"active_today"`
	Active7d    bool `json:"active_7d"`
	Active30d   bool `json:"active_30d"`
	// NewToday: first_day == Day (counted in new_devices).
	NewToday bool `json:"new_today"`
	// Activity is the exclusive bucket: "today", "7d", "30d" or "older".
	Activity string `json:"activity"`
}

// Store persists heartbeats and aggregates.
type Store interface {
	// RecordHeartbeat appends the heartbeat to the raw log (every call, never
	// deduplicated), upserts the device and marks it active on the
	// heartbeat's day, all in one transaction.
	RecordHeartbeat(ctx context.Context, hb Heartbeat) error
	// Stats computes live stats for appID as of day (inclusive windows of 1/7/30 days).
	Stats(ctx context.Context, appID, day string) (Stats, error)
	// StatsByPlatform is Stats limited to devices whose stored platform equals
	// platform (exact match, including the empty string).
	StatsByPlatform(ctx context.Context, appID, day, platform string) (Stats, error)
	// PlatformBreakdown returns per-platform stats for appID as of day,
	// ordered by total descending, then platform ascending.
	PlatformBreakdown(ctx context.Context, appID, day string) ([]PlatformStat, error)
	// VersionBreakdown returns per-version stats for appID as of day, using the
	// same device sets as Stats (or StatsByPlatform when filtered is true, with
	// platform matched exactly, including ""). Per-metric sums equal the
	// corresponding Stats fields. Ordered by total descending, then version.
	VersionBreakdown(ctx context.Context, appID, day, platform string, filtered bool) ([]VersionStat, error)
	// CountryBreakdown is VersionBreakdown grouped by devices.country instead of
	// version, with the same device sets, filter semantics and ordering.
	CountryBreakdown(ctx context.Context, appID, day, platform string, filtered bool) ([]CountryStat, error)
	// PlatformCountryBreakdown groups the same device sets by (platform,
	// country). When filtered is true only devices whose stored platform equals
	// platform are included (exact match, including ""). Summing over countries
	// gives the platform figures; summing over platforms gives CountryBreakdown.
	PlatformCountryBreakdown(ctx context.Context, appID, day, platform string, filtered bool) ([]PlatformCountryStat, error)
	// PlatformVersionBreakdown groups the same device sets by (platform,
	// version), with the same filter semantics as PlatformCountryBreakdown.
	PlatformVersionBreakdown(ctx context.Context, appID, day, platform string, filtered bool) ([]PlatformVersionStat, error)
	// ListDevices returns every device of appID with first_day <= day, with
	// activity flags for day, newest last_seen first.
	ListDevices(ctx context.Context, appID, day string) ([]DeviceRow, error)
	// Rollup computes stats for appID on day and saves them as the daily
	// summary (overall and per-platform).
	Rollup(ctx context.Context, appID, day string) (Stats, error)
	// History returns daily rows for appID with day >= since, oldest first.
	// DAU/WAU/MAU/Total come from saved daily summaries. NewDevices is always
	// counted from devices.first_day, and a day that has new devices but no
	// saved summary is included with only NewDevices set (other fields 0).
	History(ctx context.Context, appID, since string) ([]Stats, error)
	// HistoryByPlatform is History limited to one platform: summaries come from
	// the per-platform daily summaries and NewDevices from devices whose stored
	// platform equals platform (exact match, including "").
	HistoryByPlatform(ctx context.Context, appID, since, platform string) ([]Stats, error)
	// PlatformHistory returns per-day, per-platform history with the same
	// definitions as History (filtered: only the given platform, like
	// HistoryByPlatform). Summing a day's entries gives that day's totals.
	PlatformHistory(ctx context.Context, appID, since, platform string, filtered bool) (map[string][]PlatformStat, error)
	// PruneActivity deletes per-day activity rows older than before (exclusive).
	PruneActivity(ctx context.Context, before string) (int64, error)
	// Ping checks the store is reachable.
	Ping(ctx context.Context) error
	Close() error
}
