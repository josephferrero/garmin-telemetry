package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/josephferrero/garmin-telemetry/internal/analytics"
	"github.com/josephferrero/garmin-telemetry/internal/db"
	"github.com/josephferrero/garmin-telemetry/internal/sync"
)

type keyLabel struct {
	Key   string
	Label string
}

var rangeOptions = []keyLabel{
	{Key: "30", Label: "30D"},
	{Key: "90", Label: "90D"},
	{Key: "180", Label: "180D"},
	{Key: "365", Label: "1Y"},
	{Key: "all", Label: "ALL"},
}

var sportOptions = []keyLabel{
	{Key: "all", Label: "All"},
	{Key: "cycling", Label: "Cycling"},
	{Key: "running", Label: "Running"},
	{Key: "hiking", Label: "Hiking"},
	{Key: "strength", Label: "Strength"},
	{Key: "walking", Label: "Walking"},
	{Key: "other", Label: "Other"},
}

type baseLayout struct {
	Title     string
	ActiveNav string
	DemoMode  bool
}

func (s *Server) baseData(r *http.Request, title, nav string) baseLayout {
	st, _ := s.store.GetAuthState(r.Context())
	return baseLayout{Title: title, ActiveNav: nav, DemoMode: st.DemoMode}
}

const rangeCookieName = "garmin_telemetry_range"

func isValidRange(raw string) bool {
	switch raw {
	case "30", "90", "180", "365", "all":
		return true
	default:
		return false
	}
}

func parseRangeStart(raw string) (key, label, fromDate string) {
	switch raw {
	case "30":
		return "30", "Last 30 Days", time.Now().AddDate(0, 0, -29).Format("2006-01-02")
	case "180":
		return "180", "Last 180 Days", time.Now().AddDate(0, 0, -179).Format("2006-01-02")
	case "365":
		return "365", "Last 365 Days", time.Now().AddDate(0, 0, -364).Format("2006-01-02")
	case "all":
		return "all", "All History", ""
	default:
		return "90", "Last 90 Days", time.Now().AddDate(0, 0, -89).Format("2006-01-02")
	}
}

func (s *Server) resolveRange(w http.ResponseWriter, r *http.Request) (key, label, fromDate string) {
	if q := r.URL.Query().Get("range"); isValidRange(q) {
		if w != nil {
			http.SetCookie(w, &http.Cookie{
				Name:     rangeCookieName,
				Value:    q,
				Path:     "/",
				MaxAge:   365 * 24 * 3600,
				HttpOnly: true,
				SameSite: http.SameSiteLaxMode,
				Secure:   s.isSecureRequest(r),
			})
		}
		return parseRangeStart(q)
	}
	if c, err := r.Cookie(rangeCookieName); err == nil && isValidRange(c.Value) {
		return parseRangeStart(c.Value)
	}
	return parseRangeStart("90")
}

// gaugePct maps a z-score in [-2, +2] linearly to [5..95] (0 -> 50, -1 -> 25, +1 -> 75).
func gaugePct(z float64) int {
	pct := int(math.Round(50.0 + z*25.0))
	if pct < 5 {
		return 5
	}
	if pct > 95 {
		return 95
	}
	return pct
}

