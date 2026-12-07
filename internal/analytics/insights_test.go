package analytics_test

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/josephferrero/garmin-telemetry/internal/analytics"
	"github.com/josephferrero/garmin-telemetry/internal/db"
)

func TestMatchesSportFilterAndSportCategory(t *testing.T) {
	filterCases := []struct {
		actType string
		filter  string
		want    bool
	}{
		{"road_biking", "cycling", true},
		{"gravel_cycling", "cycling", true},
		{"mountain_biking", "cycling", true},
		{"mtb", "cycling", true},
		{"mountain_biking", "hiking", false},
		{"trail_running", "running", true},
		{"trail_running", "hiking", false},
		{"treadmill_running", "running", true},
		{"jogging", "running", true},
		{"hiking", "hiking", true},
		{"mountaineering", "hiking", true},
		{"strength_training", "strength", true},
		{"walking", "walking", true},
		{"yoga", "other", true},
		{"lap_swimming", "other", true},
		{"cycling", "other", false},
		{"running", "other", false},
		{"hiking", "other", false},
	}
	for _, tc := range filterCases {
		if got := analytics.MatchesSportFilter(tc.actType, tc.filter); got != tc.want {
			t.Errorf("MatchesSportFilter(%q, %q) = %v, want %v", tc.actType, tc.filter, got, tc.want)
		}
	}

	catCases := []struct {
		actType string
		want    string
	}{
		{"mountain_biking", "Mountain Biking"},
		{"mtb", "Mountain Biking"},
		{"road_biking", "Cycling"},
		{"gravel_cycling", "Cycling"},
		{"trail_running", "Running"},
		{"treadmill_running", "Running"},
		{"hiking", "Hiking"},
		{"strength_training", "Strength"},
		{"walking", "Walking"},
		{"indoor_cardio", "Indoor Cardio"},
		{"elliptical", "Indoor Cardio"},
		{"indoor_rowing", "Indoor Cardio"},
		{"stair_climbing", "Indoor Cardio"},
		{"yoga", "Yoga"},
		{"lap_swimming", "Lap Swimming"},
		{"other", "Other"},
		{"", "Other"},
	}
	for _, tc := range catCases {
		if got := analytics.SportCategory(tc.actType); got != tc.want {
			t.Errorf("SportCategory(%q) = %q, want %q", tc.actType, got, tc.want)
		}
	}
}

