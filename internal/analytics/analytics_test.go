package analytics_test

import (
	"math"
	"testing"
	"time"

	"github.com/josephferrero/garmin-telemetry/internal/analytics"
	"github.com/josephferrero/garmin-telemetry/internal/db"
)

func TestComputeTRIMP(t *testing.T) {
	// Zero load when avgHR <= restingHR.
	if got := analytics.ComputeTRIMP(3600, 50, 55, 185); got != 0 {
		t.Fatalf("got %f, want 0", got)
	}
	// 60 min at ~50% HRR (avg=120, rest=55, max=185 -> hrr=0.5) => 60 * 0.5 * 0.64 * exp(0.96) ~ 50.15
	got := analytics.ComputeTRIMP(3600, 120, 55, 185)
	if math.Abs(got-50.15) > 0.2 {
		t.Fatalf("TRIMP = %f, want ~50.15", got)
	}
}

func TestAutonomicBaselineAndZScore(t *testing.T) {
	var sums []db.DailySummary
	var hrvs []db.DailyHRV
	start := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)

	// 20 days alternating 50 / 60 ms -> mean=55, sample SD ~ 5.13, RHR alternating 50 / 54 -> mean=52
	for i := range 20 {
		d := start.AddDate(0, 0, i).Format("2006-01-02")
		hrv := 50.0
		rhr := 50
		if i%2 == 1 {
			hrv = 60.0
			rhr = 54
		}
		hrvs = append(hrvs, db.DailyHRV{CalendarDate: d, LastNightAvg: hrv})
		sums = append(sums, db.DailySummary{CalendarDate: d, RestingHR: rhr, AvgHR: float64(rhr) + 14.0})
	}
	// Day 21: sharp drop in HRV (42) and spike in RHR (58).
	d21 := start.AddDate(0, 0, 20).Format("2006-01-02")
	hrvs = append(hrvs, db.DailyHRV{CalendarDate: d21, LastNightAvg: 42})
	sums = append(sums, db.DailySummary{CalendarDate: d21, RestingHR: 58, AvgHR: 78})

	auto := analytics.BuildAutonomicSeries(sums, hrvs, map[string]analytics.DailyLoad{})
	if len(auto.Days) != 21 {
		t.Fatalf("days = %d, want 21", len(auto.Days))
	}
	if auto.Days[0].HasHRVBase {
		t.Fatal("day 0 should not have baseline yet")
	}
	last := auto.Latest
	if !last.HasAvgHR || last.AvgHR != 78 || last.AvgHR7d <= 65 {
		t.Fatalf("expected valid AvgHR and AvgHR7d, got AvgHR=%f AvgHR7d=%f", last.AvgHR, last.AvgHR7d)
	}
	if !last.HasHRVBase || !last.HasRHRBase {
		t.Fatal("day 21 should have 20-day baseline")
	}
	if math.Abs(last.HRVBaseMean-55) > 0.01 {
		t.Fatalf("HRVBaseMean = %f, want 55", last.HRVBaseMean)
	}
	if last.HRVZ >= -2.0 {
		t.Fatalf("expected strong negative HRV Z, got %f", last.HRVZ)
	}
	if last.Quadrant != analytics.QuadrantSympathetic {
		t.Fatalf("Quadrant = %q, want Sympathetic Strain", last.Quadrant)
	}
}

