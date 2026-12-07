package analytics

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/josephferrero/garmin-telemetry/internal/db"
)

// DailyBrief summarizes today's readiness status and actionable sleep/training cues.
type DailyBrief struct {
	Status        string // "Primed for Effort", "Balanced & Steady", "Watchful — Mild Strain", "Recovery Needed"
	Severity      string // "good", "info", "warn", "alert"
	Headline      string
	Summary       string
	PrimaryDriver string
	SleepCue      string
	TrainingCue   string
	AsOfDate      string
}

// InsightCard is a human-readable, data-backed telemetry finding.
type InsightCard struct {
	ID       string
	Category string // e.g. "Recovery Driver", "Overnight Curve", "Training Adaptation", "Weekly Rhythm", "Sleep Quality", "Sport Impact", "Systemic Strain", "Calibration"
	Severity string // "good", "info", "warn", "alert"
	Title    string
	Body     string // clear, jargon-free human explanation backed by exact personal numbers
	Evidence string // concise transparent stats footer, e.g. "Spearman ρ = -0.51 · p < 0.001 · n = 220"
	LinkURL  string
	LinkText string
}

// SportRecoveryStat summarizes typical T+1 and T+2 HRV rebound after a sport category.
type SportRecoveryStat struct {
	Sport         string
	Sessions      int
	AvgDurMin     float64
	AvgTRIMP      float64
	AvgNextDayHRV float64 // mean T+1 (HRV - HRVBaseMean)
	AvgDay2HRV    float64 // mean T+2 (HRV - HRVBaseMean)
	PairedT1      int
	PairedT2      int
	Summary       string
}

// WeekdayStat aggregates autonomic and stress averages by Monday-Sunday weekday.
type WeekdayStat struct {
	Weekday   string // "Mon", "Tue", ...
	AvgHRV    float64
	AvgRHR    float64
	AvgStress float64
	N         int
}

// ChronicLagPoint measures Spearman rank correlation between 28d chronic TRIMP and future HRV/RHR.
type ChronicLagPoint struct {
	LagDays int
	Label   string // "0d", "+7d", "+14d", "+21d", "+28d", "+35d"
	HRVRho  float64
	RHRRho  float64
	N       int
}

// ActivityRecoveryImpact shows T0, T+1, and T+2 HRV response around a single activity.
type ActivityRecoveryImpact struct {
	HasData bool
	Verdict string
	T0Date  string
	T0HRV   string
	T0Delta string
	T1Date  string
	T1HRV   string
	T1Delta string
	T2Date  string
	T2HRV   string
	T2Delta string
}

// InsightsReport bundles all deterministic insights, sport impacts, weekly patterns, and calibration checks.
type InsightsReport struct {
	Brief             DailyBrief
	Cards             []InsightCard
	SleepInsights     []InsightCard
	TopDrivers        []InsightCard
	SportRecovery     []SportRecoveryStat
	WeeklyRhythm      []WeekdayStat
	ChronicLags       []ChronicLagPoint
	DaysSinceVigorous int
	ObservedMaxHR     float64
	MaxHRNeedsUpdate  bool
}

// BuildInsights generates the daily brief and all deterministic insight modules from synced telemetry.
func BuildInsights(
	auto AutonomicSummary,
	sleep SleepSummary,
	load LoadSummary,
	overnight OvernightSummary,
	activities []db.Activity,
	bio db.UserBiometrics,
) InsightsReport {
	report := InsightsReport{}

	// 1. Top Recovery Drivers (Spearman across HRV Z-score and Resting HR delta).
	report.TopDrivers = buildDriverInsights(auto, sleep, load, activities)

	// 2. Overnight Recovery Curve (HR nadir & 1st/2nd half HRV).
	overnightCards := buildOvernightInsights(overnight)

	// 3. Chronic 28d TRIMP adaptation lags & vigorous training gap.
	report.ChronicLags = computeChronicLags(auto, load)
	report.DaysSinceVigorous = computeDaysSinceVigorous(auto, load, activities, bio)
	adaptationCards := buildAdaptationInsights(report.ChronicLags, report.DaysSinceVigorous, len(activities))

	// 4. Sport-by-sport T+1 / T+2 HRV rebound.
	report.SportRecovery = computeSportRecovery(activities, auto, bio)
	sportCards := buildSportImpactInsights(report.SportRecovery)

	// 5. Mon-Sun weekly rhythm.
	report.WeeklyRhythm = computeWeeklyRhythm(auto)
	weeklyCards := buildWeeklyRhythmInsights(report.WeeklyRhythm)

	// 6. Non-exercise high-HR / stress strain detector.
	strainCards := buildSystemicStrainInsights(auto, load)

	// 7. Sleep quantity vs fragmentation & social jetlag.
	report.SleepInsights = buildSleepInsights(sleep)

	// 8. HR Max calibration check.
	var calCards []InsightCard
	report.ObservedMaxHR, report.MaxHRNeedsUpdate, calCards = checkMaxHRCalibration(activities, bio)

	// Assemble unified Cards feed in priority order.
	report.Cards = append(report.Cards, report.TopDrivers...)
	report.Cards = append(report.Cards, overnightCards...)
	report.Cards = append(report.Cards, strainCards...)
	report.Cards = append(report.Cards, adaptationCards...)
	report.Cards = append(report.Cards, sportCards...)
	report.Cards = append(report.Cards, weeklyCards...)
	report.Cards = append(report.Cards, report.SleepInsights...)
	report.Cards = append(report.Cards, calCards...)

	// Daily Brief synthesizes latest autonomic state, sleep, load, and top driver.
	report.Brief = buildDailyBrief(auto, sleep, load, overnight, report.TopDrivers)

	return report
}