func TestBuildOvernightSummaryAndPerformance(t *testing.T) {
	// Empty input safety.
	empty := analytics.BuildOvernightSummary(nil, nil, nil)
	if len(empty.Nights) != 0 || empty.ByDate == nil || empty.MedianNadirClock != "" {
		t.Fatalf("unexpected empty OvernightSummary: %+v", empty)
	}

	// Test timezone offset, prevDate+curDate HR pairing, null/out-of-range filtering, and HRV halves.
	// Sleep: 2026-12-01 23:00 local -> 2026-12-02 07:00 local (UTC-5 => GMT is +5h).
	localOffsetMS := int64(-5 * 3600 * 1000)
	bedLocal := time.Date(2026, 12, 1, 23, 0, 0, 0, time.UTC)
	wakeLocal := time.Date(2026, 12, 2, 7, 0, 0, 0, time.UTC)
	nadirLocal := time.Date(2026, 12, 2, 3, 30, 0, 0, time.UTC)

	bedGMTMS := bedLocal.UnixMilli() - localOffsetMS
	wakeGMTMS := wakeLocal.UnixMilli() - localOffsetMS
	nadirGMTMS := nadirLocal.UnixMilli() - localOffsetMS

	sleepRaw, _ := json.Marshal(map[string]any{
		"dailySleepDTO": map[string]any{
			"sleepStartTimestampGMT":   bedGMTMS,
			"sleepStartTimestampLocal": bedLocal.UnixMilli(),
			"sleepEndTimestampGMT":     wakeGMTMS,
			"sleepEndTimestampLocal":   wakeLocal.UnixMilli(),
		},
	})

	sleeps := []db.DailySleep{
		{
			CalendarDate:      "2026-12-02",
			SleepStartLocalMS: bedLocal.UnixMilli(),
			SleepEndLocalMS:   wakeLocal.UnixMilli(),
			RawJSON:           string(sleepRaw),
		},
	}

	// Put an out-of-range BPM (20) inside sleep, a valid pre-sleep lower BPM outside window,
	// a null reading, and the true nadir at 03:30 local (44 bpm).
	hrPrevRaw, _ := json.Marshal(map[string]any{
		"heartRateValues": []any{
			[]any{bedGMTMS - 60*60*1000, 40}, // before sleep window -> must ignore
			[]any{bedGMTMS + 10*60*1000, 56},
			[]any{bedGMTMS + 20*60*1000, nil},
		},
	})
	hrCurRaw, _ := json.Marshal(map[string]any{
		"heartRateValues": []any{
			[]any{nadirGMTMS - 30*60*1000, 20}, // invalid < 30 -> must ignore
			[]any{nadirGMTMS, 44},              // true nadir at 03:30 local
			[]any{nadirGMTMS + 30*60*1000, 49},
			[]any{wakeGMTMS + 10*60*1000, 41}, // after wake -> must ignore
		},
	})
	hrvRaw, _ := json.Marshal(map[string]any{
		"hrvReadings": []map[string]any{
			{"hrvValue": 0}, // ignored
			{"hrvValue": 40},
			{"hrvValue": 44},
			{"hrvValue": 52},
			{"hrvValue": 56},
		},
	})

	ov := analytics.BuildOvernightSummary(
		sleeps,
		[]db.IntradayRawRow{{CalendarDate: "2026-12-02", RawJSON: string(hrvRaw)}},
		[]db.IntradayRawRow{
			{CalendarDate: "2026-12-01", RawJSON: string(hrPrevRaw)},
			{CalendarDate: "2026-12-02", RawJSON: string(hrCurRaw)},
		},
	)
	if len(ov.Nights) != 1 || ov.NightsWithHR != 1 || ov.NightsWithHRV != 1 {
		t.Fatalf("unexpected counts: %+v", ov)
	}
	n := ov.Nights[0]
	if !n.HasHR || n.HRNadirBPM != 44 || n.HRNadirClock != "03:30" {
		t.Fatalf("unexpected HR nadir: %+v", n)
	}
	if !n.HasHRV || n.HRVFirstHalf != 42 || n.HRVSecondHalf != 54 || n.HRVSlope != 12 || !n.EarlyDropDeficit {
		t.Fatalf("unexpected HRV halves: %+v", n)
	}
	if ov.MedianNadirClock != "03:30" || ov.Recent7dNadirClock != "03:30" {
		t.Fatalf("unexpected summary clocks: %+v", ov)
	}

	// Benchmark 256 days of realistic intraday payloads (< 500ms).
	const numDays = 256
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	benchSleeps := make([]db.DailySleep, 0, numDays)
	benchHR := make([]db.IntradayRawRow, 0, numDays)
	benchHRV := make([]db.IntradayRawRow, 0, numDays)

	for i := range numDays {
		d := start.AddDate(0, 0, i)
		dStr := d.Format("2006-01-02")
		bed := d.Add(-1 * time.Hour)
		wake := d.Add(7 * time.Hour)
		benchSleeps = append(benchSleeps, db.DailySleep{
			CalendarDate:      dStr,
			SleepStartLocalMS: bed.UnixMilli(),
			SleepEndLocalMS:   wake.UnixMilli(),
		})

		hrPairs := make([][2]int64, 720)
		dayStartMS := d.UnixMilli()
		for j := range 720 {
			hrPairs[j] = [2]int64{dayStartMS + int64(j)*120*1000, int64(50 + (j % 30))}
		}
		hrBytes, _ := json.Marshal(map[string]any{"heartRateValues": hrPairs})
		benchHR = append(benchHR, db.IntradayRawRow{CalendarDate: dStr, RawJSON: string(hrBytes)})

		hrvItems := make([]map[string]float64, 90)
		for j := range 90 {
			hrvItems[j] = map[string]float64{"hrvValue": 48 + float64(j)/10.0}
		}
		hrvBytes, _ := json.Marshal(map[string]any{"hrvReadings": hrvItems})
		benchHRV = append(benchHRV, db.IntradayRawRow{CalendarDate: dStr, RawJSON: string(hrvBytes)})
	}

	t0 := time.Now()
	benchOut := analytics.BuildOvernightSummary(benchSleeps, benchHRV, benchHR)
	elapsed := time.Since(t0)
	if benchOut.NightsWithHR != numDays || benchOut.NightsWithHRV != numDays {
		t.Fatalf("256d parse counts = (%d, %d), want (%d, %d)", benchOut.NightsWithHR, benchOut.NightsWithHRV, numDays, numDays)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("256d BuildOvernightSummary took %v, want < 500ms", elapsed)
	}
}

