package analytics

import (
	"math"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/josephferrero/garmin-telemetry/internal/db"
)

// ComputeTRIMP calculates Banister's HR-reserve-weighted training impulse.
func ComputeTRIMP(durationSec, avgHR, restingHR, maxHR float64) float64 {
	if durationSec <= 0 || avgHR <= restingHR || maxHR <= restingHR {
		return 0
	}
	hrr := (avgHR - restingHR) / (maxHR - restingHR)
	if hrr <= 0 {
		return 0
	}
	if hrr > 1 {
		hrr = 1
	}
	mins := durationSec / 60.0
	return mins * hrr * 0.64 * math.Exp(1.92*hrr)
}

// DailyLoad holds aggregated daily training load metrics.
type DailyLoad struct {
	Date           string
	TRIMP          float64
	Acute7d        float64
	Chronic28d     float64
	ACWR           float64
	ActiveMinutes  float64
	ElevationGainM float64
	StrengthCount  int
	ActivityCount  int
	Z1Sec, Z2Sec   float64
	Z3Sec, Z4Sec   float64
	Z5Sec          float64
}

// WeeklyLoad summarizes a 7-day Monday-start training week.
type WeeklyLoad struct {
	WeekStart      string
	TRIMP          float64
	ActiveDays     int
	StrengthCount  int
	HikeCount      int
	WalkCount      int
	ElevationGainM float64
	DurationHours  float64
	Z1Min, Z2Min   float64
	Z3Min, Z4Min   float64
	Z5Min          float64
}

// LoadSummary aggregates daily load, weekly rollups, and calendar heatmap points.
type LoadSummary struct {
	Days         []DailyLoad
	ByDate       map[string]DailyLoad
	Weeks        []WeeklyLoad
	Current7d    float64
	Current28d   float64
	CurrentACWR  float64
	ActiveDays7d int
	Strength7d   int
}

// MatchesSportFilter matches Garmin activity type strings against UI sport filter chips.
func MatchesSportFilter(activityType, filter string) bool {
	f := strings.ToLower(strings.TrimSpace(filter))
	if f == "" || f == "all" {
		return true
	}
	t := strings.ToLower(activityType)
	switch f {
	case "strength":
		return strings.Contains(t, "strength") || strings.Contains(t, "weight") || strings.Contains(t, "fitness_equipment")
	case "cycling":
		return strings.Contains(t, "cycl") || strings.Contains(t, "bik") || strings.Contains(t, "mtb") || strings.Contains(t, "gravel")
	case "running":
		return strings.Contains(t, "run") || strings.Contains(t, "jog") || strings.Contains(t, "treadmill")
	case "hiking":
		return !MatchesSportFilter(t, "cycling") && !MatchesSportFilter(t, "running") &&
			(strings.Contains(t, "hik") || strings.Contains(t, "mount") || strings.Contains(t, "trail"))
	case "walking":
		return strings.Contains(t, "walk")
	case "other":
		return !MatchesSportFilter(t, "strength") && !MatchesSportFilter(t, "hiking") &&
			!MatchesSportFilter(t, "walking") && !MatchesSportFilter(t, "cycling") && !MatchesSportFilter(t, "running")
	default:
		return strings.Contains(t, f)
	}
}