// BuildActivityImpact evaluates HRV and baseline delta on T0, T+1, and T+2 after an activity.
func BuildActivityImpact(act db.Activity, auto AutonomicSummary) ActivityRecoveryImpact {
	out := ActivityRecoveryImpact{
		T0HRV: "—", T0Delta: "—",
		T1HRV: "—", T1Delta: "—",
		T2HRV: "—", T2Delta: "—",
	}
	baseDate, err := time.Parse("2006-01-02", act.CalendarDate)
	if err != nil {
		return out
	}

	out.T0Date = baseDate.Format("2006-01-02")
	out.T1Date = baseDate.AddDate(0, 0, 1).Format("2006-01-02")
	out.T2Date = baseDate.AddDate(0, 0, 2).Format("2006-01-02")

	d0, ok0 := formatImpactDay(out.T0Date, auto)
	d1, ok1 := formatImpactDay(out.T1Date, auto)
	d2, ok2 := formatImpactDay(out.T2Date, auto)

	out.T0HRV, out.T0Delta = d0.hrv, d0.delta
	out.T1HRV, out.T1Delta = d1.hrv, d1.delta
	out.T2HRV, out.T2Delta = d2.hrv, d2.delta
	out.HasData = ok0 || ok1 || ok2

	if !out.HasData {
		out.Verdict = "No overnight HRV data recorded around this session yet."
		return out
	}

	if d1.hasBase {
		switch {
		case d1.z <= -1.0:
			if d2.hasBase && d2.z >= -0.25 {
				out.Verdict = fmt.Sprintf("Sharp T+1 suppression (%+.1f ms vs baseline) that rebounded cleanly by T+2 (%+.1f ms).", d1.diff, d2.diff)
			} else if d2.hasBase && d2.z <= -0.75 {
				out.Verdict = fmt.Sprintf("Heavy systemic load — HRV stayed suppressed from T+1 (%+.1f ms) through T+2 (%+.1f ms).", d1.diff, d2.diff)
			} else {
				out.Verdict = fmt.Sprintf("Notable T+1 overnight suppression (%+.1f ms, Z = %+.2f SD vs 60d baseline).", d1.diff, d1.z)
			}
		case d1.z <= -0.35:
			if d2.hasBase && d2.z >= 0 {
				out.Verdict = fmt.Sprintf("Mild next-day dip (%+.1f ms at T+1) followed by full recovery at T+2 (%+.1f ms).", d1.diff, d2.diff)
			} else {
				out.Verdict = fmt.Sprintf("Mild next-day HRV dip (%+.1f ms vs 60d baseline at T+1).", d1.diff)
			}
		case d1.z >= 0.35:
			out.Verdict = fmt.Sprintf("Well absorbed — next-day HRV remained elevated (%+.1f ms above 60d baseline).", d1.diff)
		default:
			out.Verdict = fmt.Sprintf("Neutral recovery impact — T+1 HRV (%+.1f ms) stayed within normal baseline range.", d1.diff)
		}
		return out
	}

	if d2.hasBase {
		out.Verdict = fmt.Sprintf("T+1 HRV missing; T+2 HRV was %+.1f ms vs 60d baseline.", d2.diff)
		return out
	}

	out.Verdict = "HRV recorded, but 60-day baseline is still building."
	return out
}

type impactDayVal struct {
	hrv     string
	delta   string
	hasBase bool
	diff    float64
	z       float64
}

func formatImpactDay(date string, auto AutonomicSummary) (impactDayVal, bool) {
	res := impactDayVal{hrv: "—", delta: "—"}
	ad, ok := auto.ByDate[date]
	if !ok || !ad.HasHRV {
		return res, false
	}
	res.hrv = fmt.Sprintf("%.0f ms", ad.HRV)
	if ad.HasHRVBase {
		res.hasBase = true
		res.diff = ad.HRV - ad.HRVBaseMean
		res.z = ad.HRVZ
		res.delta = fmt.Sprintf("%+.1f ms (%+.2f SD)", res.diff, res.z)
	}
	return res, true
}

// ExplainCorrelationCell converts a statistical CorrelationCell into a plain-English,
// real-unit explanation comparing the bottom third vs top third of observed days.
func ExplainCorrelationCell(cell CorrelationCell) string {
	lagText := formatLagPhrase(cell.LagDays)
	if cell.N < 14 {
		return fmt.Sprintf("Not enough paired days yet (n = %d; need at least 14 days to test %s vs %s).",
			cell.N, cell.Driver.Label, cell.Outcome.Label)
	}
	if !cell.Strong {
		return fmt.Sprintf("No reliable %s link found between %s and %s (Spearman ρ = %+.2f, %s, n = %d).",
			lagText, strings.ToLower(cell.Driver.Label), strings.ToLower(cell.Outcome.Label),
			cell.SpearmanR, formatPValue(cell.PValue), cell.N)
	}

	dirWord := "higher"
	if cell.SpearmanR < 0 {
		dirWord = "lower"
	}

	lowX, lowY, highX, highY, ok := tertileContrast(cell.Points)
	if ok {
		return fmt.Sprintf("Higher %s is linked to %s %s %s: on your lowest-third days (avg %s) %s averaged %s, compared with %s on your highest-third days (avg %s) (ρ = %+.2f, %s, n = %d).",
			strings.ToLower(cell.Driver.Label), dirWord, lagText, strings.ToLower(cell.Outcome.Label),
			formatMetricVal(lowX, cell.Driver.Unit), strings.ToLower(cell.Outcome.Label), formatMetricVal(lowY, cell.Outcome.Unit),
			formatMetricVal(highY, cell.Outcome.Unit), formatMetricVal(highX, cell.Driver.Unit),
			cell.SpearmanR, formatPValue(cell.PValue), cell.N)
	}

	return fmt.Sprintf("Higher %s correlates with %s %s %s (Spearman ρ = %+.2f, %s, n = %d).",
		strings.ToLower(cell.Driver.Label), dirWord, lagText, strings.ToLower(cell.Outcome.Label),
		cell.SpearmanR, formatPValue(cell.PValue), cell.N)
}