func formatLagLabel(lag int) string {
	switch lag {
	case 0:
		return "Same Day (T+0)"
	case 1:
		return "Next Morning (T+1)"
	case 2:
		return "2 Nights Later (T+2)"
	default:
		return fmt.Sprintf("T+%d", lag)
	}
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rangeKey, rangeLabel, fromDate := s.resolveRange(w, r)

	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	hrvs, _ := s.store.ListDailyHRV(ctx, "", "")
	sleeps, _ := s.store.ListDailySleep(ctx, "", "")
	acts, _ := s.store.ListActivities(ctx, "", "", "")
	bio, _ := s.store.GetBiometrics(ctx)
	missingAvgHR, _ := s.store.ListDatesMissingAvgHR(ctx, fromDate, "")
	vo2max, fitAge, avgSpO2 := s.store.GetLatestVitals(ctx)
	latestFitAge, fitAgeErr := s.store.GetLatestFitnessAge(ctx)

	load := analytics.BuildLoadSummary(sums, acts, "all")
	auto := analytics.BuildAutonomicSeries(sums, hrvs, load.ByDate)
	slp := analytics.BuildSleepSummary(sleeps)
	overnight := s.getOvernightSummary(ctx, sleeps)
	insights := analytics.BuildInsights(auto, slp, load, overnight, acts, bio)

	type overviewData struct {
		baseLayout
		Range              string
		RangeLabel         string
		RangeOptions       []keyLabel
		HasData            bool
		HasVitals          bool
		VO2MaxFmt          string
		FitnessAgeFmt      string
		ChronologicalFmt   string
		AchievableFmt      string
		FitnessAgeDeltaFmt string
		SpO2Fmt            string
		MissingAvgHRCount  int
		RangeDays          int
		Brief              analytics.DailyBrief
		InsightCards       []analytics.InsightCard
		LatestHRV          string
		HRVBase            string
		HRV7d              string
		HRVExplain         string
		HRVGaugePct        int
		HRVGaugeShow       bool
		HRVBadgeClass      string
		HRVBadgeText       string
		LatestRHR          string
		RHRBase            string
		RHR7d              string
		RHRExplain         string
		RHRGaugePct        int
		RHRGaugeShow       bool
		RHRBadgeClass      string
		RHRBadgeText       string
		BedSDMin           string
		MedianSleepH       string
		SocialJetlag       string
		SleepExplain       string
		SleepBadgeClass    string
		SleepBadgeText     string
		Load7d             string
		ActiveDays7d       int
		Strength7d         int
		LoadExplain        string
		LoadSub            string
		LoadBadgeClass     string
		LoadBadgeText      string
		Flags              []analytics.SignalFlag
	}

	rangeDays, _ := strconv.Atoi(rangeKey)
	if rangeDays <= 0 {
		rangeDays = 365
	}

	vo2Str, faStr, spo2Str := "—", "—", "—"
	if vo2max > 0 {
		vo2Str = fmt.Sprintf("%.1f", vo2max)
	}
	if avgSpO2 > 0 {
		spo2Str = fmt.Sprintf("%.1f%%", avgSpO2)
	}

	var chronStr, achStr, deltaStr string
	effectiveFitAge := fitAge
	if fitAgeErr == nil && latestFitAge.FitnessAge > 0 {
		effectiveFitAge = latestFitAge.FitnessAge
	}
	if effectiveFitAge > 0 {
		faStr = fmt.Sprintf("%.1f yrs", effectiveFitAge)
		if fitAgeErr == nil && latestFitAge.ChronologicalAge > 0 {
			chronStr = fmt.Sprintf("%.1f", latestFitAge.ChronologicalAge)
			diff := latestFitAge.ChronologicalAge - effectiveFitAge
			switch {
			case diff >= 0.1:
				deltaStr = fmt.Sprintf("%.1f yrs younger than age %.1f", diff, latestFitAge.ChronologicalAge)
			case diff <= -0.1:
				deltaStr = fmt.Sprintf("%.1f yrs above age %.1f", -diff, latestFitAge.ChronologicalAge)
			default:
				deltaStr = fmt.Sprintf("Matches chronological age %.1f", latestFitAge.ChronologicalAge)
			}
		} else {
			deltaStr = "Garmin physiological estimate"
		}
		if fitAgeErr == nil && latestFitAge.AchievableAge > 0 {
			achStr = fmt.Sprintf("%.1f yrs", latestFitAge.AchievableAge)
		}
	}

	cards := insights.Cards
	if len(cards) > 6 {
		cards = cards[:6]
	}

	data := overviewData{
		baseLayout:         s.baseData(r, "Overview", "overview"),
		Range:              rangeKey,
		RangeLabel:         rangeLabel,
		RangeOptions:       rangeOptions,
		HasData:            len(auto.Days) > 0,
		HasVitals:          vo2max > 0 || effectiveFitAge > 0 || avgSpO2 > 0,
		VO2MaxFmt:          vo2Str,
		FitnessAgeFmt:      faStr,
		ChronologicalFmt:   chronStr,
		AchievableFmt:      achStr,
		FitnessAgeDeltaFmt: deltaStr,
		SpO2Fmt:            spo2Str,
		MissingAvgHRCount:  len(missingAvgHR),
		RangeDays:          rangeDays,
		Brief:              insights.Brief,
		InsightCards:       cards,
		Flags:              auto.Flags,
	}

	if data.HasData {
		l := auto.Latest
		if l.HasHRV {
			data.LatestHRV = fmt.Sprintf("%.0f", l.HRV)
		} else {
			data.LatestHRV = "—"
		}
		data.HRV7d = fmt.Sprintf("%.1f ms", l.HRV7d)
		if l.HasHRVBase && l.HasHRV {
			data.HRVGaugeShow = true
			data.HRVGaugePct = gaugePct(l.HRVZ)
			data.HRVBase = fmt.Sprintf("%.1f ± %.1f ms · 7d: %.1f ms", l.HRVBaseMean, l.HRVBaseSD, l.HRV7d)
			diff := l.HRV - l.HRVBaseMean
			if diff >= 0 {
				data.HRVExplain = fmt.Sprintf("%.1f ms above your 60-day average (%+.2f SD)", diff, l.HRVZ)
			} else {
				data.HRVExplain = fmt.Sprintf("%.1f ms below your 60-day average (%+.2f SD)", math.Abs(diff), l.HRVZ)
			}
			switch {
			case l.HRVZ <= -1.0:
				data.HRVBadgeClass = "badge-alert"
				data.HRVBadgeText = "Suppression Alert"
			case l.HRVZ < -0.5:
				data.HRVBadgeClass = "badge-warn"
				data.HRVBadgeText = "Below Normal"
			case l.HRVZ >= 0.5:
				data.HRVBadgeClass = "badge-good"
				data.HRVBadgeText = "Above Normal"
			default:
				data.HRVBadgeClass = "badge-info"
				data.HRVBadgeText = "In Normal Range"
			}
		} else if l.HasHRVBase {
			data.HRVBase = fmt.Sprintf("%.1f ± %.1f ms · 7d: %.1f ms", l.HRVBaseMean, l.HRVBaseSD, l.HRV7d)
			data.HRVExplain = "No overnight HRV recorded for latest date"
			data.HRVBadgeClass = "badge-muted"
			data.HRVBadgeText = "No Reading"
		} else {
			data.HRVBase = "Need 14+ nights for baseline"
			data.HRVExplain = "Building 14-day baseline"
			data.HRVBadgeClass = "badge-muted"
			data.HRVBadgeText = "Building Baseline"
		}

		if l.HasRHR {
			data.LatestRHR = fmt.Sprintf("%.0f", l.RHR)
		} else {
			data.LatestRHR = "—"
		}
		data.RHR7d = fmt.Sprintf("%.1f bpm", l.RHR7d)
		if l.HasRHRBase && l.HasRHR {
			data.RHRGaugeShow = true
			data.RHRGaugePct = gaugePct(l.RHRZ)
			data.RHRBase = fmt.Sprintf("%.1f ± %.1f bpm · 7d: %.1f bpm", l.RHRBaseMean, l.RHRBaseSD, l.RHR7d)
			switch {
			case l.RHRDelta <= -0.3:
				data.RHRExplain = fmt.Sprintf("%.1f bpm lower than your 60-day average — calmer baseline", math.Abs(l.RHRDelta))
			case l.RHRDelta >= 0.3:
				data.RHRExplain = fmt.Sprintf("%+.1f bpm above normal — mild strain", l.RHRDelta)
			default:
				data.RHRExplain = fmt.Sprintf("Steady near your 60-day average (%+.1f bpm)", l.RHRDelta)
			}
			switch {
			case l.RHRZ >= 1.0:
				data.RHRBadgeClass = "badge-alert"
				data.RHRBadgeText = "Elevated"
			case l.RHRZ >= 0.5:
				data.RHRBadgeClass = "badge-warn"
				data.RHRBadgeText = "Elevated"
			case l.RHRZ <= -0.5:
				data.RHRBadgeClass = "badge-good"
				data.RHRBadgeText = "Recovering Low"
			default:
				data.RHRBadgeClass = "badge-info"
				data.RHRBadgeText = "Normal Range"
			}
		} else if l.HasRHRBase {
			data.RHRBase = fmt.Sprintf("%.1f ± %.1f bpm · 7d: %.1f bpm", l.RHRBaseMean, l.RHRBaseSD, l.RHR7d)
			data.RHRExplain = "No resting HR recorded for latest date"
			data.RHRBadgeClass = "badge-muted"
			data.RHRBadgeText = "No Reading"
		} else {
			data.RHRBase = "Need 14+ days for baseline"
			data.RHRExplain = "Building 14-day baseline"
			data.RHRBadgeClass = "badge-muted"
			data.RHRBadgeText = "Building Baseline"
		}

		data.BedSDMin = fmt.Sprintf("%.0f", slp.BedtimeSDMin30d)
		data.MedianSleepH = fmt.Sprintf("%.1f", slp.MedianHours)
		data.SocialJetlag = fmt.Sprintf("%+.0fm", slp.SocialJetlagMin)
		if len(slp.Nights) == 0 {
			data.SleepExplain = "No sleep sessions synced yet"
			data.SleepBadgeClass = "badge-muted"
			data.SleepBadgeText = "No Sleep Data"
		} else {
			data.SleepExplain = fmt.Sprintf("Median %s · Weekend shift %+.0fm", formatDur(slp.MedianHours*3600), slp.SocialJetlagMin)
			switch {
			case slp.BedtimeSDMin30d > 45:
				data.SleepBadgeClass = "badge-alert"
				data.SleepBadgeText = "Irregular Schedule"
			case slp.BedtimeSDMin30d > 25:
				data.SleepBadgeClass = "badge-warn"
				data.SleepBadgeText = "Moderately Steady"
			default:
				data.SleepBadgeClass = "badge-good"
				data.SleepBadgeText = "Very Consistent"
			}
		}

		data.Load7d = fmt.Sprintf("%.0f", load.Current7d)
		data.ActiveDays7d = load.ActiveDays7d
		data.Strength7d = load.Strength7d
		if insights.DaysSinceVigorous > 0 && len(acts) > 0 {
			data.LoadSub = fmt.Sprintf("%d active days · %d strength · %dd since hard effort", load.ActiveDays7d, load.Strength7d, insights.DaysSinceVigorous)
		} else {
			data.LoadSub = fmt.Sprintf("%d active days · %d strength this week", load.ActiveDays7d, load.Strength7d)
		}
		switch {
		case load.CurrentACWR <= 0:
			data.LoadBadgeClass = "badge-muted"
			data.LoadBadgeText = "Building History"
			data.LoadExplain = fmt.Sprintf("%d active days this week · Need 28d history for ACWR", load.ActiveDays7d)
		case load.CurrentACWR > 1.4:
			data.LoadBadgeClass = "badge-alert"
			data.LoadBadgeText = "Heavy Spike"
			data.LoadExplain = fmt.Sprintf("ACWR %.2f — sharp acute spike vs 4-week load", load.CurrentACWR)
		case load.CurrentACWR > 1.2:
			data.LoadBadgeClass = "badge-warn"
			data.LoadBadgeText = "Building Up"
			data.LoadExplain = fmt.Sprintf("ACWR %.2f — acute load rising above 4-week base", load.CurrentACWR)
		case load.CurrentACWR < 0.7:
			data.LoadBadgeClass = "badge-warn"
			data.LoadBadgeText = "Detraining / Light"
			data.LoadExplain = fmt.Sprintf("ACWR %.2f — lighter week vs 4-week average", load.CurrentACWR)
		default:
			data.LoadBadgeClass = "badge-good"
			data.LoadBadgeText = "Balanced Load"
			data.LoadExplain = fmt.Sprintf("ACWR %.2f — sustainable acute vs 4-week load", load.CurrentACWR)
		}
	}

	s.renderPage(w, "overview.html", data)
}

