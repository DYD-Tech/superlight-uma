package server

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/DYD-Tech/superlight-uma/internal/store"
)

func TestPlatformVersionsSumToStats(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	n := 0
	beat := func(dayOffset int, platform, version string) {
		t.Helper()
		n++
		if err := f.st.RecordHeartbeat(ctx, store.Heartbeat{
			AppID: "dyd-browser", DeviceID: fmt.Sprintf("00000000-0000-4000-8000-%012d", n),
			Platform: platform, Version: version, At: f.now.AddDate(0, 0, dayOffset),
		}); err != nil {
			t.Fatal(err)
		}
	}
	beat(-20, "android", "0.5.1")
	beat(-10, "windows", "0.6.11")
	beat(-6, "android", "0.6.11")
	beat(-3, "windows", "")
	beat(0, "android", "0.6.12")
	beat(0, "windows", "0.6.11")
	beat(0, "android", "0.6.12")

	rec := f.do("GET", "/v1/stats?app_id=dyd-browser", "", auth)
	if rec.Code != 200 {
		t.Fatalf("stats: %d %s", rec.Code, rec.Body)
	}
	var st statsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.PlatformVersions == nil {
		t.Fatal("platform_versions missing")
	}

	for _, q := range []string{"", "&platform=android", "&platform=windows"} {
		rec = f.do("GET", "/v1/stats?app_id=dyd-browser"+q, "", auth)
		if rec.Code != 200 {
			t.Fatalf("stats %q: %d %s", q, rec.Code, rec.Body)
		}
		var body statsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		want := [5]int64{body.DAU, body.WAU, body.MAU, body.Total, body.NewDevices}
		var sum [5]int64
		byVersion := map[string][5]int64{}
		for _, p := range body.PlatformVersions {
			if q != "" && "&platform="+p.Platform != q {
				t.Errorf("%q: unexpected platform %q", q, p.Platform)
			}
			sum[0] += p.DAU
			sum[1] += p.WAU
			sum[2] += p.MAU
			sum[3] += p.Total
			sum[4] += p.NewDevices
			v := byVersion[p.Version]
			byVersion[p.Version] = [5]int64{v[0] + p.DAU, v[1] + p.WAU, v[2] + p.MAU, v[3] + p.Total, v[4] + p.NewDevices}
		}
		if sum != want {
			t.Errorf("stats %q: platform_versions sums %v != tiles %v", q, sum, want)
		}
		for _, v := range body.Versions {
			got, ok := byVersion[v.Version]
			if !ok {
				t.Errorf("stats %q: version %q missing from platform_versions", q, v.Version)
				continue
			}
			if wantV := [5]int64{v.DAU, v.WAU, v.MAU, v.Total, v.NewDevices}; got != wantV {
				t.Errorf("stats %q: version %q platform sum %v != versions %v", q, v.Version, got, wantV)
			}
		}
	}
}