func buildDriverInsights(auto AutonomicSummary, sleep SleepSummary, load LoadSummary, activities []db.Activity) []InsightCard {
	hrvMat := BuildCorrelationMatrix("hrv_z", auto, sleep, load, activities)
	rhrMat := BuildCorrelationMatrix("rhr_delta", auto, sleep, load, activities)

	type cand struct {
		cell CorrelationCell
	}
	var bestPerPair []cand
	for _, mat := range []CorrelationMatrix{hrvMat, rhrMat} {
		for _, row := range mat.Rows {
			var best *CorrelationCell
			for i := range row.Cells {
				c := &row.Cells[i]
				if !c.Strong {
					continue
				}
				if best == nil || math.Abs(c.SpearmanR) > math.Abs(best.SpearmanR) {
					best = c
				}
			}
			if best != nil {
				bestPerPair = append(bestPerPair, cand{cell: *best})
			}
		}
	}

	sort.Slice(bestPerPair, func(i, j int) bool {
		ai := math.Abs(bestPerPair[i].cell.SpearmanR)
		aj := math.Abs(bestPerPair[j].cell.SpearmanR)
		if ai != aj {
			return ai > aj
		}
		return bestPerPair[i].cell.PValue < bestPerPair[j].cell.PValue
	})

	limit := min(3, len(bestPerPair))
	cards := make([]InsightCard, 0, limit)
	for _, item := range bestPerPair[:limit] {
		c := item.cell
		cards = append(cards, buildDriverCard(c, auto.Latest.HRVBaseSD))
	}
	return cards
}

func buildDriverCard(c CorrelationCell, hrvBaseSD float64) InsightCard {
	lagPhrase := formatLagPhrase(c.LagDays)
	harmful := (c.Outcome.Key == "hrv_z" && c.SpearmanR < 0) || (c.Outcome.Key == "rhr_delta" && c.SpearmanR > 0)
	sev := "good"
	if harmful {
		sev = "warn"
	}

	effectWord := "boosts"
	if c.Outcome.Key == "hrv_z" && c.SpearmanR < 0 {
		effectWord = "suppresses"
	} else if c.Outcome.Key == "rhr_delta" && c.SpearmanR > 0 {
		effectWord = "elevates"
	} else if c.Outcome.Key == "rhr_delta" && c.SpearmanR < 0 {
		effectWord = "lowers"
	}
	title := fmt.Sprintf("%s %s %s %s", c.Driver.Label, effectWord, lagPhrase, c.Outcome.Label)

	var body string
	lowX, lowY, highX, highY, ok := tertileContrast(c.Points)
	if ok {
		lowOut := formatOutcomeContrast(c.Outcome, lowY, hrvBaseSD)
		highOut := formatOutcomeContrast(c.Outcome, highY, hrvBaseSD)
		body = fmt.Sprintf("Across your lowest third of %s days (avg %s), %s %s averaged %s; on your highest third (avg %s), it shifted to %s.",
			strings.ToLower(c.Driver.Label), formatMetricVal(lowX, c.Driver.Unit),
			lagPhrase, strings.ToLower(c.Outcome.Label), lowOut,
			formatMetricVal(highX, c.Driver.Unit), highOut)
	} else {
		body = ExplainCorrelationCell(c)
	}

	return InsightCard{
		ID:       fmt.Sprintf("driver-%s-%s-t%d", c.Driver.Key, c.Outcome.Key, c.LagDays),
		Category: "Recovery Driver",
		Severity: sev,
		Title:    title,
		Body:     body,
		Evidence: fmt.Sprintf("Spearman ρ = %+.2f · %s · n = %d", c.SpearmanR, formatPValue(c.PValue), c.N),
		LinkURL:  fmt.Sprintf("/correlations?outcome=%s&driver=%s&lag=%d", c.Outcome.Key, c.Driver.Key, c.LagDays),
		LinkText: "Open correlation",
	}
}

func formatOutcomeContrast(out MetricDef, val, hrvBaseSD float64) string {
	if out.Key == "hrv_z" && hrvBaseSD > 0 {
		msDelta := val * hrvBaseSD
		return fmt.Sprintf("%+.1f ms (%+.2f SD)", msDelta, val)
	}
	return formatMetricVal(val, out.Unit)
}

func tertileContrast(pts []ScatterPoint) (lowX, lowY, highX, highY float64, ok bool) {
	if len(pts) < 9 {
		return 0, 0, 0, 0, false
	}
	cp := make([]ScatterPoint, len(pts))
	copy(cp, pts)
	sort.Slice(cp, func(i, j int) bool { return cp[i].X < cp[j].X })
	third := len(cp) / 3
	if third < 3 {
		return 0, 0, 0, 0, false
	}
	for _, p := range cp[:third] {
		lowX += p.X
		lowY += p.Y
	}
	for _, p := range cp[len(cp)-third:] {
		highX += p.X
		highY += p.Y
	}
	f := float64(third)
	return lowX / f, lowY / f, highX / f, highY / f, true
}