func (s *Server) handleSleep(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rangeKey, _, fromDate := s.resolveRange(w, r)
	sleeps, _ := s.store.ListDailySleep(ctx, fromDate, "")
	hrvs, _ := s.store.ListDailyHRV(ctx, fromDate, "")
	sums, _ := s.store.ListDailySummaries(ctx, fromDate, "")
	rawSet, _ := s.store.ListIntradayHRVDates(ctx)

	allSums, _ := s.store.ListDailySummaries(ctx, "", "")
	allHrvs, _ := s.store.ListDailyHRV(ctx, "", "")
	acts, _ := s.store.ListActivities(ctx, "", "", "")
	bio, _ := s.store.GetBiometrics(ctx)

	slp := analytics.BuildSleepSummary(sleeps)
	overnight := s.getOvernightSummary(ctx, sleeps)
	load := analytics.BuildLoadSummary(allSums, acts, "all")
	auto := analytics.BuildAutonomicSeries(allSums, allHrvs, load.ByDate)
	insights := analytics.BuildInsights(auto, slp, load, overnight, acts, bio)

	var sleepInsights []analytics.InsightCard
	for _, c := range insights.Cards {
		if c.Category == "Overnight Curve" {
			sleepInsights = append(sleepInsights, c)
		}
	}
	sleepInsights = append(sleepInsights, insights.SleepInsights...)

	hrvByDate := make(map[string]float64, len(hrvs))
	for _, h := range hrvs {
		hrvByDate[h.CalendarDate] = h.LastNightAvg
	}
	rhrByDate := make(map[string]int, len(sums))
	for _, sm := range sums {
		rhrByDate[sm.CalendarDate] = sm.RestingHR
	}

	type nightRow struct {
		Date         string
		DurationFmt  string
		EffFmt       string
		AwakeFmt     string
		StressFmt    string
		RestText     string
		RestBadge    string
		NadirClock   string
		HRVHalfFmt   string
		EarlyDeficit bool
		HRVFmt       string
		RHRFmt       string
		HasRaw       bool
	}
	var recent []nightRow
	for i := len(sleeps) - 1; i >= 0 && len(recent) < 45; i-- {
		row := sleeps[i]
		meta := parseSleepRawMeta(row.RawJSON)
		awakeStr := fmt.Sprintf("%dm", row.AwakeSeconds/60)
		if meta.AwakeCount > 0 {
			awakeStr = fmt.Sprintf("%dm (%dx)", row.AwakeSeconds/60, meta.AwakeCount)
		}
		effStr := "—"
		if denom := row.SleepSeconds + row.AwakeSeconds; denom > 0 {
			effStr = fmt.Sprintf("%.0f%%", float64(row.SleepSeconds)/float64(denom)*100.0)
		}
		stressStr := "—"
		if meta.SleepStress > 0 {
			stressStr = fmt.Sprintf("%.0f", meta.SleepStress)
		}
		restText, restBadge := restlessnessBadge(meta.Restlessness)
		hrvStr := "—"
		if v := hrvByDate[row.CalendarDate]; v > 0 {
			hrvStr = fmt.Sprintf("%.0f ms", v)
		}
		rhrStr := "—"
		if v := rhrByDate[row.CalendarDate]; v > 0 {
			rhrStr = fmt.Sprintf("%d bpm", v)
		}

		ov := overnight.ByDate[row.CalendarDate]
		nadirClock := "—"
		if ov.HasHR && ov.HRNadirClock != "" {
			nadirClock = ov.HRNadirClock
		}
		hrvHalf := "—"
		if ov.HasHRV {
			hrvHalf = fmt.Sprintf("%.0f → %.0f ms", ov.HRVFirstHalf, ov.HRVSecondHalf)
		}

		recent = append(recent, nightRow{
			Date:         row.CalendarDate,
			DurationFmt:  formatDur(float64(row.SleepSeconds)),
			EffFmt:       effStr,
			AwakeFmt:     awakeStr,
			StressFmt:    stressStr,
			RestText:     restText,
			RestBadge:    restBadge,
			NadirClock:   nadirClock,
			HRVHalfFmt:   hrvHalf,
			EarlyDeficit: ov.EarlyDropDeficit,
			HRVFmt:       hrvStr,
			RHRFmt:       rhrStr,
			HasRaw:       rawSet[row.CalendarDate],
		})
	}

	medianNadir := overnight.MedianNadirClock
	if medianNadir == "" {
		medianNadir = "—"
	}
	recent7dNadir := overnight.Recent7dNadirClock
	if recent7dNadir == "" {
		recent7dNadir = "—"
	}
	avgFirstHalf := "—"
	avgSecondHalf := "—"
	if overnight.NightsWithHRV > 0 {
		avgFirstHalf = fmt.Sprintf("%.1f ms", overnight.AvgFirstHalfHRV)
		avgSecondHalf = fmt.Sprintf("%.1f ms", overnight.AvgSecondHalfHRV)
	}

	type sleepView struct {
		baseLayout
		Range              string
		RangeOptions       []keyLabel
		BedSD              string
		WakeSD             string
		MedianBed          string
		MedianWake         string
		SocialJetlag       string
		MedianHours        string
		AvgEfficiency      string
		MedianNadirClock   string
		Recent7dNadirClock string
		AvgFirstHalfFmt    string
		AvgSecondHalfFmt   string
		SleepInsights      []analytics.InsightCard
		RecentNights       []nightRow
	}

	s.renderPage(w, "sleep.html", sleepView{
		baseLayout:         s.baseData(r, "Sleep", "sleep"),
		Range:              rangeKey,
		RangeOptions:       rangeOptions,
		BedSD:              fmt.Sprintf("%.0f", slp.BedtimeSDMin30d),
		WakeSD:             fmt.Sprintf("%.0f", slp.WakeSDMin30d),
		MedianBed:          analytics.FormatOffset1800(slp.MedianBedtimeMin),
		MedianWake:         analytics.FormatOffset1800(slp.MedianWakeMin),
		SocialJetlag:       fmt.Sprintf("%+.0f", slp.SocialJetlagMin),
		MedianHours:        fmt.Sprintf("%.2f", slp.MedianHours),
		AvgEfficiency:      fmt.Sprintf("%.1f", slp.AvgEfficiencyPct),
		MedianNadirClock:   medianNadir,
		Recent7dNadirClock: recent7dNadir,
		AvgFirstHalfFmt:    avgFirstHalf,
		AvgSecondHalfFmt:   avgSecondHalf,
		SleepInsights:      sleepInsights,
		RecentNights:       recent,
	})
}

