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
}