func buildOvernightInsights(ov OvernightSummary) []InsightCard {
	var cards []InsightCard
	if ov.NightsWithHR >= 3 && ov.MedianNadirClock != "" {
		// Compare 7d recent nadir vs overall median and absolute clock timing (630 min after 18:00 = 04:30).
		recentNadirOffset := ov.MedianNadirOffset
		if ov.NightsWithHR >= 7 {
			var recent []float64
			for i := len(ov.Nights) - 1; i >= 0 && len(recent) < 7; i-- {
				if ov.Nights[i].HasHR {
					recent = append(recent, ov.Nights[i].HRNadirOffsetMin)
				}
			}
			if len(recent) > 0 {
				recentNadirOffset = median(recent)
			}
		}
		shiftMin := recentNadirOffset - ov.MedianNadirOffset
		sev := "good"
		title := fmt.Sprintf("Overnight HR nadir settles around %s", ov.MedianNadirClock)
		if recentNadirOffset >= 630 || shiftMin >= 45 {
			sev = "warn"
			title = fmt.Sprintf("Late overnight HR nadir (%s recent vs %s median)", ov.Recent7dNadirClock, ov.MedianNadirClock)
		}
		body := fmt.Sprintf("Your lowest sleeping heart rate typically arrives around %s (recent 7-night median %s, %+.0f min shift). Earlier nadirs generally reflect smoother parasympathetic downshifting, while late nadirs often follow late meals, evening stress, or heavy afternoon sessions.",
			ov.MedianNadirClock, ov.Recent7dNadirClock, shiftMin)
		cards = append(cards, InsightCard{
			ID:       "overnight-hr-nadir",
			Category: "Overnight Curve",
			Severity: sev,
			Title:    title,
			Body:     body,
			Evidence: fmt.Sprintf("Median nadir %s · 7d %s · n = %d nights", ov.MedianNadirClock, ov.Recent7dNadirClock, ov.NightsWithHR),
			LinkURL:  "/sleep",
			LinkText: "Inspect overnight HR",
		})
	}

	if ov.NightsWithHRV >= 3 {
		earlyCount := 0
		for _, n := range ov.Nights {
			if n.EarlyDropDeficit {
				earlyCount++
			}
		}
		slope := ov.AvgSecondHalfHRV - ov.AvgFirstHalfHRV
		recentSlope := ov.Recent7dSecondHalf - ov.Recent7dFirstHalf
		sev := "info"
		title := "Balanced first-to-second half HRV curve"
		if slope >= 5.0 || float64(earlyCount)/float64(ov.NightsWithHRV) >= 0.4 {
			sev = "warn"
			title = fmt.Sprintf("First-half HRV trails second half by %.1f ms", slope)
		} else if recentSlope <= 2.0 && ov.Recent7dFirstHalf >= ov.AvgFirstHalfHRV {
			sev = "good"
			title = "Strong early-night HRV rebound"
		}
		cards = append(cards, InsightCard{
			ID:       "overnight-hrv-slope",
			Category: "Overnight Curve",
			Severity: sev,
			Title:    title,
			Body: fmt.Sprintf("Across %d nights, first-half HRV averaged %.1f ms vs %.1f ms in the second half (recent 7 nights: %.1f → %.1f ms). Early-night suppression occurred on %d of %d nights.",
				ov.NightsWithHRV, ov.AvgFirstHalfHRV, ov.AvgSecondHalfHRV, ov.Recent7dFirstHalf, ov.Recent7dSecondHalf, earlyCount, ov.NightsWithHRV),
			Evidence: fmt.Sprintf("1st half %.1f ms · 2nd half %.1f ms · n = %d", ov.AvgFirstHalfHRV, ov.AvgSecondHalfHRV, ov.NightsWithHRV),
			LinkURL:  "/sleep",
			LinkText: "Inspect overnight HRV",
		})
	}
	return cards
}

func computeChronicLags(auto AutonomicSummary, load LoadSummary) []ChronicLagPoint {
	lags := []struct {
		days  int
		label string
	}{
		{0, "0d"},
		{7, "+7d"},
		{14, "+14d"},
		{21, "+21d"},
		{28, "+28d"},
		{35, "+35d"},
	}
	out := make([]ChronicLagPoint, len(lags))
	for idx, lg := range lags {
		var hrvX, hrvY, rhrX, rhrY []float64
		for i, dl := range load.Days {
			if i < 6 {
				continue
			}
			t, err := time.Parse("2006-01-02", dl.Date)
			if err != nil {
				continue
			}
			target := t.AddDate(0, 0, lg.days).Format("2006-01-02")
			ad, ok := auto.ByDate[target]
			if !ok {
				continue
			}
			if ad.HasHRV {
				hrvX = append(hrvX, dl.Chronic28d)
				hrvY = append(hrvY, ad.HRV)
			}
			if ad.HasRHR {
				rhrX = append(rhrX, dl.Chronic28d)
				rhrY = append(rhrY, ad.RHR)
			}
		}

		pt := ChronicLagPoint{
			LagDays: lg.days,
			Label:   lg.label,
			N:       max(len(hrvX), len(rhrX)),
		}
		if len(hrvX) >= 14 {
			pt.HRVRho = finiteOrZero(spearmanRank(hrvX, hrvY))
		}
		if len(rhrX) >= 14 {
			pt.RHRRho = finiteOrZero(spearmanRank(rhrX, rhrY))
		}
		out[idx] = pt
	}
	return out
}

func computeDaysSinceVigorous(auto AutonomicSummary, load LoadSummary, activities []db.Activity, bio db.UserBiometrics) int {
	if len(activities) == 0 {
		return 0
	}
	refDate := auto.Latest.Date
	if len(load.Days) > 0 && load.Days[len(load.Days)-1].Date > refDate {
		refDate = load.Days[len(load.Days)-1].Date
	}
	earliestAct := ""
	lastVig := ""
	maxHR := float64(bio.MaxHR)
	if maxHR <= 0 {
		maxHR = 185
	}

	for _, a := range activities {
		if a.CalendarDate == "" {
			continue
		}
		if a.CalendarDate > refDate {
			refDate = a.CalendarDate
		}
		if earliestAct == "" || a.CalendarDate < earliestAct {
			earliestAct = a.CalendarDate
		}
		trimp := activityTRIMP(a, maxHR)
		isVigorous := (a.HRZ4Sec+a.HRZ5Sec >= 600) ||
			trimp >= 75 ||
			(a.DurationSec >= 1200 && a.AvgHR >= 0.80*maxHR)
		if isVigorous && a.CalendarDate > lastVig {
			lastVig = a.CalendarDate
		}
	}

	if refDate == "" {
		return 0
	}
	if lastVig == "" {
		base := earliestAct
		if len(load.Days) > 0 && (base == "" || load.Days[0].Date < base) {
			base = load.Days[0].Date
		}
		return calendarDayDiff(base, refDate)
	}
	return calendarDayDiff(lastVig, refDate)
}