func restlessnessBadge(qual string) (text, badge string) {
	switch qual {
	case "POOR":
		return "Poor", "badge-alert"
	case "FAIR":
		return "Fair", "badge-warn"
	case "GOOD":
		return "Good", "badge-good"
	case "EXCELLENT":
		return "Excellent", "badge-good"
	default:
		return "—", "badge-muted"
	}
}

func (s *Server) handleSleepNight(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	dateStr := r.PathValue("date")
	nd, err := s.loadNightData(ctx, dateStr)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	hrvs, _ := s.store.ListDailyHRV(ctx, "", "")
	acts, _ := s.store.ListActivities(ctx, "", "", "")
	load := analytics.BuildLoadSummary(sums, acts, "all")
	auto := analytics.BuildAutonomicSeries(sums, hrvs, load.ByDate)

	var overnightSleeps []db.DailySleep
	if nd.Summary.CalendarDate != "" {
		overnightSleeps = []db.DailySleep{nd.Summary}
	}
	overnight := s.getOvernightSummary(ctx, overnightSleeps)

	winFmt := "Window unavailable"
	if nd.Summary.SleepStartLocalMS > 0 && nd.Summary.SleepEndLocalMS > 0 {
		winFmt = fmt.Sprintf("%s → %s",
			time.UnixMilli(nd.Summary.SleepStartLocalMS).UTC().Format("15:04"),
			time.UnixMilli(nd.Summary.SleepEndLocalMS).UTC().Format("15:04"))
	}
	eff := "—"
	if denom := nd.Summary.SleepSeconds + nd.Summary.AwakeSeconds; denom > 0 {
		eff = fmt.Sprintf("%.1f", float64(nd.Summary.SleepSeconds)/float64(denom)*100)
	}
	restText, restBadge := restlessnessBadge(nd.Meta.Restlessness)
	hrMin, hrMed, hrMax := "—", "—", "—"
	if nd.HRMed > 0 {
		hrMin = fmt.Sprintf("%.0f", nd.HRMin)
		hrMed = fmt.Sprintf("%.0f", nd.HRMed)
		hrMax = fmt.Sprintf("%.0f", nd.HRMax)
	}
	hrvMed, hrv1, hrv2 := "—", "—", "—"
	if nd.HRVMed > 0 {
		hrvMed = fmt.Sprintf("%.0f", nd.HRVMed)
		hrv1 = fmt.Sprintf("%.0f ms", nd.HRVFirstHalf)
		hrv2 = fmt.Sprintf("%.0f ms", nd.HRVSecHalf)
	}
	slpStress := "—"
	if nd.Meta.SleepStress > 0 {
		slpStress = fmt.Sprintf("%.0f", nd.Meta.SleepStress)
	}
	respFmt := "—"
	if nd.Summary.AvgRespiration > 0 {
		respFmt = fmt.Sprintf("%.1f", nd.Summary.AvgRespiration)
	}

	deepFmt, remFmt, lightFmt := "—", "—", "—"
	if nd.Summary.DeepSeconds > 0 {
		deepFmt = formatDur(float64(nd.Summary.DeepSeconds))
	}
	if nd.Summary.REMSeconds > 0 {
		remFmt = formatDur(float64(nd.Summary.REMSeconds))
	}
	if nd.Summary.LightSeconds > 0 {
		lightFmt = formatDur(float64(nd.Summary.LightSeconds))
	}

	nadirSummary := "No intraday HR data"
	if ov, ok := overnight.ByDate[dateStr]; ok && ov.HasHR && ov.HRNadirClock != "" {
		nadirSummary = fmt.Sprintf("%.0f bpm at %s", ov.HRNadirBPM, ov.HRNadirClock)
	} else if len(nd.HRPoints) > 0 {
		var minBPM float64
		var minMS int64
		found := false
		for _, pt := range nd.HRPoints {
			if len(pt) < 2 {
				continue
			}
			tsMS, ok1 := pt[0].(int64)
			bpm, ok2 := pt[1].(float64)
			if !ok1 || !ok2 {
				continue
			}
			if !found || bpm < minBPM || (bpm == minBPM && tsMS < minMS) {
				minBPM = bpm
				minMS = tsMS
				found = true
			}
		}
		if found {
			nadirSummary = fmt.Sprintf("%.0f bpm at %s", minBPM, time.UnixMilli(minMS).UTC().Format("15:04"))
		}
	}

	verdictTitle, verdictDetail, verdictBadge, verdictSev := buildNightVerdict(dateStr, nd, auto, nadirSummary)

	type nightView struct {
		baseLayout
		Date               string
		PrevDate           string
		NextDate           string
		HasRaw             bool
		Notice             string
		SleepWindowFmt     string
		DurationFmt        string
		AwakeMinFmt        string
		AwakeCount         int
		EfficiencyFmt      string
		RestBadgeText      string
		RestBadgeClass     string
		HRMinFmt           string
		HRMedFmt           string
		HRMaxFmt           string
		HRVMedFmt          string
		HRV1Fmt            string
		HRV2Fmt            string
		SleepStressFmt     string
		RespFmt            string
		DeepFmt            string
		REMFmt             string
		LightFmt           string
		NadirSummary       string
		NightVerdictTitle  string
		NightVerdictDetail string
		NightVerdictBadge  string
		NightVerdictStatus string
		NightVerdictSev    string
	}

	s.renderPage(w, "sleep_night.html", nightView{
		baseLayout:         s.baseData(r, "Night "+dateStr, "sleep"),
		Date:               nd.Date,
		PrevDate:           nd.PrevDate,
		NextDate:           nd.NextDate,
		HasRaw:             nd.HasRaw,
		Notice:             r.URL.Query().Get("err"),
		SleepWindowFmt:     winFmt,
		DurationFmt:        formatDur(float64(nd.Summary.SleepSeconds)),
		AwakeMinFmt:        fmt.Sprintf("%dm", nd.Summary.AwakeSeconds/60),
		AwakeCount:         nd.Meta.AwakeCount,
		EfficiencyFmt:      eff,
		RestBadgeText:      restText,
		RestBadgeClass:     restBadge,
		HRMinFmt:           hrMin,
		HRMedFmt:           hrMed,
		HRMaxFmt:           hrMax,
		HRVMedFmt:          hrvMed,
		HRV1Fmt:            hrv1,
		HRV2Fmt:            hrv2,
		SleepStressFmt:     slpStress,
		RespFmt:            respFmt,
		DeepFmt:            deepFmt,
		REMFmt:             remFmt,
		LightFmt:           lightFmt,
		NadirSummary:       nadirSummary,
		NightVerdictTitle:  verdictTitle,
		NightVerdictDetail: verdictDetail,
		NightVerdictBadge:  verdictBadge,
		NightVerdictStatus: verdictLabel(verdictSev),
		NightVerdictSev:    verdictSev,
	})
}