func TestBuildInsightsEmptyAndFullReport(t *testing.T) {
	// Empty safety: zero panics, zero NaNs, 7 weekday buckets, 6 lag points.
	emptyReport := analytics.BuildInsights(
		analytics.BuildAutonomicSeries(nil, nil, nil),
		analytics.BuildSleepSummary(nil),
		analytics.BuildLoadSummary(nil, nil, "all"),
		analytics.BuildOvernightSummary(nil, nil, nil),
		nil,
		db.UserBiometrics{},
	)
	if emptyReport.Brief.Status == "" || len(emptyReport.WeeklyRhythm) != 7 || len(emptyReport.ChronicLags) != 6 {
		t.Fatalf("unexpected empty report shape: brief=%+v rhythm=%d lags=%d",
			emptyReport.Brief, len(emptyReport.WeeklyRhythm), len(emptyReport.ChronicLags))
	}
	for _, pt := range emptyReport.ChronicLags {
		if math.IsNaN(pt.HRVRho) || math.IsNaN(pt.RHRRho) {
			t.Fatalf("NaN in empty ChronicLags: %+v", pt)
		}
	}

	// Build a rich 70-day dataset triggering all 8 insight generators.
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	var sums []db.DailySummary
	var hrvs []db.DailyHRV
	var sleeps []db.DailySleep
	var acts []db.Activity
	var ovHRV []db.IntradayRawRow
	var ovHR []db.IntradayRawRow

	for i := range 70 {
		day := start.AddDate(0, 0, i)
		dStr := day.Format("2006-01-02")
		wd := day.Weekday()

		// Alternate workout types up to day 50, then rest/light walks for last 20 days -> DaysSinceVigorous >= 14.
		stress := 24
		if i%3 == 0 {
			stress = 45
		}
		// Inject non-exercise strain in the last 6 days (no activities, high stress & elevated RHR).
		rhr := 52
		hrv := 62.0 - float64(stress-24)*0.4
		if wd == time.Sunday {
			hrv += 6.0
		} else if wd == time.Wednesday {
			hrv -= 5.0
		}
		if i >= 64 {
			stress = 48
			rhr = 57
			hrv = 45.0
		}

		if i < 50 && i%4 == 0 {
			acts = append(acts, db.Activity{
				ActivityID:     int64(i + 1),
				ActivityName:   "Ridge Hike",
				ActivityType:   "hiking",
				CalendarDate:   dStr,
				StartTimeLocal: dStr + "T08:00:00",
				DurationSec:    5400,
				AvgHR:          148,
				MaxHR:          192, // > bio.MaxHR(185) -> calibration alert
				TRIMPLoad:      115,
				HRZ4Sec:        900,
			})
		} else if i < 50 && i%4 == 2 {
			acts = append(acts, db.Activity{
				ActivityID:     int64(i + 100),
				ActivityName:   "Evening Walk",
				ActivityType:   "walking",
				CalendarDate:   dStr,
				StartTimeLocal: dStr + "T18:00:00",
				DurationSec:    2400,
				AvgHR:          102,
				MaxHR:          118,
				TRIMPLoad:      18,
			})
		}

		sums = append(sums, db.DailySummary{
			CalendarDate:       dStr,
			RestingHR:          rhr,
			AvgHR:              float64(rhr) + 15,
			AvgStress:          stress,
			BodyBatteryCharged: 65,
		})
		hrvs = append(hrvs, db.DailyHRV{
			CalendarDate: dStr,
			LastNightAvg: hrv,
		})

		bedOffsetMin := 0
		if wd == time.Saturday || wd == time.Sunday {
			bedOffsetMin = 100 // strong weekend social jetlag
		}
		bed := day.Add(-1*time.Hour + time.Duration(bedOffsetMin)*time.Minute)
		wake := bed.Add(7*time.Hour + 30*time.Minute)
		sleeps = append(sleeps, db.DailySleep{
			CalendarDate:      dStr,
			SleepStartLocalMS: bed.UnixMilli(),
			SleepEndLocalMS:   wake.UnixMilli(),
			SleepSeconds:      6*3600 + 20*60, // short 6.33h sleep + awake time -> efficiency < 88%
			AwakeSeconds:      70 * 60,
		})

		if i >= 60 {
			nadir := bed.Add(6*time.Hour + 15*time.Minute) // ~05:15 -> late nadir
			hrRaw, _ := json.Marshal(map[string]any{
				"heartRateValues": [][2]int64{
					{bed.UnixMilli() + 600000, 56},
					{nadir.UnixMilli(), 47},
				},
			})
			ovHR = append(ovHR, db.IntradayRawRow{CalendarDate: dStr, RawJSON: string(hrRaw)})

			hrvRaw, _ := json.Marshal(map[string]any{
				"hrvReadings": []map[string]float64{
					{"hrvValue": 42},
					{"hrvValue": 44},
					{"hrvValue": 54},
					{"hrvValue": 56},
				},
			})
			ovHRV = append(ovHRV, db.IntradayRawRow{CalendarDate: dStr, RawJSON: string(hrvRaw)})
		}
	}

	load := analytics.BuildLoadSummary(sums, acts, "all")
	auto := analytics.BuildAutonomicSeries(sums, hrvs, load.ByDate)
	sleep := analytics.BuildSleepSummary(sleeps)
	overnight := analytics.BuildOvernightSummary(sleeps, ovHRV, ovHR)
	bio := db.UserBiometrics{MaxHR: 185, RestingHRFallback: 52}

	report := analytics.BuildInsights(auto, sleep, load, overnight, acts, bio)

	if report.Brief.Status != "Recovery Needed" || report.Brief.Severity != "alert" {
		t.Fatalf("expected Recovery Needed / alert brief on suppressed trailing days, got %+v", report.Brief)
	}
	if !report.MaxHRNeedsUpdate || report.ObservedMaxHR != 192 {
		t.Fatalf("expected MaxHRNeedsUpdate=true ObservedMaxHR=192, got %v %v", report.MaxHRNeedsUpdate, report.ObservedMaxHR)
	}
	if report.DaysSinceVigorous < 14 {
		t.Fatalf("expected DaysSinceVigorous >= 14, got %d", report.DaysSinceVigorous)
	}
	if len(report.SportRecovery) != 2 {
		t.Fatalf("expected 2 sport recovery groups, got %+v", report.SportRecovery)
	}
	if len(report.TopDrivers) == 0 {
		t.Fatal("expected at least 1 strong recovery driver")
	}
	if len(report.SleepInsights) < 2 {
		t.Fatalf("expected multiple sleep insights, got %+v", report.SleepInsights)
	}

	// Verify expected categories appear in Cards.
	seenCats := map[string]bool{}
	for _, c := range report.Cards {
		seenCats[c.Category] = true
		if c.Title == "" || c.Body == "" {
			t.Fatalf("card missing title or body: %+v", c)
		}
	}
	for _, wantCat := range []string{
		"Recovery Driver", "Overnight Curve", "Training Adaptation",
		"Sport Impact", "Weekly Rhythm", "Systemic Strain", "Sleep Quality", "Calibration",
	} {
		if !seenCats[wantCat] {
			t.Errorf("missing expected insight category %q; got %v", wantCat, seenCats)
		}
	}

	// Verify BuildActivityImpact and ExplainCorrelationCell.
	impact := analytics.BuildActivityImpact(acts[len(acts)-1], auto)
	if !impact.HasData || impact.T0Date == "" || impact.T1HRV == "—" {
		t.Fatalf("unexpected BuildActivityImpact: %+v", impact)
	}

	mat := analytics.BuildCorrelationMatrix("hrv_z", auto, sleep, load, acts)
	// Row 3 is "stress" at T+0, which strongly drives HRV down in our fixture.
	stressCell := mat.Rows[3].Cells[0]
	explained := analytics.ExplainCorrelationCell(stressCell)
	if !strings.Contains(explained, "lowest-third") || !strings.Contains(explained, "highest-third") {
		t.Fatalf("expected tertile comparison in ExplainCorrelationCell, got %q", explained)
	}
	lowN := analytics.ExplainCorrelationCell(analytics.CorrelationCell{
		Driver:  analytics.Drivers[0],
		Outcome: analytics.Outcomes[0],
		N:       5,
	})
	if !strings.Contains(lowN, "Not enough paired days") {
		t.Fatalf("expected low-N message, got %q", lowN)
	}
}