func buildAdaptationInsights(lags []ChronicLagPoint, daysSinceVig int, actCount int) []InsightCard {
	var cards []InsightCard

	var bestHRV ChronicLagPoint
	bestScore := 0.0
	for _, pt := range lags {
		if pt.N >= 21 && pt.HRVRho > bestScore {
			bestScore = pt.HRVRho
			bestHRV = pt
		}
	}
	if bestScore >= 0.15 {
		cards = append(cards, InsightCard{
			ID:       "chronic-adaptation-lag",
			Category: "Training Adaptation",
			Severity: "good",
			Title:    fmt.Sprintf("Fitness adaptation peaks %s after chronic load builds", bestHRV.Label),
			Body:     fmt.Sprintf("Your 28-day chronic TRIMP load correlates positively with higher HRV %s later, reflecting aerobic adaptation rather than immediate fatigue.", bestHRV.Label),
			Evidence: fmt.Sprintf("28d TRIMP vs %s HRV: ρ = %+.2f · n = %d", bestHRV.Label, bestHRV.HRVRho, bestHRV.N),
			LinkURL:  "/load",
			LinkText: "View training load",
		})
	}

	if actCount > 0 && daysSinceVig >= 14 {
		sev := "info"
		if daysSinceVig >= 21 {
			sev = "warn"
		}
		cards = append(cards, InsightCard{
			ID:       "vigorous-stimulus-gap",
			Category: "Training Adaptation",
			Severity: sev,
			Title:    fmt.Sprintf("%d days since your last vigorous session", daysSinceVig),
			Body:     fmt.Sprintf("No session with ≥10 min in HR Zones 4–5 or TRIMP ≥75 has been logged in the last %d days. If you feel recovered, adding a controlled threshold or aerobic interval block helps maintain VO2 max.", daysSinceVig),
			Evidence: fmt.Sprintf("Vigorous gap: %d days", daysSinceVig),
			LinkURL:  "/activities",
			LinkText: "Review activities",
		})
	}
	return cards
}

func computeSportRecovery(activities []db.Activity, auto AutonomicSummary, bio db.UserBiometrics) []SportRecoveryStat {
	if len(activities) == 0 {
		return nil
	}
	maxHR := float64(bio.MaxHR)
	if maxHR <= 0 {
		maxHR = 185
	}

	type acc struct {
		sessions  int
		totalMin  float64
		totalLoad float64
		seenDates map[string]struct{}
		t1Diffs   []float64
		t2Diffs   []float64
	}
	groups := make(map[string]*acc)

	for _, a := range activities {
		sport := SportCategory(a.ActivityType)
		g, ok := groups[sport]
		if !ok {
			g = &acc{seenDates: make(map[string]struct{})}
			groups[sport] = g
		}
		g.sessions++
		g.totalMin += a.DurationSec / 60.0
		g.totalLoad += activityTRIMP(a, maxHR)

		if a.CalendarDate == "" {
			continue
		}
		if _, dup := g.seenDates[a.CalendarDate]; dup {
			continue
		}
		g.seenDates[a.CalendarDate] = struct{}{}

		t, err := time.Parse("2006-01-02", a.CalendarDate)
		if err != nil {
			continue
		}
		if d1, ok := auto.ByDate[t.AddDate(0, 0, 1).Format("2006-01-02")]; ok && d1.HasHRV && d1.HasHRVBase {
			g.t1Diffs = append(g.t1Diffs, d1.HRV-d1.HRVBaseMean)
		}
		if d2, ok := auto.ByDate[t.AddDate(0, 0, 2).Format("2006-01-02")]; ok && d2.HasHRV && d2.HasHRVBase {
			g.t2Diffs = append(g.t2Diffs, d2.HRV-d2.HRVBaseMean)
		}
	}

	stats := make([]SportRecoveryStat, 0, len(groups))
	for sport, g := range groups {
		st := SportRecoveryStat{
			Sport:         sport,
			Sessions:      g.sessions,
			AvgDurMin:     g.totalMin / float64(g.sessions),
			AvgTRIMP:      g.totalLoad / float64(g.sessions),
			AvgNextDayHRV: meanSlice(g.t1Diffs),
			AvgDay2HRV:    meanSlice(g.t2Diffs),
			PairedT1:      len(g.t1Diffs),
			PairedT2:      len(g.t2Diffs),
		}
		switch {
		case st.PairedT1 > 0 && st.PairedT2 > 0:
			st.Summary = fmt.Sprintf("HRV %+.1f ms at T+1, %+.1f ms at T+2 vs baseline", st.AvgNextDayHRV, st.AvgDay2HRV)
		case st.PairedT1 > 0:
			st.Summary = fmt.Sprintf("HRV %+.1f ms at T+1 vs baseline", st.AvgNextDayHRV)
		default:
			st.Summary = "Need more baseline-paired nights to measure HRV rebound"
		}
		stats = append(stats, st)
	}

	sort.Slice(stats, func(i, j int) bool {
		if stats[i].Sessions != stats[j].Sessions {
			return stats[i].Sessions > stats[j].Sessions
		}
		return stats[i].Sport < stats[j].Sport
	})
	return stats
}

func buildSportImpactInsights(stats []SportRecoveryStat) []InsightCard {
	var paired []SportRecoveryStat
	for _, s := range stats {
		if s.PairedT1 >= 3 {
			paired = append(paired, s)
		}
	}
	if len(paired) == 0 {
		return nil
	}

	if len(paired) == 1 {
		s := paired[0]
		sev := "info"
		if s.AvgNextDayHRV <= -3.0 {
			sev = "warn"
		} else if s.AvgNextDayHRV >= 1.5 {
			sev = "good"
		}
		return []InsightCard{{
			ID:       "sport-impact-primary",
			Category: "Sport Impact",
			Severity: sev,
			Title:    fmt.Sprintf("%s shifts next-day HRV by %+.1f ms", s.Sport, s.AvgNextDayHRV),
			Body:     fmt.Sprintf("Across %d sessions (avg %.0f min, %.0f TRIMP), next-day HRV averaged %+.1f ms vs baseline and %+.1f ms on T+2.", s.Sessions, s.AvgDurMin, s.AvgTRIMP, s.AvgNextDayHRV, s.AvgDay2HRV),
			Evidence: fmt.Sprintf("%s · T+1 n = %d · T+2 n = %d", s.Sport, s.PairedT1, s.PairedT2),
			LinkURL:  "/activities",
			LinkText: "View activities",
		}}
	}

	// Find most taxing (lowest T+1 delta) and most restorative (highest T+1 delta).
	taxing := paired[0]
	restorative := paired[0]
	for _, s := range paired[1:] {
		if s.AvgNextDayHRV < taxing.AvgNextDayHRV {
			taxing = s
		}
		if s.AvgNextDayHRV > restorative.AvgNextDayHRV {
			restorative = s
		}
	}
	if taxing.Sport == restorative.Sport {
		return nil
	}

	return []InsightCard{{
		ID:       "sport-impact-comparison",
		Category: "Sport Impact",
		Severity: "info",
		Title:    fmt.Sprintf("%s taxes overnight recovery more than %s", taxing.Sport, restorative.Sport),
		Body:     fmt.Sprintf("%s (%d sessions, avg %.0f TRIMP) is followed by %+.1f ms HRV at T+1 (%+.1f ms at T+2), whereas %s (%d sessions, avg %.0f TRIMP) averages %+.1f ms at T+1.", taxing.Sport, taxing.Sessions, taxing.AvgTRIMP, taxing.AvgNextDayHRV, taxing.AvgDay2HRV, restorative.Sport, restorative.Sessions, restorative.AvgTRIMP, restorative.AvgNextDayHRV),
		Evidence: fmt.Sprintf("%s (n=%d) vs %s (n=%d)", taxing.Sport, taxing.PairedT1, restorative.Sport, restorative.PairedT1),
		LinkURL:  "/activities",
		LinkText: "Compare sports",
	}}
}