func verdictLabel(sev string) string {
	switch sev {
	case "good":
		return "Strong Recovery"
	case "warn":
		return "Mild Strain"
	case "alert":
		return "Suppressed"
	default:
		return "Normal Range"
	}
}

func buildNightVerdict(dateStr string, nd nightData, auto analytics.AutonomicSummary, nadirSummary string) (title, detail, badge, sev string) {
	ad, hasAuto := auto.ByDate[dateStr]
	earlyDeficit := nd.HasHRV && nd.HRVFirstHalf > 0 && nd.HRVSecHalf > 0 && nd.HRVFirstHalf < nd.HRVSecHalf-6.0

	if hasAuto && ad.HasHRVBase && ad.HasHRV {
		diff := ad.HRV - ad.HRVBaseMean
		switch {
		case ad.HRVZ <= -1.0:
			sev = "alert"
			badge = "badge-alert"
			title = "Suppressed overnight recovery"
			detail = fmt.Sprintf("Overnight HRV (%.0f ms) was %.1f ms below your 60-day average (%.1f ms).", ad.HRV, math.Abs(diff), ad.HRVBaseMean)
		case ad.HRVZ < -0.5 || earlyDeficit:
			sev = "warn"
			badge = "badge-warn"
			if earlyDeficit {
				title = "Delayed parasympathetic rebound"
				detail = fmt.Sprintf("First-half HRV (%.0f ms) trailed the second half (%.0f ms) — a sign of late meals, evening stress, or residual fatigue.", nd.HRVFirstHalf, nd.HRVSecHalf)
			} else {
				title = "Slightly below-normal HRV"
				detail = fmt.Sprintf("Overnight HRV (%.0f ms) finished %.1f ms below your 60-day average (%.1f ms).", ad.HRV, math.Abs(diff), ad.HRVBaseMean)
			}
		case ad.HRVZ >= 0.5:
			sev = "good"
			badge = "badge-good"
			title = "Strong overnight recovery"
			detail = fmt.Sprintf("Overnight HRV (%.0f ms) finished %+.1f ms above your 60-day average (%.1f ms).", ad.HRV, diff, ad.HRVBaseMean)
		default:
			sev = "info"
			badge = "badge-info"
			title = "Steady overnight recovery"
			detail = fmt.Sprintf("Overnight HRV (%.0f ms) stayed inside your normal 60-day baseline (%.1f ± %.1f ms).", ad.HRV, ad.HRVBaseMean, ad.HRVBaseSD)
		}
		if ad.HasRHRBase && ad.HasRHR {
			detail += fmt.Sprintf(" Resting HR was %.0f bpm (%+.1f bpm vs 60-day avg).", ad.RHR, ad.RHRDelta)
		}
		if nd.HasHR && nadirSummary != "No intraday HR data" {
			detail += fmt.Sprintf(" Lowest sleeping HR: %s.", nadirSummary)
		}
		return title, detail, badge, sev
	}

	if earlyDeficit {
		return "Delayed early-night HRV rebound",
			fmt.Sprintf("First-half HRV (%.0f ms) lagged the second half (%.0f ms). Lowest sleeping HR: %s.", nd.HRVFirstHalf, nd.HRVSecHalf, nadirSummary),
			"badge-warn", "warn"
	}
	if nd.Summary.SleepSeconds > 0 {
		return "Sleep session recorded",
			fmt.Sprintf("Total sleep %s with %s. Sync at least 14 days of HRV to unlock personal baseline comparison.", formatDur(float64(nd.Summary.SleepSeconds)), nadirSummary),
			"badge-info", "info"
	}
	return "Limited overnight data",
		"Fetch raw night data or run a sync in Settings to inspect HR nadir and HRV recovery for this date.",
		"badge-muted", "info"
}

