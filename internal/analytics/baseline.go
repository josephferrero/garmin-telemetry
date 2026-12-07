package analytics

import (
	"fmt"
	"math"
	"sort"

	"github.com/josephferrero/garmin-telemetry/internal/db"
)

const (
	baselineWindowDays = 60
	minBaselineSamples = 14
)

// Quadrant represents the 2D HRV vs RHR autonomic state.
type Quadrant string

const (
	QuadrantInsufficient    Quadrant = "Building Baseline"
	QuadrantPrimed          Quadrant = "Primed"
	QuadrantBalanced        Quadrant = "Balanced"
	QuadrantSympathetic     Quadrant = "Sympathetic Strain"
	QuadrantParasympathetic Quadrant = "Parasympathetic Fatigue"
)

// AutonomicDay holds raw values, 60d rolling baselines, Z-scores, and 7d trends for one day.
type AutonomicDay struct {
	Date        string
	HRV         float64
	HasHRV      bool
	HRV7d       float64
	HRVBaseMean float64
	HRVBaseSD   float64
	HRVZ        float64
	HasHRVBase  bool

	RHR         float64
	HasRHR      bool
	RHR7d       float64
	RHRBaseMean float64
	RHRBaseSD   float64
	RHRZ        float64
	RHRDelta    float64
	HasRHRBase  bool

	MinHR    int
	MaxHR    int
	AvgHR    float64
	HasAvgHR bool
	AvgHR7d  float64

	AvgStress int
	BBCharged int
	BBDrained int
	Steps     int
	TRIMP     float64
	Quadrant  Quadrant
}

// SignalFlag is a deterministic statistical observation (zero black-box scoring).
type SignalFlag struct {
	Severity string // "alert" | "warn" | "good"
	Title    string
	Detail   string
}

// AutonomicSummary contains the full time series plus latest snapshot and deterministic flags.
type AutonomicSummary struct {
	Days   []AutonomicDay
	ByDate map[string]AutonomicDay
	Latest AutonomicDay
	Flags  []SignalFlag
}

// BuildAutonomicSeries computes rolling 60-day baselines, Z-scores, and quadrant classifications.
func BuildAutonomicSeries(summaries []db.DailySummary, hrvRows []db.DailyHRV, loadByDate map[string]DailyLoad) AutonomicSummary {
	sumMap := make(map[string]db.DailySummary, len(summaries))
	hrvMap := make(map[string]db.DailyHRV, len(hrvRows))
	dateSet := make(map[string]struct{}, len(summaries)+len(hrvRows))

	for _, s := range summaries {
		if s.CalendarDate != "" {
			sumMap[s.CalendarDate] = s
			dateSet[s.CalendarDate] = struct{}{}
		}
	}
	for _, h := range hrvRows {
		if h.CalendarDate != "" {
			hrvMap[h.CalendarDate] = h
			dateSet[h.CalendarDate] = struct{}{}
		}
	}
	if len(dateSet) == 0 {
		return AutonomicSummary{ByDate: map[string]AutonomicDay{}}
	}

	dates := make([]string, 0, len(dateSet))
	for d := range dateSet {
		dates = append(dates, d)
	}
	sort.Strings(dates)

	days := make([]AutonomicDay, len(dates))
	byDate := make(map[string]AutonomicDay, len(dates))

	for i, d := range dates {
		day := AutonomicDay{Date: d, Quadrant: QuadrantInsufficient}
		if s, ok := sumMap[d]; ok {
			if s.RestingHR > 0 {
				day.RHR = float64(s.RestingHR)
				day.HasRHR = true
			}
			day.MinHR = s.MinHR
			day.MaxHR = s.MaxHR
			if s.AvgHR > 0 {
				day.AvgHR = s.AvgHR
				day.HasAvgHR = true
			}
			day.AvgStress = s.AvgStress
			day.BBCharged = s.BodyBatteryCharged
			day.BBDrained = s.BodyBatteryDrained
			day.Steps = s.Steps
		}
		if h, ok := hrvMap[d]; ok && h.LastNightAvg > 0 {
			day.HRV = h.LastNightAvg
			day.HasHRV = true
		}
		if dl, ok := loadByDate[d]; ok {
			day.TRIMP = dl.TRIMP
		}
		days[i] = day
	}

	// Compute rolling 60d trailing baseline [i-60, i-1] and 7d rolling average [i-6, i].
	for i := range days {
		var hrvWin, rhrWin []float64
		for j := max(0, i-baselineWindowDays); j < i; j++ {
			if days[j].HasHRV {
				hrvWin = append(hrvWin, days[j].HRV)
			}
			if days[j].HasRHR {
				rhrWin = append(rhrWin, days[j].RHR)
			}
		}

		if len(hrvWin) >= minBaselineSamples {
			mean, sd := meanSD(hrvWin)
			days[i].HRVBaseMean = mean
			days[i].HRVBaseSD = sd
			days[i].HasHRVBase = true
			if days[i].HasHRV && sd > 0.001 {
				days[i].HRVZ = (days[i].HRV - mean) / sd
			}
		}
		if len(rhrWin) >= minBaselineSamples {
			mean, sd := meanSD(rhrWin)
			days[i].RHRBaseMean = mean
			days[i].RHRBaseSD = sd
			days[i].HasRHRBase = true
			if days[i].HasRHR {
				days[i].RHRDelta = days[i].RHR - mean
				if sd > 0.001 {
					days[i].RHRZ = (days[i].RHR - mean) / sd
				}
			}
		}

		var hrv7, rhr7, avgHR7 []float64
		for j := max(0, i-6); j <= i; j++ {
			if days[j].HasHRV {
				hrv7 = append(hrv7, days[j].HRV)
			}
			if days[j].HasRHR {
				rhr7 = append(rhr7, days[j].RHR)
			}
			if days[j].HasAvgHR {
				avgHR7 = append(avgHR7, days[j].AvgHR)
			}
		}
		if len(hrv7) > 0 {
			days[i].HRV7d, _ = meanSD(hrv7)
		}
		if len(rhr7) > 0 {
			days[i].RHR7d, _ = meanSD(rhr7)
		}
		if len(avgHR7) > 0 {
			days[i].AvgHR7d, _ = meanSD(avgHR7)
		}

		if days[i].HasHRVBase && days[i].HasRHRBase && days[i].HasHRV && days[i].HasRHR {
			days[i].Quadrant = classifyQuadrant(days[i].HRVZ, days[i].RHRZ)
		}
		byDate[days[i].Date] = days[i]
	}

	out := AutonomicSummary{
		Days:   days,
		ByDate: byDate,
		Latest: days[len(days)-1],
	}
	out.Flags = buildSignalFlags(days)
	return out
}