func computeWeeklyRhythm(auto AutonomicSummary) []WeekdayStat {
	labels := []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}
	type acc struct {
		hrvSum, rhrSum, stressSum float64
		hrvN, rhrN, stressN, n    int
	}
	var buckets [7]acc

	for _, d := range auto.Days {
		t, err := time.Parse("2006-01-02", d.Date)
		if err != nil {
			continue
		}
		idx := (int(t.Weekday()) + 6) % 7 // Mon=0 .. Sun=6
		b := &buckets[idx]
		b.n++
		if d.HasHRV {
			b.hrvSum += d.HRV
			b.hrvN++
		}
		if d.HasRHR {
			b.rhrSum += d.RHR
			b.rhrN++
		}
		if d.AvgStress > 0 {
			b.stressSum += float64(d.AvgStress)
			b.stressN++
		}
	}

	out := make([]WeekdayStat, 7)
	for i, lbl := range labels {
		b := buckets[i]
		ws := WeekdayStat{Weekday: lbl, N: b.n}
		if b.hrvN > 0 {
			ws.AvgHRV = b.hrvSum / float64(b.hrvN)
		}
		if b.rhrN > 0 {
			ws.AvgRHR = b.rhrSum / float64(b.rhrN)
		}
		if b.stressN > 0 {
			ws.AvgStress = b.stressSum / float64(b.stressN)
		}
		out[i] = ws
	}
	return out
}

func buildWeeklyRhythmInsights(rhythm []WeekdayStat) []InsightCard {
	var totalN int
	var best, worst *WeekdayStat
	for i := range rhythm {
		totalN += rhythm[i].N
		if rhythm[i].AvgHRV <= 0 || rhythm[i].N < 2 {
			continue
		}
		if best == nil || rhythm[i].AvgHRV > best.AvgHRV {
			best = &rhythm[i]
		}
		if worst == nil || rhythm[i].AvgHRV < worst.AvgHRV {
			worst = &rhythm[i]
		}
	}
	if totalN < 14 || best == nil || worst == nil || best.Weekday == worst.Weekday {
		return nil
	}
	spread := best.AvgHRV - worst.AvgHRV
	if spread < 1.5 {
		return nil
	}

	return []InsightCard{{
		ID:       "weekly-rhythm-hrv",
		Category: "Weekly Rhythm",
		Severity: "info",
		Title:    fmt.Sprintf("Recovery peaks on %s and dips on %s", best.Weekday, worst.Weekday),
		Body:     fmt.Sprintf("Your HRV averages %.1f ms on %s (RHR %.1f bpm) vs %.1f ms on %s (RHR %.1f bpm, stress %.0f) — a %.1f ms weekly swing.", best.AvgHRV, best.Weekday, best.AvgRHR, worst.AvgHRV, worst.Weekday, worst.AvgRHR, worst.AvgStress, spread),
		Evidence: fmt.Sprintf("%s %.1f ms vs %s %.1f ms · n = %d days", best.Weekday, best.AvgHRV, worst.Weekday, worst.AvgHRV, totalN),
		LinkURL:  "/trends",
		LinkText: "View weekly trends",
	}}
}

func buildSystemicStrainInsights(auto AutonomicSummary, load LoadSummary) []InsightCard {
	n := len(auto.Days)
	if n < 7 {
		return nil
	}
	start := max(0, n-14)
	recent := auto.Days[start:]

	var strainDates []string
	var maxStress int
	var maxRHRDelta float64
	for _, d := range recent {
		dl := load.ByDate[d.Date]
		if dl.TRIMP >= 25 {
			continue
		}
		highStress := d.AvgStress >= 40
		highRHR := d.HasRHRBase && d.RHRDelta >= 3.0
		high24HR := d.HasAvgHR && d.AvgHR7d > 0 && d.AvgHR >= d.AvgHR7d+5.0
		lowHRV := d.HasHRVBase && d.HRVZ <= -1.0
		if highStress || highRHR || high24HR || lowHRV {
			strainDates = append(strainDates, d.Date)
			if d.AvgStress > maxStress {
				maxStress = d.AvgStress
			}
			if d.RHRDelta > maxRHRDelta {
				maxRHRDelta = d.RHRDelta
			}
		}
	}

	if len(strainDates) < 2 {
		return nil
	}
	sev := "warn"
	if len(strainDates) >= 4 {
		sev = "alert"
	}
	return []InsightCard{{
		ID:       "non-exercise-strain",
		Category: "Systemic Strain",
		Severity: sev,
		Title:    fmt.Sprintf("Non-exercise physiological strain on %d recent rest days", len(strainDates)),
		Body:     fmt.Sprintf("Over the last %d days, %d low-training days (TRIMP < 25) still showed elevated stress (up to %d), raised resting/24h HR (%+.1f bpm), or suppressed HRV — pointing to non-workout stressors such as poor sleep, travel, or fighting an illness.", len(recent), len(strainDates), maxStress, maxRHRDelta),
		Evidence: fmt.Sprintf("%d rest/light days flagged in trailing %dd", len(strainDates), len(recent)),
		LinkURL:  "/trends",
		LinkText: "Inspect stress & RHR",
	}}
}