type corrDrillView struct {
	DriverKey    string
	DriverLabel  string
	OutcomeKey   string
	OutcomeLabel string
	Lag          int
	LagLabel     string
	N            int
	Spearman     string
	PValue       string
	Strong       bool
	MutedReason  string
	PlainVerdict string
}

func buildCorrDrillFromData(
	driverKey, outcomeKey string,
	lag int,
	auto analytics.AutonomicSummary,
	slp analytics.SleepSummary,
	load analytics.LoadSummary,
	acts []db.Activity,
) corrDrillView {
	mat := analytics.BuildCorrelationMatrix(outcomeKey, auto, slp, load, acts)

	if lag < 0 || lag > 2 {
		lag = 1
	}
	var chosen analytics.CorrelationCell
	found := false
	for _, row := range mat.Rows {
		if row.Driver.Key == driverKey {
			chosen = row.Cells[lag]
			found = true
			break
		}
	}
	if !found && len(mat.Rows) > 0 {
		chosen = mat.Rows[0].Cells[lag]
	}

	reason := ""
	if chosen.N < 14 {
		reason = fmt.Sprintf("Not enough paired days yet (n=%d; need at least 14 days).", chosen.N)
	} else if !chosen.Strong {
		reason = fmt.Sprintf("No strong statistical link yet (|ρ|=%.2f, p=%.3f).", math.Abs(chosen.SpearmanR), chosen.PValue)
	}

	return corrDrillView{
		DriverKey:    chosen.Driver.Key,
		DriverLabel:  chosen.Driver.Label,
		OutcomeKey:   chosen.Outcome.Key,
		OutcomeLabel: chosen.Outcome.Label,
		Lag:          chosen.LagDays,
		LagLabel:     formatLagLabel(chosen.LagDays),
		N:            chosen.N,
		Spearman:     fmt.Sprintf("%+.2f", chosen.SpearmanR),
		PValue:       fmt.Sprintf("%.3f", chosen.PValue),
		Strong:       chosen.Strong,
		MutedReason:  reason,
		PlainVerdict: analytics.ExplainCorrelationCell(chosen),
	}
}

func (s *Server) buildCorrDrill(r *http.Request, driverKey, outcomeKey string, lag int) corrDrillView {
	ctx := r.Context()
	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	hrvs, _ := s.store.ListDailyHRV(ctx, "", "")
	sleeps, _ := s.store.ListDailySleep(ctx, "", "")
	acts, _ := s.store.ListActivities(ctx, "", "", "")

	load := analytics.BuildLoadSummary(sums, acts, "all")
	auto := analytics.BuildAutonomicSeries(sums, hrvs, load.ByDate)
	slp := analytics.BuildSleepSummary(sleeps)
	return buildCorrDrillFromData(driverKey, outcomeKey, lag, auto, slp, load, acts)
}

