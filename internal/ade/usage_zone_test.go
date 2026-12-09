package ade

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

// usageZoneState has one live session with a ledger row every `step` across
// [start, end), each with input = its index + 1 so a dropped or duplicated row
// changes the sums.
func usageZoneState(t *testing.T, start, end time.Time, step time.Duration) (*http.ServeMux, []int64) {
	t.Helper()
	s, _ := historyTestState(t, "v2", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	db, ledger := openUsageTestDB(t, filepath.Join(t.TempDir(), "projects.sqlite"))
	t.Cleanup(func() { db.Close() })
	s.usage = ledger
	row := s.sessions["provider~ses_one"]
	var records []usageRecord
	var instants []int64
	for at := start; at.Before(end); at = at.Add(step) {
		record, _ := nativeUsageRecord(usageItem(fmt.Sprintf("msg_%06d", len(records)), at.UnixMilli(), int64(len(records)+1)))
		records = append(records, record)
		instants = append(instants, at.UnixMilli())
	}
	if err := ledger.save(context.Background(), row, nil, records); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.usageRoutes(mux)
	return mux, instants
}

// civilBucket computes a row's bucket key from its local calendar date alone,
// independently of the server's instant arithmetic.
func civilBucket(ms int64, loc *time.Location, bucket string) string {
	y, m, d := time.UnixMilli(ms).In(loc).Date()
	date := time.Date(y, m, d, 12, 0, 0, 0, time.UTC)
	switch bucket {
	case "week":
		date = date.AddDate(0, 0, -((int(date.Weekday()) + 6) % 7))
	case "month":
		date = time.Date(y, m, 1, 12, 0, 0, 0, time.UTC)
	}
	return date.Format(time.DateOnly)
}

// checkUsageZone asserts that totals, buckets and breakdowns all account for
// exactly the rows whose local date falls in [from, to], in every bucket size.
func checkUsageZone(t *testing.T, mux *http.ServeMux, instants []int64, zone, from, to string) {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	for _, bucket := range []string{"day", "week", "month"} {
		var out usageTestSummary
		usageGET(t, mux, "/api/usage/summary?from="+from+"&to="+to+"&tz="+zone+"&bucket="+bucket, 200, &out)
		wantTurns := map[string]int{}
		wantTotal := map[string]int64{}
		var turns int
		var total int64
		for i, at := range instants {
			day := time.UnixMilli(at).In(loc).Format(time.DateOnly)
			if day < from || day > to {
				continue
			}
			key := civilBucket(at, loc, bucket)
			wantTurns[key]++
			wantTotal[key] += turnTotal(int64(i + 1))
			turns++
			total += turnTotal(int64(i + 1))
		}
		if out.Totals.Turns != turns || out.Totals.Total != total {
			t.Fatalf("%s %s: totals %d turns / %d tokens, want %d / %d", zone, bucket, out.Totals.Turns, out.Totals.Total, turns, total)
		}
		seen := map[string]bool{}
		var sumTurns int
		var sumTotal int64
		prev := ""
		for _, b := range out.Buckets {
			if seen[b.Key] || b.Key <= prev {
				t.Fatalf("%s %s: duplicate or unordered bucket %s after %s", zone, bucket, b.Key, prev)
			}
			seen[b.Key], prev = true, b.Key
			if b.Turns != wantTurns[b.Key] || b.Total != wantTotal[b.Key] {
				t.Fatalf("%s %s: bucket %s has %d turns / %d, want %d / %d", zone, bucket, b.Key, b.Turns, b.Total, wantTurns[b.Key], wantTotal[b.Key])
			}
			if y, m, d := time.UnixMilli(b.Start).In(loc).Date(); time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Format(time.DateOnly) != b.Key {
				t.Fatalf("%s %s: bucket %s starts on local %s", zone, bucket, b.Key, time.UnixMilli(b.Start).In(loc))
			}
			sumTurns += b.Turns
			sumTotal += b.Total
		}
		for key := range wantTurns {
			if !seen[key] {
				t.Fatalf("%s %s: bucket %s missing", zone, bucket, key)
			}
		}
		if bucket == "day" {
			fromDay, _ := time.Parse(time.DateOnly, from)
			toDay, _ := time.Parse(time.DateOnly, to)
			if days := int(toDay.Sub(fromDay).Hours()/24) + 1; len(out.Buckets) != days {
				t.Fatalf("%s: %d day buckets for %d days", zone, len(out.Buckets), days)
			}
		}
		if sumTurns != out.Totals.Turns || sumTotal != out.Totals.Total {
			t.Fatalf("%s %s: buckets sum to %d / %d, totals %d / %d", zone, bucket, sumTurns, sumTotal, out.Totals.Turns, out.Totals.Total)
		}
		for dim, groups := range out.Breakdowns {
			var gTurns int
			var gTotal int64
			for _, g := range groups {
				gTurns += g.Turns
				gTotal += g.Total
			}
			if gTurns != out.Totals.Turns || gTotal != out.Totals.Total {
				t.Fatalf("%s %s: %s breakdown sums to %d / %d", zone, bucket, dim, gTurns, gTotal)
			}
		}
	}
}

// Zones that skip local midnight (Santiago, Beirut, Havana, Cairo) and zones
// with ordinary spring-forward and fall-back days must count every row once.
func TestUsageBucketsCountEveryRowAcrossClockChanges(t *testing.T) {
	start := time.Date(2025, 12, 25, 0, 0, 0, 0, time.UTC)
	mux, instants := usageZoneState(t, start, time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC), 5*time.Hour+7*time.Minute)
	for _, zone := range []string{"UTC", "Asia/Seoul", "America/Santiago", "Asia/Beirut", "America/Havana", "Africa/Cairo",
		"America/New_York", "Europe/Berlin", "Australia/Lord_Howe", "America/Asuncion"} {
		checkUsageZone(t, mux, instants, zone, "2026-01-01", "2026-12-31")
	}
	// Narrow ranges that start or end on a clock-change day.
	for _, tc := range []struct{ zone, from, to string }{
		{"America/Santiago", "2026-09-01", "2026-09-10"}, // midnight skipped on 6 Sep
		{"America/Santiago", "2026-09-06", "2026-09-06"},
		{"America/Santiago", "2026-04-04", "2026-04-05"}, // fall back
		{"America/New_York", "2026-03-08", "2026-03-08"}, // spring forward
		{"America/New_York", "2026-11-01", "2026-11-01"}, // fall back
		{"Asia/Beirut", "2026-03-28", "2026-03-30"},
	} {
		checkUsageZone(t, mux, instants, tc.zone, tc.from, tc.to)
	}
}