func classifyQuadrant(hrvZ, rhrZ float64) Quadrant {
	switch {
	case hrvZ >= 0.5 && rhrZ <= -0.5:
		return QuadrantPrimed
	case hrvZ < -0.5 && rhrZ >= 0.5:
		return QuadrantSympathetic
	case hrvZ >= 0.5 && rhrZ >= 0.5:
		return QuadrantParasympathetic
	case hrvZ < -0.75:
		return QuadrantSympathetic
	default:
		return QuadrantBalanced
	}
}

func buildSignalFlags(days []AutonomicDay) []SignalFlag {
	n := len(days)
	if n == 0 {
		return nil
	}
	var flags []SignalFlag

	// Check consecutive recent nights with HRV Z < -1.0 SD.
	suppressed := 0
	for i := n - 1; i >= 0; i-- {
		if days[i].HasHRV && days[i].HasHRVBase && days[i].HRVZ < -1.0 {
			suppressed++
		} else {
			break
		}
	}
	if suppressed >= 2 {
		last := days[n-1]
		flags = append(flags, SignalFlag{
			Severity: "alert",
			Title:    fmt.Sprintf("HRV suppressed %d nights running", suppressed),
			Detail:   fmt.Sprintf("%.0f ms vs %.1f ms 60d baseline (Z = %+.2f SD)", last.HRV, last.HRVBaseMean, last.HRVZ),
		})
	}

	// Check recent RHR elevation > +1.0 SD.
	elevatedRHR := 0
	for i := n - 1; i >= 0; i-- {
		if days[i].HasRHR && days[i].HasRHRBase && days[i].RHRZ > 1.0 {
			elevatedRHR++
		} else {
			break
		}
	}
	if elevatedRHR >= 2 {
		last := days[n-1]
		flags = append(flags, SignalFlag{
			Severity: "warn",
			Title:    fmt.Sprintf("Resting HR elevated %d days running", elevatedRHR),
			Detail:   fmt.Sprintf("%.0f bpm (%+.1f bpm above 60d mean, Z = %+.2f SD)", last.RHR, last.RHRDelta, last.RHRZ),
		})
	}

	// Positive rebound signal: 3+ nights balanced/primed after recent dip or solid 7d HRV above 60d mean.
	last := days[n-1]
	if last.HasHRVBase && last.HasRHRBase && last.HRVZ >= 0.75 && last.RHRZ <= -0.25 {
		flags = append(flags, SignalFlag{
			Severity: "good",
			Title:    "Autonomic state primed",
			Detail:   fmt.Sprintf("HRV Z = %+.2f SD (%.0f ms) with RHR %+.1f bpm vs baseline", last.HRVZ, last.HRV, last.RHRDelta),
		})
	}

	return flags
}

func meanSD(vals []float64) (mean, sd float64) {
	if len(vals) == 0 {
		return 0, 0
	}
	var sum float64
	for _, v := range vals {
		sum += v
	}
	mean = sum / float64(len(vals))
	if len(vals) < 2 {
		return mean, 0
	}
	var sq float64
	for _, v := range vals {
		d := v - mean
		sq += d * d
	}
	sd = math.Sqrt(sq / float64(len(vals)-1))
	return mean, sd
}