func buildSleepInsights(sleep SleepSummary) []InsightCard {
	if len(sleep.Nights) == 0 {
		return nil
	}
	var cards []InsightCard

	if sleep.MedianHours > 0 {
		sev := "info"
		title := fmt.Sprintf("Median sleep duration is %.1f hours", sleep.MedianHours)
		if sleep.MedianHours < 6.8 {
			sev = "warn"
			title = fmt.Sprintf("Sleep duration runs short (%.1f h median)", sleep.MedianHours)
		} else if sleep.MedianHours >= 7.3 && (sleep.BedtimeSDMin30d == 0 || sleep.BedtimeSDMin30d < 40) {
			sev = "good"
			title = fmt.Sprintf("Consistent %.1f h sleep schedule", sleep.MedianHours)
		}

		timingClause := ""
		if sleep.MedianBedtimeMin > 0 || sleep.MedianWakeMin > 0 {
			timingClause = fmt.Sprintf(" Typical window is %s to %s", FormatOffset1800(sleep.MedianBedtimeMin), FormatOffset1800(sleep.MedianWakeMin))
			if sleep.BedtimeSDMin30d > 0 {
				timingClause += fmt.Sprintf(" (±%.0f min bedtime SD over 30d).", sleep.BedtimeSDMin30d)
			} else {
				timingClause += "."
			}
		}

		cards = append(cards, InsightCard{
			ID:       "sleep-quantity-consistency",
			Category: "Sleep Quality",
			Severity: sev,
			Title:    title,
			Body:     fmt.Sprintf("Across %d nights, your median total sleep is %.2f hours.%s", len(sleep.Nights), sleep.MedianHours, timingClause),
			Evidence: fmt.Sprintf("Median %.2f h · Bedtime SD %.0f min · n = %d", sleep.MedianHours, sleep.BedtimeSDMin30d, len(sleep.Nights)),
			LinkURL:  "/sleep",
			LinkText: "Open sleep analysis",
		})
	}

	if sleep.AvgEfficiencyPct > 0 {
		var awakeMins []float64
		for _, n := range sleep.Nights {
			if n.TotalHours > 0 {
				awakeMins = append(awakeMins, n.AwakeHours*60.0)
			}
		}
		avgAwake := meanSlice(awakeMins)
		sev := "info"
		title := fmt.Sprintf("Sleep efficiency averages %.1f%%", sleep.AvgEfficiencyPct)
		if sleep.AvgEfficiencyPct < 88.0 {
			sev = "warn"
			title = fmt.Sprintf("Sleep fragmentation reducing efficiency (%.1f%%)", sleep.AvgEfficiencyPct)
		} else if sleep.AvgEfficiencyPct >= 92.0 {
			sev = "good"
			title = fmt.Sprintf("High sleep efficiency (%.1f%%)", sleep.AvgEfficiencyPct)
		}
		cards = append(cards, InsightCard{
			ID:       "sleep-efficiency",
			Category: "Sleep Quality",
			Severity: sev,
			Title:    title,
			Body:     fmt.Sprintf("You spend %.1f%% of time in bed actually asleep, averaging %.0f minutes awake after sleep onset.", sleep.AvgEfficiencyPct, avgAwake),
			Evidence: fmt.Sprintf("Efficiency %.1f%% · Avg awake %.0f min · n = %d", sleep.AvgEfficiencyPct, avgAwake, len(sleep.Nights)),
			LinkURL:  "/sleep",
			LinkText: "Check sleep stages",
		})
	}

	if len(sleep.Nights) >= 7 {
		absJetlag := math.Abs(sleep.SocialJetlagMin)
		sev := "good"
		title := "Minimal weekend social jetlag"
		if absJetlag >= 90 {
			sev = "alert"
			title = fmt.Sprintf("Strong weekend social jetlag (%+.0f min)", sleep.SocialJetlagMin)
		} else if absJetlag >= 45 {
			sev = "warn"
			title = fmt.Sprintf("Moderate weekend social jetlag (%+.0f min)", sleep.SocialJetlagMin)
		}
		cards = append(cards, InsightCard{
			ID:       "sleep-social-jetlag",
			Category: "Sleep Quality",
			Severity: sev,
			Title:    title,
			Body:     fmt.Sprintf("Over the last 30 nights, your weekend sleep midpoint shifted by %+.0f minutes compared with weekdays.", sleep.SocialJetlagMin),
			Evidence: fmt.Sprintf("Midpoint shift %+.0f min · 30d wake SD %.0f min", sleep.SocialJetlagMin, sleep.WakeSDMin30d),
			LinkURL:  "/sleep",
			LinkText: "View sleep timing",
		})
	}

	return cards
}

func checkMaxHRCalibration(activities []db.Activity, bio db.UserBiometrics) (observedMax float64, needsUpdate bool, cards []InsightCard) {
	configured := bio.MaxHR
	if configured <= 0 {
		configured = 185
	}
	var topAct string
	for _, a := range activities {
		if a.MaxHR > 0 && a.MaxHR <= 230 && a.MaxHR > observedMax {
			observedMax = a.MaxHR
			topAct = a.ActivityName
		}
	}
	if observedMax > float64(configured) {
		needsUpdate = true
		cards = append(cards, InsightCard{
			ID:       "calibration-max-hr",
			Category: "Calibration",
			Severity: "warn",
			Title:    fmt.Sprintf("Observed Max HR (%.0f bpm) exceeds configured %d bpm", observedMax, configured),
			Body:     fmt.Sprintf("Activity %q reached %.0f bpm, above your configured Max HR of %d bpm. Updating your Max HR in Settings prevents overestimating TRIMP and Zone 4–5 time.", topAct, observedMax, configured),
			Evidence: fmt.Sprintf("Observed %.0f bpm vs configured %d bpm", observedMax, configured),
			LinkURL:  "/settings",
			LinkText: "Update Max HR",
		})
	}
	return observedMax, needsUpdate, cards
}