// SportCategory maps a raw Garmin activity_type key to a clean human-readable label.
func SportCategory(activityType string) string {
	t := strings.ToLower(strings.TrimSpace(activityType))
	switch {
	case strings.Contains(t, "mountain_bik") || strings.Contains(t, "mtb"):
		return "Mountain Biking"
	case strings.Contains(t, "cycl") || strings.Contains(t, "bik") || strings.Contains(t, "gravel"):
		return "Cycling"
	case strings.Contains(t, "run") || strings.Contains(t, "jog") || strings.Contains(t, "treadmill"):
		return "Running"
	case strings.Contains(t, "hik") || strings.Contains(t, "mount") || strings.Contains(t, "trail"):
		return "Hiking"
	case strings.Contains(t, "strength") || strings.Contains(t, "weight") || strings.Contains(t, "fitness_equipment"):
		return "Strength"
	case strings.Contains(t, "walk"):
		return "Walking"
	case strings.Contains(t, "indoor_cardio") || strings.Contains(t, "elliptical") || strings.Contains(t, "rowing") || strings.Contains(t, "stair"):
		return "Indoor Cardio"
	}
	words := strings.Fields(strings.ReplaceAll(t, "_", " "))
	if len(words) == 0 {
		return "Other"
	}
	for i, w := range words {
		r := []rune(w)
		r[0] = unicode.ToUpper(r[0])
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}

// BuildLoadSummary computes daily TRIMP, ACWR, and weekly rollups across summaries and activities.
func BuildLoadSummary(summaries []db.DailySummary, activities []db.Activity, sportFilter string) LoadSummary {
	dateSet := make(map[string]struct{}, len(summaries)+len(activities))
	for _, s := range summaries {
		if s.CalendarDate != "" {
			dateSet[s.CalendarDate] = struct{}{}
		}
	}
	for _, a := range activities {
		if a.CalendarDate != "" {
			dateSet[a.CalendarDate] = struct{}{}
		}
	}
	if len(dateSet) == 0 {
		return LoadSummary{ByDate: map[string]DailyLoad{}}
	}

	dates := make([]string, 0, len(dateSet))
	for d := range dateSet {
		dates = append(dates, d)
	}
	sort.Strings(dates)

	// Fill calendar gaps so 7d/28d rolling windows represent true calendar days.
	startT, _ := time.Parse("2006-01-02", dates[0])
	endT, _ := time.Parse("2006-01-02", dates[len(dates)-1])
	var allDates []string
	for cur := startT; !cur.After(endT); cur = cur.AddDate(0, 0, 1) {
		allDates = append(allDates, cur.Format("2006-01-02"))
	}

	byDate := make(map[string]*DailyLoad, len(allDates))
	for _, d := range allDates {
		byDate[d] = &DailyLoad{Date: d}
	}

	weekMap := make(map[string]*WeeklyLoad)
	for _, a := range activities {
		if !MatchesSportFilter(a.ActivityType, sportFilter) {
			continue
		}
		dl, ok := byDate[a.CalendarDate]
		if !ok {
			continue
		}
		trimp := a.TRIMPLoad
		if trimp == 0 && a.DurationSec > 0 && a.AvgHR > 60 {
			trimp = ComputeTRIMP(a.DurationSec, a.AvgHR, 55, 185)
		}
		dl.TRIMP += trimp
		dl.ActiveMinutes += a.DurationSec / 60.0
		dl.ElevationGainM += a.ElevationGainM
		dl.ActivityCount++
		dl.Z1Sec += a.HRZ1Sec
		dl.Z2Sec += a.HRZ2Sec
		dl.Z3Sec += a.HRZ3Sec
		dl.Z4Sec += a.HRZ4Sec
		dl.Z5Sec += a.HRZ5Sec
		if MatchesSportFilter(a.ActivityType, "strength") {
			dl.StrengthCount++
		}

		if t, err := time.Parse("2006-01-02", a.CalendarDate); err == nil {
			offset := (int(t.Weekday()) + 6) % 7 // Monday = 0
			wk := t.AddDate(0, 0, -offset).Format("2006-01-02")
			wl, ok := weekMap[wk]
			if !ok {
				wl = &WeeklyLoad{WeekStart: wk}
				weekMap[wk] = wl
			}
			wl.TRIMP += trimp
			wl.ElevationGainM += a.ElevationGainM
			wl.DurationHours += a.DurationSec / 3600.0
			wl.Z1Min += a.HRZ1Sec / 60.0
			wl.Z2Min += a.HRZ2Sec / 60.0
			wl.Z3Min += a.HRZ3Sec / 60.0
			wl.Z4Min += a.HRZ4Sec / 60.0
			wl.Z5Min += a.HRZ5Sec / 60.0
			if MatchesSportFilter(a.ActivityType, "strength") {
				wl.StrengthCount++
			} else if MatchesSportFilter(a.ActivityType, "hiking") {
				wl.HikeCount++
			} else if MatchesSportFilter(a.ActivityType, "walking") {
				wl.WalkCount++
			}
		}
	}

	// Count active days per week.
	activeDaysPerWeek := make(map[string]int)
	days := make([]DailyLoad, len(allDates))
	outByDate := make(map[string]DailyLoad, len(allDates))
	for i, d := range allDates {
		cur := byDate[d]
		if cur.ActivityCount > 0 {
			if t, err := time.Parse("2006-01-02", d); err == nil {
				offset := (int(t.Weekday()) + 6) % 7
				wk := t.AddDate(0, 0, -offset).Format("2006-01-02")
				activeDaysPerWeek[wk]++
			}
		}

		// Rolling 7d and 28d daily mean TRIMP.
		var sum7, sum28 float64
		for j := max(0, i-6); j <= i; j++ {
			sum7 += byDate[allDates[j]].TRIMP
		}
		for j := max(0, i-27); j <= i; j++ {
			sum28 += byDate[allDates[j]].TRIMP
		}
		cur.Acute7d = sum7 / float64(min(7, i+1))
		cur.Chronic28d = sum28 / float64(min(28, i+1))
		if cur.Chronic28d > 5 { // avoid noisy division when chronic load is near zero
			cur.ACWR = cur.Acute7d / cur.Chronic28d
		}

		days[i] = *cur
		outByDate[d] = *cur
	}

	weeks := make([]WeeklyLoad, 0, len(weekMap))
	for wk, wl := range weekMap {
		wl.ActiveDays = activeDaysPerWeek[wk]
		weeks = append(weeks, *wl)
	}
	sort.Slice(weeks, func(i, j int) bool { return weeks[i].WeekStart < weeks[j].WeekStart })

	res := LoadSummary{
		Days:   days,
		ByDate: outByDate,
		Weeks:  weeks,
	}
	if n := len(days); n > 0 {
		last := days[n-1]
		res.CurrentACWR = last.ACWR
		for j := max(0, n-7); j < n; j++ {
			res.Current7d += days[j].TRIMP
			res.Strength7d += days[j].StrengthCount
			if days[j].ActivityCount > 0 {
				res.ActiveDays7d++
			}
		}
		for j := max(0, n-28); j < n; j++ {
			res.Current28d += days[j].TRIMP
		}
	}
	return res
}
