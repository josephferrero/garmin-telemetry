package db_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/josephferrero/garmin-telemetry/internal/db"
)

func TestMigrationsAndIdempotentUpserts(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	err = store.UpsertDailyHRV(ctx, []db.DailyHRV{
		{CalendarDate: "2026-12-01", LastNightAvg: 55, Status: "BALANCED", RawJSON: `{}`},
		{CalendarDate: "2026-12-02", LastNightAvg: 48, Status: "LOW", RawJSON: `{}`},
	})
	if err != nil {
		t.Fatalf("UpsertDailyHRV: %v", err)
	}
	// Upsert same date again with updated value.
	err = store.UpsertDailyHRV(ctx, []db.DailyHRV{
		{CalendarDate: "2026-12-02", LastNightAvg: 52, Status: "BALANCED", RawJSON: `{}`},
	})
	if err != nil {
		t.Fatalf("UpsertDailyHRV update: %v", err)
	}

	hrv, err := store.ListDailyHRV(ctx, "", "")
	if err != nil {
		t.Fatalf("ListDailyHRV: %v", err)
	}
	if len(hrv) != 2 || hrv[1].LastNightAvg != 52 {
		t.Fatalf("unexpected HRV rows: %+v", hrv)
	}

	// Activities + stream save should preserve fit_fetched across activity metadata re-sync.
	err = store.UpsertActivities(ctx, []db.Activity{
		{ActivityID: 10, ActivityName: "Hike", ActivityType: "hiking", StartTimeLocal: "2026-12-01T08:00:00", CalendarDate: "2026-12-01", TRIMPLoad: 80, RawJSON: `{}`},
	})
	if err != nil {
		t.Fatalf("UpsertActivities: %v", err)
	}
	err = store.SaveActivityStream(ctx, db.ActivityStream{
		ActivityID: 10, PointsJSON: `[{"t":0,"hr":110}]`, LapsJSON: `[]`, HRRecovery1m: 22, FetchedAt: 1000,
	}, 100, 200, 300, 0, 0, 95, true)
	if err != nil {
		t.Fatalf("SaveActivityStream: %v", err)
	}
	// Re-sync activity summary without FIT: should keep fit_fetched=1 and trimp=95.
	err = store.UpsertActivities(ctx, []db.Activity{
		{ActivityID: 10, ActivityName: "Hike Updated", ActivityType: "hiking", StartTimeLocal: "2026-12-01T08:00:00", CalendarDate: "2026-12-01", TRIMPLoad: 75, RawJSON: `{}`},
	})
	if err != nil {
		t.Fatalf("UpsertActivities re-sync: %v", err)
	}
	act, err := store.GetActivity(ctx, 10)
	if err != nil || !act.FITFetched || act.TRIMPLoad != 95 || !act.HasGPS || act.ActivityName != "Hike Updated" {
		t.Fatalf("unexpected activity after re-sync: %+v err=%v", act, err)
	}

	// Daily summaries should preserve avg_hr when re-upserted with avg_hr=0.
	if err := store.UpsertDailySummaries(ctx, []db.DailySummary{
		{CalendarDate: "2026-12-01", RestingHR: 52, MinHR: 48, MaxHR: 145, RawJSON: `{}`},
		{CalendarDate: "2026-12-02", RestingHR: 53, MinHR: 49, MaxHR: 138, RawJSON: `{}`},
	}); err != nil {
		t.Fatalf("UpsertDailySummaries: %v", err)
	}
	if err := store.UpdateDailyAvgHR(ctx, "2026-12-01", 67.4); err != nil {
		t.Fatalf("UpdateDailyAvgHR: %v", err)
	}
	// Re-upsert with AvgHR=0 -> should preserve 67.4.
	if err := store.UpsertDailySummaries(ctx, []db.DailySummary{
		{CalendarDate: "2026-12-01", RestingHR: 51, MinHR: 47, MaxHR: 146, RawJSON: `{}`},
	}); err != nil {
		t.Fatalf("UpsertDailySummaries re-sync: %v", err)
	}
	sums, err := store.ListDailySummaries(ctx, "", "")
	if err != nil || len(sums) != 2 || sums[0].AvgHR != 67.4 || sums[0].RestingHR != 51 {
		t.Fatalf("unexpected summaries after avg_hr preserve: %+v err=%v", sums, err)
	}
	missing, err := store.ListDatesMissingAvgHR(ctx, "", "")
	if err != nil || len(missing) != 1 || missing[0] != "2026-12-02" {
		t.Fatalf("unexpected missing avg_hr dates: %v err=%v", missing, err)
	}

	// Intraday raw tables & missing-date queries.
	if err := store.UpsertIntradayHR(ctx, "2026-12-01", 67.4, `{"heartRateValues":[]}`); err != nil {
		t.Fatalf("UpsertIntradayHR: %v", err)
	}
	if err := store.UpsertIntradayHRV(ctx, "2026-12-01", `{"hrvReadings":[]}`); err != nil {
		t.Fatalf("UpsertIntradayHRV: %v", err)
	}
	if err := store.UpsertIntradaySleep(ctx, "2026-12-01", `{"sleepMovement":[]}`); err != nil {
		t.Fatalf("UpsertIntradaySleep: %v", err)
	}
	rawHR, err := store.GetIntradayHR(ctx, "2026-12-01")
	if err != nil || rawHR == "" {
		t.Fatalf("GetIntradayHR: %q err=%v", rawHR, err)
	}
	missHR, err := store.ListDatesMissingIntradayHR(ctx, "", "")
	if err != nil || len(missHR) != 1 || missHR[0] != "2026-12-02" {
		t.Fatalf("ListDatesMissingIntradayHR: %v err=%v", missHR, err)
	}
	missFIT, err := store.ListActivitiesMissingFIT(ctx)
	if err != nil || len(missFIT) != 0 {
		t.Fatalf("ListActivitiesMissingFIT: %v err=%v", missFIT, err)
	}
	cov, err := store.GetCoverageStats(ctx)
	if err != nil || cov.IntradayHRDays != 1 || cov.IntradayHRVDays != 1 || cov.IntradaySleepDays != 1 {
		t.Fatalf("CoverageStats intraday counts: %+v err=%v", cov, err)
	}
}
