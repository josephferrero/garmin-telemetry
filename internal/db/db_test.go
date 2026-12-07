package db_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
	if err := store.UpsertDailyMaxMET(ctx, []db.DailyMaxMET{{CalendarDate: "2026-12-01", VO2Max: 52.4, MaxMET: 14.9, FitnessAge: 28, RawJSON: `{}`}}); err != nil {
		t.Fatalf("UpsertDailyMaxMET: %v", err)
	}
	if err := store.UpsertDailyFitnessAge(ctx, db.DailyFitnessAge{CalendarDate: "2026-12-01", ChronologicalAge: 34, FitnessAge: 29.5, AchievableAge: 27, RawJSON: `{}`}); err != nil {
		t.Fatalf("UpsertDailyFitnessAge: %v", err)
	}
	if err := store.UpsertDailySpO2(ctx, db.DailySpO2{CalendarDate: "2026-12-01", AvgSpO2: 97.5, LowestSpO2: 93, LatestSpO2: 98, RawJSON: `{"averageSpO2":97.5}`}); err != nil {
		t.Fatalf("UpsertDailySpO2: %v", err)
	}
	if err := store.UpsertDailyBodyBattery(ctx, []db.DailyBodyBattery{{CalendarDate: "2026-12-01", Charged: 65, Drained: 55, Highest: 90, Lowest: 25, RawJSON: `{}`}}); err != nil {
		t.Fatalf("UpsertDailyBodyBattery: %v", err)
	}
	if err := store.UpsertDailyHydration(ctx, []db.DailyHydration{{CalendarDate: "2026-12-01", ValueML: 2400, GoalML: 2500, RawJSON: `{}`}}); err != nil {
		t.Fatalf("UpsertDailyHydration: %v", err)
	}
	// Recording an empty sentinel '{}' on 2026-12-02 should exclude it from ListDatesMissingAvgHR.
	if err := store.UpsertIntradayHR(ctx, "2026-12-02", 0, "{}"); err != nil {
		t.Fatalf("UpsertIntradayHR sentinel: %v", err)
	}
	if missAfter, err := store.ListDatesMissingAvgHR(ctx, "", ""); err != nil || len(missAfter) != 0 {
		t.Fatalf("expected 0 missing avg_hr after sentinel, got %v err=%v", missAfter, err)
	}
	vo2, fa, spo2 := store.GetLatestVitals(ctx)
	if vo2 != 52.4 || fa != 29.5 || spo2 != 97.5 {
		t.Fatalf("unexpected GetLatestVitals: vo2=%v fa=%v spo2=%v", vo2, fa, spo2)
	}

	cov, err := store.GetCoverageStats(ctx)
	if err != nil || cov.IntradayHRDays != 1 || cov.IntradayHRVDays != 1 || cov.IntradaySleepDays != 1 || cov.MaxMETDays != 1 || cov.FitnessAgeDays != 1 || cov.SpO2Days != 1 || cov.BodyBatteryDays != 1 || cov.HydrationDays != 1 {
		t.Fatalf("CoverageStats counts: %+v err=%v", cov, err)
	}
}

