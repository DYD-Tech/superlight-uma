package server

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/DYD-Tech/superlight-uma/internal/store"
)

func TestHistoryPlatformsSumToDayTotals(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	n := 0
	beat := func(dayOffset int, platform string) {
		t.Helper()
		n++
		err := f.st.RecordHeartbeat(ctx, store.Heartbeat{
			AppID: "dyd-browser", DeviceID: fmt.Sprintf("00000000-0000-4000-8000-%012d", n),
			Platform: platform, At: f.now.AddDate(0, 0, dayOffset),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	beat(-3, "android")
	beat(-3, "windows")
	beat(-3, "")
	beat(-2, "windows")
	beat(-1, "android")
	beat(0, "linux")
	// Another app must not leak into the breakdown.
	if err := f.st.RecordHeartbeat(ctx, store.Heartbeat{AppID: "other", DeviceID: dev1, Platform: "android", At: f.now}); err != nil {
		t.Fatal(err)
	}
	for _, off := range []int{-3, -1} {
		if _, err := f.st.Rollup(ctx, "dyd-browser", store.Day(f.now.AddDate(0, 0, off))); err != nil {
			t.Fatal(err)
		}
	}
	// A recurring device changes nothing about earlier snapshots.
	if err := f.st.RecordHeartbeat(ctx, store.Heartbeat{
		AppID: "dyd-browser", DeviceID: fmt.Sprintf("00000000-0000-4000-8000-%012d", 2),
		Platform: "windows", At: f.now.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	for _, q := range []string{"", "&platform=windows", "&platform=android", "&platform=", "&platform=missing"} {
		rec := f.do("GET", "/v1/stats/history?app_id=dyd-browser&days=7"+q, "", auth)
		if rec.Code != 200 {
			t.Fatalf("%q: %d %s", q, rec.Code, rec.Body)
		}
		var body struct {
			Days []historyDay `json:"days"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if q == "" && len(body.Days) != 4 {
			t.Fatalf("want 4 days, got %s", rec.Body)
		}
		if q == "&platform=missing" && len(body.Days) != 0 {
			t.Fatalf("missing platform: %s", rec.Body)
		}
		for _, d := range body.Days {
			if d.Platforms == nil {
				t.Fatalf("%q %s: platforms missing", q, d.Day)
			}
			var sum [5]int64
			for _, p := range d.Platforms {
				if q != "" && "&platform="+p.Platform != q {
					t.Errorf("%q: unexpected platform %q", q, p.Platform)
				}
				sum[0] += p.DAU
				sum[1] += p.WAU
				sum[2] += p.MAU
				sum[3] += p.Total
				sum[4] += p.NewDevices
			}
			if want := [5]int64{d.DAU, d.WAU, d.MAU, d.Total, d.NewDevices}; sum != want {
				t.Errorf("%q %s: platform sums %v != day totals %v", q, d.Day, sum, want)
			}
			if q == "" && d.Day == store.Day(f.now.AddDate(0, 0, -3)) {
				if len(d.Platforms) != 3 || d.DAU != 3 {
					t.Errorf("first day: %+v", d)
				}
			}
			if q == "" && d.Day == store.Day(f.now.AddDate(0, 0, -2)) {
				if d.DAU != 0 || len(d.Platforms) != 1 || d.Platforms[0].NewDevices != 1 {
					t.Errorf("new-devices-only day: %+v", d)
				}
			}
		}
	}
}

func TestHistoryLastDayRollingEqualsStats(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	n := 0
	beat := func(dayOffset int, platform string) {
		t.Helper()
		n++
		if err := f.st.RecordHeartbeat(ctx, store.Heartbeat{
			AppID: "dyd-browser", DeviceID: fmt.Sprintf("00000000-0000-4000-8000-%012d", n),
			Platform: platform, At: f.now.AddDate(0, 0, dayOffset),
		}); err != nil {
			t.Fatal(err)
		}
	}
	beat(-20, "android")
	beat(-10, "windows")
	beat(-6, "android")
	beat(-3, "windows")
	beat(0, "android")
	beat(0, "windows")
	for off := -20; off <= 0; off++ {
		if _, err := f.st.Rollup(ctx, "dyd-browser", store.Day(f.now.AddDate(0, 0, off))); err != nil {
			t.Fatal(err)
		}
	}

	rec := f.do("GET", "/v1/stats?app_id=dyd-browser", "", auth)
	if rec.Code != 200 {
		t.Fatalf("stats: %d %s", rec.Code, rec.Body)
	}
	var st statsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}

	for _, q := range []string{"", "&platform=android", "&platform=windows"} {
		rec = f.do("GET", "/v1/stats/history?app_id=dyd-browser&days=30"+q, "", auth)
		if rec.Code != 200 {
			t.Fatalf("history %q: %d %s", q, rec.Code, rec.Body)
		}
		var body struct {
			Days []historyDay `json:"days"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Days) == 0 {
			t.Fatalf("history %q empty", q)
		}
		last := body.Days[len(body.Days)-1]
		if last.Day != st.Day {
			t.Fatalf("history %q last day %s != stats day %s", q, last.Day, st.Day)
		}
		want := [5]int64{st.DAU, st.WAU, st.MAU, st.Total, st.NewDevices}
		if q != "" {
			plat := q[len("&platform="):]
			found := false
			for _, p := range st.Platforms {
				if p.Platform == plat {
					want = [5]int64{p.DAU, p.WAU, p.MAU, p.Total, p.NewDevices}
					found = true
				}
			}
			if !found {
				t.Fatalf("platform %s missing from stats", plat)
			}
		}
		if got := [5]int64{last.DAU, last.WAU, last.MAU, last.Total, last.NewDevices}; got != want {
			t.Errorf("history %q last day %v != current stats %v", q, got, want)
		}
		for _, d := range body.Days {
			var sum [5]int64
			for _, p := range d.Platforms {
				sum[0] += p.DAU
				sum[1] += p.WAU
				sum[2] += p.MAU
				sum[3] += p.Total
				sum[4] += p.NewDevices
			}
			if got := [5]int64{d.DAU, d.WAU, d.MAU, d.Total, d.NewDevices}; sum != got {
				t.Errorf("history %q %s platform sums %v != day %v", q, d.Day, sum, got)
			}
		}
	}
}
