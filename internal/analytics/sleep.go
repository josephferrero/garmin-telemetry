package analytics

import (
	"math"
	"sort"
	"time"

	"github.com/josephferrero/garmin-telemetry/internal/db"
)

// SleepNight holds normalized timing, duration, stage ratios, and regularity metrics for one night.
type SleepNight struct {
	Date           string
	StartOffsetMin float64 // minutes since 18:00 (e.g., 23:00 -> 300, 01:00 -> 420)
	EndOffsetMin   float64 // minutes since 18:00
	MidpointMin    float64 // minutes since 18:00
	HasTiming      bool

	TotalHours     float64
	DeepHours      float64
	LightHours     float64
	REMHours       float64
	AwakeHours     float64
	EfficiencyPct  float64
	BedtimeDelay   float64 // minutes after trailing 30d median bedtime
	IsWeekendNight bool    // Saturday or Sunday morning wake-up (Fri/Sat night)
}

// SleepSummary aggregates sleep timing regularity, social jetlag, and duration stats.
type SleepSummary struct {
	Nights           []SleepNight
	ByDate           map[string]SleepNight
	MedianHours      float64
	MedianBedtimeMin float64
	MedianWakeMin    float64
	BedtimeSDMin30d  float64
	WakeSDMin30d     float64
	SocialJetlagMin  float64 // weekend midpoint minus weekday midpoint
	AvgEfficiencyPct float64
}

// OffsetFrom1800 converts a local clock timestamp (stored as epoch ms) into minutes after 18:00.
// This avoids midnight discontinuity for bedtimes spanning 20:00..04:00.
func OffsetFrom1800(localMS int64) float64 {
	t := time.UnixMilli(localMS).UTC()
	mins := t.Hour()*60 + t.Minute()
	rel := mins - 18*60
	if rel < 0 {
		rel += 1440
	}
	return float64(rel) + float64(t.Second())/60.0
}

// FormatOffset1800 formats minutes after 18:00 as HH:MM (24h).
func FormatOffset1800(offsetMin float64) string {
	total := int(math.Round(offsetMin)) + 18*60
	total = ((total % 1440) + 1440) % 1440
	h := total / 60
	m := total % 60
	return formatHHMM(h, m)
}

func formatHHMM(h, m int) string {
	b := []byte{
		byte('0' + (h/10)%10), byte('0' + h%10), ':',
		byte('0' + (m/10)%10), byte('0' + m%10),
	}
	return string(b)
}

// BuildSleepSummary analyzes sleep timing regularity, social jetlag, and sleep efficiency.
func BuildSleepSummary(rows []db.DailySleep) SleepSummary {
	if len(rows) == 0 {
		return SleepSummary{ByDate: map[string]SleepNight{}}
	}

	nights := make([]SleepNight, 0, len(rows))
	var allHours, allBeds, allWakes, allEff []float64

	for _, r := range rows {
		n := SleepNight{
			Date:       r.CalendarDate,
			TotalHours: float64(r.SleepSeconds) / 3600.0,
			DeepHours:  float64(r.DeepSeconds) / 3600.0,
			LightHours: float64(r.LightSeconds) / 3600.0,
			REMHours:   float64(r.REMSeconds) / 3600.0,
			AwakeHours: float64(r.AwakeSeconds) / 3600.0,
		}
		if denom := r.SleepSeconds + r.AwakeSeconds; denom > 0 {
			n.EfficiencyPct = (float64(r.SleepSeconds) / float64(denom)) * 100.0
			allEff = append(allEff, n.EfficiencyPct)
		}
		if r.SleepSeconds > 0 {
			allHours = append(allHours, n.TotalHours)
		}
		if r.SleepStartLocalMS > 0 && r.SleepEndLocalMS > 0 {
			startRel := OffsetFrom1800(r.SleepStartLocalMS)
			endRel := OffsetFrom1800(r.SleepEndLocalMS)
			if endRel < startRel {
				endRel += 1440
			}
			n.StartOffsetMin = startRel
			n.EndOffsetMin = endRel
			n.MidpointMin = (startRel + endRel) / 2.0
			n.HasTiming = true
			allBeds = append(allBeds, startRel)
			allWakes = append(allWakes, endRel)
		}
		if t, err := time.Parse("2006-01-02", r.CalendarDate); err == nil {
			wd := t.Weekday()
			n.IsWeekendNight = wd == time.Saturday || wd == time.Sunday
		}
		nights = append(nights, n)
	}

	medBed := median(allBeds)
	byDate := make(map[string]SleepNight, len(nights))
	for i := range nights {
		if nights[i].HasTiming && len(allBeds) > 0 {
			nights[i].BedtimeDelay = nights[i].StartOffsetMin - medBed
		}
		byDate[nights[i].Date] = nights[i]
	}

	// Trailing 30 nights for regularity & social jetlag.
	startIdx := max(0, len(nights)-30)
	var beds30, wakes30, wkndMid, wkdyMid []float64
	for _, n := range nights[startIdx:] {
		if !n.HasTiming {
			continue
		}
		beds30 = append(beds30, n.StartOffsetMin)
		wakes30 = append(wakes30, n.EndOffsetMin)
		if n.IsWeekendNight {
			wkndMid = append(wkndMid, n.MidpointMin)
		} else {
			wkdyMid = append(wkdyMid, n.MidpointMin)
		}
	}

	_, bedSD := meanSD(beds30)
	_, wakeSD := meanSD(wakes30)
	var socialJetlag float64
	if len(wkndMid) > 0 && len(wkdyMid) > 0 {
		mWknd, _ := meanSD(wkndMid)
		mWkdy, _ := meanSD(wkdyMid)
		socialJetlag = mWknd - mWkdy
	}
	avgEff, _ := meanSD(allEff)

	return SleepSummary{
		Nights:           nights,
		ByDate:           byDate,
		MedianHours:      median(allHours),
		MedianBedtimeMin: medBed,
		MedianWakeMin:    median(allWakes),
		BedtimeSDMin30d:  bedSD,
		WakeSDMin30d:     wakeSD,
		SocialJetlagMin:  socialJetlag,
		AvgEfficiencyPct: avgEff,
	}
}

func median(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := make([]float64, len(vals))
	copy(cp, vals)
	sort.Float64s(cp)
	m := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[m]
	}
	return (cp[m-1] + cp[m]) / 2.0
}