// The reviewer's reproduction: three turns in Santiago around the September
// clock change must all count.
func TestUsageSantiagoMidnightChangeKeepsEveryTurn(t *testing.T) {
	s, _ := historyTestState(t, "v2", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	db, ledger := openUsageTestDB(t, filepath.Join(t.TempDir(), "projects.sqlite"))
	t.Cleanup(func() { db.Close() })
	s.usage = ledger
	loc, _ := time.LoadLocation("America/Santiago")
	row := s.sessions["provider~ses_one"]
	for i, day := range []int{4, 7, 8} {
		record, _ := nativeUsageRecord(usageItem(fmt.Sprintf("msg_%d", i), time.Date(2026, 9, day, 12, 0, 0, 0, loc).UnixMilli(), 100))
		if err := ledger.save(context.Background(), row, nil, []usageRecord{record}); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	s.usageRoutes(mux)
	var out usageTestSummary
	usageGET(t, mux, "/api/usage/summary?from=2026-09-01&to=2026-09-10&tz=America/Santiago", 200, &out)
	if out.Totals.Turns != 3 || out.Totals.Total != 3*turnTotal(100) || len(out.Buckets) != 10 {
		t.Fatalf("totals %+v, %d buckets", out.Totals, len(out.Buckets))
	}
	if out.Buckets[5].Key != "2026-09-06" || out.Buckets[6].Key != "2026-09-07" || out.Buckets[6].Turns != 1 {
		t.Fatalf("%+v", out.Buckets)
	}
}