func (s *Server) handleCorrelations(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	outcomeKey := r.URL.Query().Get("outcome")
	outDef, ok := analytics.FindMetric(analytics.Outcomes, outcomeKey)
	if !ok {
		outDef = analytics.Outcomes[0]
	}
	driverKey := r.URL.Query().Get("driver")
	if driverKey == "" {
		driverKey = "trimp"
	}
	lag := 1
	if rawLag := r.URL.Query().Get("lag"); rawLag != "" {
		if parsed, err := strconv.Atoi(rawLag); err == nil && parsed >= 0 && parsed <= 2 {
			lag = parsed
		}
	}

	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	hrvs, _ := s.store.ListDailyHRV(ctx, "", "")
	sleeps, _ := s.store.ListDailySleep(ctx, "", "")
	acts, _ := s.store.ListActivities(ctx, "", "", "")
	bio, _ := s.store.GetBiometrics(ctx)

	load := analytics.BuildLoadSummary(sums, acts, "all")
	auto := analytics.BuildAutonomicSeries(sums, hrvs, load.ByDate)
	slp := analytics.BuildSleepSummary(sleeps)
	insights := analytics.BuildInsights(auto, slp, load, analytics.OvernightSummary{}, acts, bio)

	topDrivers := insights.TopDrivers
	if len(topDrivers) > 4 {
		topDrivers = topDrivers[:4]
	}
	chronicCount := 0
	for _, pt := range insights.ChronicLags {
		if pt.N >= 14 {
			chronicCount++
		}
	}

	type corrView struct {
		baseLayout
		Outcome          string
		OutcomeLabel     string
		Outcomes         []analytics.MetricDef
		Drill            corrDrillView
		TopDrivers       []analytics.InsightCard
		ChronicLagsCount int
	}
	s.renderPage(w, "correlations.html", corrView{
		baseLayout:       s.baseData(r, "Correlations", "correlations"),
		Outcome:          outDef.Key,
		OutcomeLabel:     outDef.Label,
		Outcomes:         analytics.Outcomes,
		Drill:            buildCorrDrillFromData(driverKey, outDef.Key, lag, auto, slp, load, acts),
		TopDrivers:       topDrivers,
		ChronicLagsCount: chronicCount,
	})
}

func (s *Server) handleCorrelationsDrilldown(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	lag, _ := strconv.Atoi(q.Get("lag"))
	drill := s.buildCorrDrill(r, q.Get("driver"), q.Get("outcome"), lag)
	s.renderPartial(w, "corr_drilldown_fragment", drill)
}

func (s *Server) handleActivities(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sport := r.URL.Query().Get("sport")
	if sport == "" {
		sport = "all"
	}
	acts, _ := s.store.ListActivities(ctx, "", "", "")
	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	hrvs, _ := s.store.ListDailyHRV(ctx, "", "")
	bio, _ := s.store.GetBiometrics(ctx)

	load := analytics.BuildLoadSummary(sums, acts, "all")
	auto := analytics.BuildAutonomicSeries(sums, hrvs, load.ByDate)
	insights := analytics.BuildInsights(auto, analytics.SleepSummary{}, load, analytics.OvernightSummary{}, acts, bio)

	type actRow struct {
		db.Activity
		Category    string
		DurationFmt string
		DistElevFmt string
		HRFmt       string
		TRIMPFmt    string
	}
	var rows []actRow
	for _, a := range acts {
		if !analytics.MatchesSportFilter(a.ActivityType, sport) {
			continue
		}
		distElev := "—"
		switch {
		case a.DistanceM > 0 && a.ElevationGainM > 0:
			distElev = fmt.Sprintf("%.1f km · +%.0fm", a.DistanceM/1000.0, a.ElevationGainM)
		case a.DistanceM > 0:
			distElev = fmt.Sprintf("%.1f km", a.DistanceM/1000.0)
		case a.ElevationGainM > 0:
			distElev = fmt.Sprintf("+%.0fm", a.ElevationGainM)
		}
		hrFmt := "—"
		if a.AvgHR > 0 && a.MaxHR > 0 {
			hrFmt = fmt.Sprintf("%.0f / %.0f", a.AvgHR, a.MaxHR)
		} else if a.AvgHR > 0 {
			hrFmt = fmt.Sprintf("%.0f avg", a.AvgHR)
		}
		trimpFmt := "—"
		if a.TRIMPLoad > 0 {
			trimpFmt = fmt.Sprintf("%.0f", a.TRIMPLoad)
		}
		rows = append(rows, actRow{
			Activity:    a,
			Category:    analytics.SportCategory(a.ActivityType),
			DurationFmt: formatDur(a.DurationSec),
			DistElevFmt: distElev,
			HRFmt:       hrFmt,
			TRIMPFmt:    trimpFmt,
		})
	}

	type actsView struct {
		baseLayout
		Sport         string
		SportOptions  []keyLabel
		Activities    []actRow
		SportRecovery []analytics.SportRecoveryStat
	}
	s.renderPage(w, "activities.html", actsView{
		baseLayout:    s.baseData(r, "Activities", "activities"),
		Sport:         sport,
		SportOptions:  sportOptions,
		Activities:    rows,
		SportRecovery: insights.SportRecovery,
	})
}