func TestDailyBriefStatusVariants(t *testing.T) {
	start := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	makeAuto := func(lastHRV float64, lastRHR int) analytics.AutonomicSummary {
		var sums []db.DailySummary
		var hrvs []db.DailyHRV
		for i := range 20 {
			d := start.AddDate(0, 0, i).Format("2006-01-02")
			sums = append(sums, db.DailySummary{CalendarDate: d, RestingHR: 50 + (i % 4)})
			hrvs = append(hrvs, db.DailyHRV{CalendarDate: d, LastNightAvg: 50 + float64((i%5)*3)})
		}
		dLast := start.AddDate(0, 0, 20).Format("2006-01-02")
		sums = append(sums, db.DailySummary{CalendarDate: dLast, RestingHR: lastRHR})
		hrvs = append(hrvs, db.DailyHRV{CalendarDate: dLast, LastNightAvg: lastHRV})
		return analytics.BuildAutonomicSeries(sums, hrvs, map[string]analytics.DailyLoad{})
	}

	primed := analytics.BuildInsights(makeAuto(64, 50), analytics.BuildSleepSummary(nil), analytics.LoadSummary{}, analytics.OvernightSummary{}, nil, db.UserBiometrics{})
	if primed.Brief.Status != "Primed for Effort" || primed.Brief.Severity != "good" {
		t.Fatalf("expected Primed for Effort, got %+v", primed.Brief)
	}

	steady := analytics.BuildInsights(makeAuto(56, 52), analytics.BuildSleepSummary(nil), analytics.LoadSummary{}, analytics.OvernightSummary{}, nil, db.UserBiometrics{})
	if steady.Brief.Status != "Balanced & Steady" || steady.Brief.Severity != "info" {
		t.Fatalf("expected Balanced & Steady, got %+v", steady.Brief)
	}

	mild := analytics.BuildInsights(makeAuto(53, 53), analytics.BuildSleepSummary(nil), analytics.LoadSummary{}, analytics.OvernightSummary{}, nil, db.UserBiometrics{})
	if mild.Brief.Status != "Watchful — Mild Strain" || mild.Brief.Severity != "warn" {
		t.Fatalf("expected Watchful — Mild Strain, got %+v", mild.Brief)
	}

	// Verify BuildActivityImpact with empty/invalid date.
	noImpact := analytics.BuildActivityImpact(db.Activity{CalendarDate: "bad-date"}, makeAuto(56, 52))
	if noImpact.HasData || noImpact.T0HRV != "—" || noImpact.Verdict != "" {
		t.Fatalf("expected empty impact for bad date, got %+v", noImpact)
	}
}