func buildDailyBrief(auto AutonomicSummary, sleep SleepSummary, load LoadSummary, overnight OvernightSummary, topDrivers []InsightCard) DailyBrief {
	if len(auto.Days) == 0 {
		return DailyBrief{
			Status:      "Balanced & Steady",
			Severity:    "info",
			Headline:    "Sync telemetry to unlock your daily recovery brief",
			Summary:     "Once daily wellness, sleep, and HRV records are available, your personal readiness brief will appear here.",
			SleepCue:    "No sleep window synced yet.",
			TrainingCue: "No training load synced yet.",
		}
	}

	latest := auto.Latest
	hasAlertFlag := false
	for _, f := range auto.Flags {
		if f.Severity == "alert" {
			hasAlertFlag = true
			break
		}
	}

	var status, severity, headline string
	switch {
	case hasAlertFlag || (latest.HasHRVBase && latest.HRVZ <= -1.5) || (latest.HasHRVBase && latest.HRVZ <= -1.0 && latest.HasRHRBase && latest.RHRZ >= 0.5):
		status = "Recovery Needed"
		severity = "alert"
		headline = "Autonomic markers show notable strain — prioritize recovery today"
	case latest.Quadrant == QuadrantSympathetic || latest.Quadrant == QuadrantParasympathetic ||
		(latest.HasHRVBase && latest.HRVZ < -0.5) || (latest.HasRHRBase && latest.RHRZ > 0.6) || load.CurrentACWR > 1.3:
		status = "Watchful — Mild Strain"
		severity = "warn"
		headline = "Mild autonomic or load strain detected — keep intensity controlled"
	case latest.Quadrant == QuadrantPrimed ||
		(latest.HasHRVBase && latest.HRVZ >= 0.5 && (!latest.HasRHRBase || latest.RHRZ <= 0.0)):
		status = "Primed for Effort"
		severity = "good"
		headline = "Autonomic readiness is high — green light for quality training"
	default:
		status = "Balanced & Steady"
		severity = "info"
		headline = "Autonomic markers are steady inside your 60-day baseline"
	}

	var parts []string
	if latest.HasHRV {
		if latest.HasHRVBase {
			parts = append(parts, fmt.Sprintf("HRV %.0f ms (%+.1f ms, Z %+.2f SD)", latest.HRV, latest.HRV-latest.HRVBaseMean, latest.HRVZ))
		} else {
			parts = append(parts, fmt.Sprintf("HRV %.0f ms", latest.HRV))
		}
	}
	if latest.HasRHR {
		if latest.HasRHRBase {
			parts = append(parts, fmt.Sprintf("RHR %.0f bpm (%+.1f bpm vs 60d mean)", latest.RHR, latest.RHRDelta))
		} else {
			parts = append(parts, fmt.Sprintf("RHR %.0f bpm", latest.RHR))
		}
	}
	if load.CurrentACWR > 0 {
		parts = append(parts, fmt.Sprintf("ACWR %.2f", load.CurrentACWR))
	}
	summary := strings.Join(parts, " · ")

	primaryDriver := "Building baseline (need ≥14 paired days for statistical driver ranking)."
	if len(topDrivers) > 0 {
		primaryDriver = topDrivers[0].Title
	} else if overnight.NightsWithHR > 0 && overnight.Recent7dNadirClock != "" {
		primaryDriver = fmt.Sprintf("Recent overnight HR nadir at %s", overnight.Recent7dNadirClock)
	}

	sleepCue := "No sleep record for latest date."
	if sn, ok := sleep.ByDate[latest.Date]; ok && sn.TotalHours > 0 {
		sleepCue = fmt.Sprintf("%.1f h slept (%.0f%% efficiency)", sn.TotalHours, sn.EfficiencyPct)
		if sn.HasTiming {
			sleepCue += fmt.Sprintf(", bedtime %s", FormatOffset1800(sn.StartOffsetMin))
		}
	} else if sleep.MedianHours > 0 {
		sleepCue = fmt.Sprintf("30d median %.1f h sleep, %.0f%% efficiency", sleep.MedianHours, sleep.AvgEfficiencyPct)
	}

	trainingCue := fmt.Sprintf("7d TRIMP %.0f across %d active days.", load.Current7d, load.ActiveDays7d)
	switch severity {
	case "alert":
		trainingCue = "Favor Zone 1–2 recovery movement or full rest. " + trainingCue
	case "warn":
		trainingCue = "Keep sessions aerobic and cap high-intensity volume. " + trainingCue
	case "good":
		trainingCue = "Well positioned for threshold, strength, or long climbing work. " + trainingCue
	default:
		trainingCue = "Maintain planned training progression. " + trainingCue
	}

	return DailyBrief{
		Status:        status,
		Severity:      severity,
		Headline:      headline,
		Summary:       summary,
		PrimaryDriver: primaryDriver,
		SleepCue:      sleepCue,
		TrainingCue:   trainingCue,
		AsOfDate:      latest.Date,
	}
}

func activityTRIMP(a db.Activity, maxHR float64) float64 {
	if a.TRIMPLoad > 0 {
		return a.TRIMPLoad
	}
	if a.DurationSec > 0 && a.AvgHR > 60 {
		return ComputeTRIMP(a.DurationSec, a.AvgHR, 55, maxHR)
	}
	return 0
}

func calendarDayDiff(fromDate, toDate string) int {
	t1, err1 := time.Parse("2006-01-02", fromDate)
	t2, err2 := time.Parse("2006-01-02", toDate)
	if err1 != nil || err2 != nil {
		return 0
	}
	d := int(t2.Sub(t1).Hours() / 24)
	if d < 0 {
		return 0
	}
	return d
}

func formatLagPhrase(lag int) string {
	switch lag {
	case 0:
		return "same-day"
	case 1:
		return "next-day (T+1)"
	case 2:
		return "two days later (T+2)"
	default:
		return fmt.Sprintf("T+%dd", lag)
	}
}

func formatPValue(p float64) string {
	if p < 0.001 {
		return "p < 0.001"
	}
	return fmt.Sprintf("p = %.3f", p)
}

func formatMetricVal(v float64, unit string) string {
	switch unit {
	case "h", "SD":
		return fmt.Sprintf("%.2f %s", v, unit)
	case "bpm":
		return fmt.Sprintf("%+.1f %s", v, unit)
	case "%":
		return fmt.Sprintf("%.1f%s", v, unit)
	case "min":
		return fmt.Sprintf("%.0f %s", v, unit)
	default:
		return fmt.Sprintf("%.1f %s", v, unit)
	}
}

func finiteOrZero(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