func TestIntradayQueriesCacheVersionAndFitnessAge(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	ctx := context.Background()

	// Empty DB checks.
	if _, err := store.GetLatestFitnessAge(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetLatestFitnessAge empty = %v, want sql.ErrNoRows", err)
	}
	verEmpty, err := store.GetIntradayCacheVersion(ctx)
	if err != nil || verEmpty != "0:0:0:0" {
		t.Fatalf("GetIntradayCacheVersion empty = %q err=%v, want 0:0:0:0", verEmpty, err)
	}
	if rows, err := store.ListIntradayHRV(ctx, "", ""); err != nil || len(rows) != 0 {
		t.Fatalf("ListIntradayHRV empty = %v err=%v", rows, err)
	}
	if rows, err := store.ListIntradayHR(ctx, "", ""); err != nil || len(rows) != 0 {
		t.Fatalf("ListIntradayHR empty = %v err=%v", rows, err)
	}

	// Insert fitness age rows including a zero row that must be ignored.
	if err := store.UpsertDailyFitnessAge(ctx, db.DailyFitnessAge{
		CalendarDate: "2026-12-01", ChronologicalAge: 35, FitnessAge: 30.2, AchievableAge: 28.0, RawJSON: `{"a":1}`,
	}); err != nil {
		t.Fatalf("UpsertDailyFitnessAge 1: %v", err)
	}
	if err := store.UpsertDailyFitnessAge(ctx, db.DailyFitnessAge{
		CalendarDate: "2026-12-03", ChronologicalAge: 35, FitnessAge: 0, AchievableAge: 28.0, RawJSON: `{}`,
	}); err != nil {
		t.Fatalf("UpsertDailyFitnessAge 2: %v", err)
	}
	if err := store.UpsertDailyFitnessAge(ctx, db.DailyFitnessAge{
		CalendarDate: "2026-12-02", ChronologicalAge: 35, FitnessAge: 29.8, AchievableAge: 27.5, RawJSON: `{"a":2}`,
	}); err != nil {
		t.Fatalf("UpsertDailyFitnessAge 3: %v", err)
	}
	fa, err := store.GetLatestFitnessAge(ctx)
	if err != nil {
		t.Fatalf("GetLatestFitnessAge: %v", err)
	}
	if fa.CalendarDate != "2026-12-02" || fa.FitnessAge != 29.8 || fa.ChronologicalAge != 35 || fa.AchievableAge != 27.5 {
		t.Fatalf("unexpected GetLatestFitnessAge: %+v", fa)
	}

	// Insert intraday HR and HRV rows including '{}' sentinels (excluded from List*).
	if err := store.UpsertIntradayHRV(ctx, "2026-12-03", `{"hrvReadings":[{"hrvValue":62}]}`); err != nil {
		t.Fatalf("UpsertIntradayHRV 1: %v", err)
	}
	if err := store.UpsertIntradayHRV(ctx, "2026-12-01", `{"hrvReadings":[{"hrvValue":55}]}`); err != nil {
		t.Fatalf("UpsertIntradayHRV 2: %v", err)
	}
	if err := store.UpsertIntradayHRV(ctx, "2026-12-02", `{}`); err != nil {
		t.Fatalf("UpsertIntradayHRV sentinel: %v", err)
	}

	if err := store.UpsertIntradayHR(ctx, "2026-12-02", 64, `{"heartRateValues":[[1000,52]]}`); err != nil {
		t.Fatalf("UpsertIntradayHR 1: %v", err)
	}
	if err := store.UpsertIntradayHR(ctx, "2026-12-01", 62, `{"heartRateValues":[[500,50]]}`); err != nil {
		t.Fatalf("UpsertIntradayHR 2: %v", err)
	}
	if err := store.UpsertIntradayHR(ctx, "2026-12-03", 0, `{}`); err != nil {
		t.Fatalf("UpsertIntradayHR sentinel: %v", err)
	}

	hrvRows, err := store.ListIntradayHRV(ctx, "", "")
	if err != nil {
		t.Fatalf("ListIntradayHRV: %v", err)
	}
	if len(hrvRows) != 2 || hrvRows[0].CalendarDate != "2026-12-01" || hrvRows[1].CalendarDate != "2026-12-03" {
		t.Fatalf("unexpected ListIntradayHRV: %+v", hrvRows)
	}
	hrvRange, err := store.ListIntradayHRV(ctx, "2026-12-02", "2026-12-03")
	if err != nil || len(hrvRange) != 1 || hrvRange[0].CalendarDate != "2026-12-03" {
		t.Fatalf("unexpected ListIntradayHRV range: %+v err=%v", hrvRange, err)
	}

	hrRows, err := store.ListIntradayHR(ctx, "", "")
	if err != nil {
		t.Fatalf("ListIntradayHR: %v", err)
	}
	if len(hrRows) != 2 || hrRows[0].CalendarDate != "2026-12-01" || hrRows[1].CalendarDate != "2026-12-02" {
		t.Fatalf("unexpected ListIntradayHR: %+v", hrRows)
	}
	hrRange, err := store.ListIntradayHR(ctx, "2026-12-02", "2026-12-02")
	if err != nil || len(hrRange) != 1 || hrRange[0].CalendarDate != "2026-12-02" {
		t.Fatalf("unexpected ListIntradayHR range: %+v err=%v", hrRange, err)
	}

	verAfter, err := store.GetIntradayCacheVersion(ctx)
	if err != nil {
		t.Fatalf("GetIntradayCacheVersion: %v", err)
	}
	if verAfter == verEmpty {
		t.Fatalf("expected cache version to change after inserts, still %q", verAfter)
	}
	// Verify count portions (3 rows in each table including sentinel) and positive timestamps.
	var hrvC, hrvTS, hrC, hrTS int64
	if _, err := fmt.Sscanf(verAfter, "%d:%d:%d:%d", &hrvC, &hrvTS, &hrC, &hrTS); err != nil {
		t.Fatalf("parse cache version %q: %v", verAfter, err)
	}
	if hrvC != 3 || hrC != 3 || hrvTS <= 0 || hrTS <= 0 {
		t.Fatalf("unexpected cache version components %q: hrv=(%d,%d) hr=(%d,%d)", verAfter, hrvC, hrvTS, hrC, hrTS)
	}
}