func (s *Server) handleActivityDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	act, err := s.store.GetActivity(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	st, streamErr := s.store.GetActivityStream(ctx, id)
	hasStream := streamErr == nil

	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	hrvs, _ := s.store.ListDailyHRV(ctx, "", "")
	acts, _ := s.store.ListActivities(ctx, "", "", "")
	load := analytics.BuildLoadSummary(sums, acts, "all")
	auto := analytics.BuildAutonomicSeries(sums, hrvs, load.ByDate)
	impact := analytics.BuildActivityImpact(act, auto)

	type lapRow struct {
		LapIndex    int
		DurationFmt string
		DistanceFmt string
		AvgHR       int
		MaxHR       int
		ElevFmt     string
	}
	var lapRows []lapRow
	if hasStream && st.LapsJSON != "" {
		var rawLaps []sync.LapSummary
		if json.Unmarshal([]byte(st.LapsJSON), &rawLaps) == nil {
			for _, l := range rawLaps {
				lapRows = append(lapRows, lapRow{
					LapIndex:    l.LapIndex,
					DurationFmt: formatDur(l.DurationSec),
					DistanceFmt: fmt.Sprintf("%.2f km", l.DistanceM/1000.0),
					AvgHR:       l.AvgHR,
					MaxHR:       l.MaxHR,
					ElevFmt:     fmt.Sprintf("+%.0fm", l.ElevGainM),
				})
			}
		}
	}

	type zoneRow struct {
		Name       string
		Minutes    string
		Share      string
		Pct        float64
		ColorClass string
	}
	totZ := act.HRZ1Sec + act.HRZ2Sec + act.HRZ3Sec + act.HRZ4Sec + act.HRZ5Sec
	makeZone := func(name, colorClass string, sec float64) zoneRow {
		share := "0%"
		pct := 0.0
		if totZ > 0 {
			pct = math.Round((sec/totZ)*1000) / 10
			if pct > 100 {
				pct = 100
			}
			share = fmt.Sprintf("%.0f%%", (sec/totZ)*100)
		}
		return zoneRow{
			Name:       name,
			Minutes:    fmt.Sprintf("%.1f m", sec/60.0),
			Share:      share,
			Pct:        pct,
			ColorClass: colorClass,
		}
	}

	hrRec := "—"
	if hasStream && st.HRRecovery1m > 0 {
		hrRec = fmt.Sprintf("-%.0f bpm", st.HRRecovery1m)
	}

	type detailView struct {
		baseLayout
		Activity    db.Activity
		Category    string
		Impact      analytics.ActivityRecoveryImpact
		HasStream   bool
		MapStyleURL string
		Notice      string
		DurationFmt string
		TRIMPFmt    string
		AvgHRFmt    string
		MaxHRFmt    string
		HRRecFmt    string
		DistFmt     string
		ElevFmt     string
		CaloriesFmt string
		Zones       []zoneRow
		Laps        []lapRow
	}

	s.renderPage(w, "activity_detail.html", detailView{
		baseLayout:  s.baseData(r, act.ActivityName, "activities"),
		Activity:    act,
		Category:    analytics.SportCategory(act.ActivityType),
		Impact:      impact,
		HasStream:   hasStream,
		MapStyleURL: s.cfg.MapStyleURL,
		Notice:      r.URL.Query().Get("err"),
		DurationFmt: formatDur(act.DurationSec),
		TRIMPFmt:    fmt.Sprintf("%.0f", act.TRIMPLoad),
		AvgHRFmt:    fmt.Sprintf("%.0f bpm", act.AvgHR),
		MaxHRFmt:    fmt.Sprintf("%.0f", act.MaxHR),
		HRRecFmt:    hrRec,
		DistFmt:     fmt.Sprintf("%.2f km", act.DistanceM/1000.0),
		ElevFmt:     fmt.Sprintf("+%.0f m", act.ElevationGainM),
		CaloriesFmt: fmt.Sprintf("%.0f", act.Calories),
		Zones: []zoneRow{
			makeZone("Zone 1 · Recovery", "z1", act.HRZ1Sec),
			makeZone("Zone 2 · Aerobic", "z2", act.HRZ2Sec),
			makeZone("Zone 3 · Tempo", "z3", act.HRZ3Sec),
			makeZone("Zone 4 · Threshold", "z4", act.HRZ4Sec),
			makeZone("Zone 5 · Peak", "z5", act.HRZ5Sec),
		},
		Laps: lapRows,
	})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	auth, _ := s.store.GetAuthState(ctx)
	cov, _ := s.store.GetCoverageStats(ctx)
	bio, _ := s.store.GetBiometrics(ctx)
	cursors, _ := s.store.ListSyncCursors(ctx)
	acts, _ := s.store.ListActivities(ctx, "", "", "")

	observedMaxHR := 0
	for _, a := range acts {
		if a.MaxHR > 0 && a.MaxHR <= 230 {
			if m := int(math.Round(a.MaxHR)); m > observedMaxHR {
				observedMaxHR = m
			}
		}
	}
	maxHRCaution := observedMaxHR > 0 && bio.MaxHR > 0 && observedMaxHR > bio.MaxHR+2

	var cursorErrors []string
	for _, c := range cursors {
		if c.LastError != "" {
			cursorErrors = append(cursorErrors, fmt.Sprintf("%s: %s", c.Endpoint, c.LastError))
		}
	}

	expText := "None cached"
	if auth.DemoMode {
		expText = "Demo mode"
	} else if auth.AccessTokenExp > 0 {
		rem := time.Until(time.Unix(auth.AccessTokenExp, 0)).Round(time.Minute)
		if rem > 0 {
			expText = fmt.Sprintf("Valid (%s remaining)", rem)
		} else {
			expText = "Expired (auto-refreshes on next sync)"
		}
	}

	type settingsView struct {
		baseLayout
		Region          string
		TokenExpiryText string
		Coverage        db.CoverageStats
		Biometrics      db.UserBiometrics
		ObservedMaxHR   int
		MaxHRCaution    bool
		SyncProgress    syncStatusView
		CursorErrors    []string
	}

	s.renderPage(w, "settings.html", settingsView{
		baseLayout:      s.baseData(r, "Settings", "settings"),
		Region:          auth.Region,
		TokenExpiryText: expText,
		Coverage:        cov,
		Biometrics:      bio,
		ObservedMaxHR:   observedMaxHR,
		MaxHRCaution:    maxHRCaution,
		SyncProgress:    toSyncStatusView(s.syncer.Progress()),
		CursorErrors:    cursorErrors,
	})
}

func formatDur(sec float64) string {
	d := time.Duration(math.Round(sec)) * time.Second
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	if h > 0 {
		return fmt.Sprintf("%dh %02dm", h, m)
	}
	return fmt.Sprintf("%dm", m)
}