func TestMidnightWrappingSleepAndSocialJetlag(t *testing.T) {
	// Helper: create wall-clock UTC epoch ms (matching Garmin local timestamp encoding).
	ts := func(y int, m time.Month, d, hh, mm int) int64 {
		return time.Date(y, m, d, hh, mm, 0, 0, time.UTC).UnixMilli()
	}

	// Build 7 nights starting Mon 2026-11-30 wake-up:
	// Weekdays: bed 23:00 (300m after 18:00), wake 07:00 (780m) -> midpoint 540m (03:00)
	// Fri/Sat nights (Sat/Sun wake-up): bed 01:00 (420m after 18:00), wake 09:00 (900m) -> midpoint 660m (05:00)
	// Social jetlag should be exactly +120 minutes!
	var rows []db.DailySleep
	for i := range 7 {
		wakeDay := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i)
		bedDay := wakeDay.AddDate(0, 0, -1)
		var bedMS, wakeMS int64
		if wakeDay.Weekday() == time.Saturday || wakeDay.Weekday() == time.Sunday {
			bedMS = ts(wakeDay.Year(), wakeDay.Month(), wakeDay.Day(), 1, 0)
			wakeMS = ts(wakeDay.Year(), wakeDay.Month(), wakeDay.Day(), 9, 0)
		} else {
			bedMS = ts(bedDay.Year(), bedDay.Month(), bedDay.Day(), 23, 0)
			wakeMS = ts(wakeDay.Year(), wakeDay.Month(), wakeDay.Day(), 7, 0)
		}
		rows = append(rows, db.DailySleep{
			CalendarDate:      wakeDay.Format("2006-01-02"),
			SleepStartLocalMS: bedMS,
			SleepEndLocalMS:   wakeMS,
			SleepSeconds:      7*3600 + 30*60,
			AwakeSeconds:      30 * 60,
		})
	}

	ss := analytics.BuildSleepSummary(rows)
	if math.Abs(ss.SocialJetlagMin-120.0) > 0.1 {
		t.Fatalf("SocialJetlagMin = %f, want 120", ss.SocialJetlagMin)
	}
	if analytics.FormatOffset1800(300) != "23:00" {
		t.Fatalf("FormatOffset1800(300) = %q, want 23:00", analytics.FormatOffset1800(300))
	}
	if analytics.FormatOffset1800(420) != "01:00" {
		t.Fatalf("FormatOffset1800(420) = %q, want 01:00", analytics.FormatOffset1800(420))
	}
}

func TestLagCorrelationsAndPValue(t *testing.T) {
	// Construct 40 days where TRIMP[d] strongly suppresses HRV_Z[d+1] (lag=1).
	var sums []db.DailySummary
	var hrvs []db.DailyHRV
	var acts []db.Activity
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)

	for i := range 45 {
		d := start.AddDate(0, 0, i).Format("2006-01-02")
		trimp := float64((i % 5) * 40) // 0, 40, 80, 120, 160
		// Previous day's TRIMP dictates today's HRV.
		prevTrimp := float64(((i + 4) % 5) * 40)
		hrv := 62.0 - prevTrimp*0.12
		if i < 15 {
			hrv = 54.0 + float64(i%3) // establish baseline
		}
		sums = append(sums, db.DailySummary{CalendarDate: d, RestingHR: 52})
		hrvs = append(hrvs, db.DailyHRV{CalendarDate: d, LastNightAvg: hrv})
		acts = append(acts, db.Activity{
			ActivityID:     int64(i + 1),
			ActivityType:   "hiking",
			CalendarDate:   d,
			StartTimeLocal: d + "T09:00:00",
			TRIMPLoad:      trimp,
		})
	}

	load := analytics.BuildLoadSummary(sums, acts, "all")
	auto := analytics.BuildAutonomicSeries(sums, hrvs, load.ByDate)
	sleep := analytics.BuildSleepSummary(nil)
	mat := analytics.BuildCorrelationMatrix("hrv_z", auto, sleep, load, acts)

	// Row 0 is "trimp", Lag 1 is T+1.
	cell := mat.Rows[0].Cells[1]
	if cell.N < 20 {
		t.Fatalf("expected N >= 20, got %d", cell.N)
	}
	if cell.SpearmanR >= -0.7 || cell.PValue >= 0.001 {
		t.Fatalf("expected strong negative T+1 correlation, got rho=%f p=%f", cell.SpearmanR, cell.PValue)
	}
	if !cell.Strong {
		t.Fatalf("expected cell.Strong=true")
	}
}
