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
	{Key: "strength", Label: "Strength"},
	{Key: "hiking", Label: "Hiking"},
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

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rangeKey, rangeLabel, fromDate := s.resolveRange(w, r)

	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	hrvs, _ := s.store.ListDailyHRV(ctx, "", "")
	sleeps, _ := s.store.ListDailySleep(ctx, "", "")
	acts, _ := s.store.ListActivities(ctx, "", "", "")
	missingAvgHR, _ := s.store.ListDatesMissingAvgHR(ctx, fromDate, "")
	vo2max, fitAge, avgSpO2 := s.store.GetLatestVitals(ctx)

	load := analytics.BuildLoadSummary(sums, acts, "all")
	auto := analytics.BuildAutonomicSeries(sums, hrvs, load.ByDate)
	slp := analytics.BuildSleepSummary(sleeps)

	type overviewData struct {
		baseLayout
		Range             string
		RangeLabel        string
		RangeOptions      []keyLabel
		HasData           bool
		HasVitals         bool
		VO2MaxFmt         string
		FitnessAgeFmt     string
		SpO2Fmt           string
		MissingAvgHRCount int
		RangeDays         int
		LatestHRV         string
		HRVBase           string
		HRV7d             string
		HRVBadgeClass     string
		HRVBadgeText      string
		LatestRHR         string
		RHRBase           string
		RHR7d             string
		RHRBadgeClass     string
		RHRBadgeText      string
		BedSDMin          string
		MedianSleepH      string
		SocialJetlag      string
		SleepBadgeClass   string
		SleepBadgeText    string
		Load7d            string
		ActiveDays7d      int
		Strength7d        int
		LoadBadgeClass    string
		LoadBadgeText     string
		Flags             []analytics.SignalFlag
	}

	rangeDays, _ := strconv.Atoi(rangeKey)
	if rangeDays <= 0 {
		rangeDays = 365
	}

	vo2Str, faStr, spo2Str := "—", "—", "—"
	if vo2max > 0 {
		vo2Str = fmt.Sprintf("%.1f", vo2max)
	}
	if fitAge > 0 {
		faStr = fmt.Sprintf("%.1f yrs", fitAge)
	}
	if avgSpO2 > 0 {
		spo2Str = fmt.Sprintf("%.1f%%", avgSpO2)
	}

	data := overviewData{
		baseLayout:        s.baseData(r, "Overview", "overview"),
		Range:             rangeKey,
		RangeLabel:        rangeLabel,
		RangeOptions:      rangeOptions,
		HasData:           len(auto.Days) > 0,
		HasVitals:         vo2max > 0 || fitAge > 0 || avgSpO2 > 0,
		VO2MaxFmt:         vo2Str,
		FitnessAgeFmt:     faStr,
		SpO2Fmt:           spo2Str,
		MissingAvgHRCount: len(missingAvgHR),
		RangeDays:         rangeDays,
		Flags:             auto.Flags,
	}

	if data.HasData {
		l := auto.Latest
		if l.HasHRV {
			data.LatestHRV = fmt.Sprintf("%.0f", l.HRV)
		} else {
			data.LatestHRV = "—"
		}
		if l.HasHRVBase {
			data.HRVBase = fmt.Sprintf("%.1f±%.1f ms", l.HRVBaseMean, l.HRVBaseSD)
			data.HRVBadgeText = fmt.Sprintf("Z %+.2f SD", l.HRVZ)
			switch {
			case l.HRVZ <= -1.0:
				data.HRVBadgeClass = "badge-alert"
			case l.HRVZ < -0.5:
				data.HRVBadgeClass = "badge-warn"
			default:
				data.HRVBadgeClass = "badge-good"
			}
		} else {
			data.HRVBase = "need 14d+"
			data.HRVBadgeClass = "badge-muted"
			data.HRVBadgeText = "BASELINE"
		}
		data.HRV7d = fmt.Sprintf("%.1f ms", l.HRV7d)

		if l.HasRHR {
			data.LatestRHR = fmt.Sprintf("%.0f", l.RHR)
		} else {
			data.LatestRHR = "—"
		}
		if l.HasRHRBase {
			data.RHRBase = fmt.Sprintf("%.1f±%.1f bpm", l.RHRBaseMean, l.RHRBaseSD)
			data.RHRBadgeText = fmt.Sprintf("%+.1f bpm", l.RHRDelta)
			switch {
			case l.RHRZ >= 1.0:
				data.RHRBadgeClass = "badge-alert"
			case l.RHRZ >= 0.5:
				data.RHRBadgeClass = "badge-warn"
			default:
				data.RHRBadgeClass = "badge-good"
			}
		} else {
			data.RHRBase = "need 14d+"
			data.RHRBadgeClass = "badge-muted"
			data.RHRBadgeText = "BASELINE"
		}
		data.RHR7d = fmt.Sprintf("%.1f bpm", l.RHR7d)

		data.BedSDMin = fmt.Sprintf("%.0f", slp.BedtimeSDMin30d)
		data.MedianSleepH = fmt.Sprintf("%.1f", slp.MedianHours)
		data.SocialJetlag = fmt.Sprintf("%+.0fm", slp.SocialJetlagMin)
		switch {
		case slp.BedtimeSDMin30d > 45:
			data.SleepBadgeClass = "badge-alert"
			data.SleepBadgeText = "IRREGULAR"
		case slp.BedtimeSDMin30d > 25:
			data.SleepBadgeClass = "badge-warn"
			data.SleepBadgeText = "MODERATE"
		default:
			data.SleepBadgeClass = "badge-good"
			data.SleepBadgeText = "CONSISTENT"
		}

		data.Load7d = fmt.Sprintf("%.0f", load.Current7d)
		data.ActiveDays7d = load.ActiveDays7d
		data.Strength7d = load.Strength7d
		if load.CurrentACWR > 0 {
			data.LoadBadgeText = fmt.Sprintf("ACWR %.2f", load.CurrentACWR)
			switch {
			case load.CurrentACWR > 1.4:
				data.LoadBadgeClass = "badge-alert"
			case load.CurrentACWR > 1.2 || load.CurrentACWR < 0.7:
				data.LoadBadgeClass = "badge-warn"
			default:
				data.LoadBadgeClass = "badge-good"
			}
		} else {
			data.LoadBadgeClass = "badge-muted"
			data.LoadBadgeText = "BUILDING"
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
	slp := analytics.BuildSleepSummary(sleeps)

	hrvByDate := make(map[string]float64, len(hrvs))
	for _, h := range hrvs {
		hrvByDate[h.CalendarDate] = h.LastNightAvg
	}
	rhrByDate := make(map[string]int, len(sums))
	for _, sm := range sums {
		rhrByDate[sm.CalendarDate] = sm.RestingHR
	}

	type nightRow struct {
		Date        string
		DurationFmt string
		AwakeFmt    string
		StressFmt   string
		RestText    string
		RestBadge   string
		HRVFmt      string
		RHRFmt      string
		HasRaw      bool
	}
	var recent []nightRow
	for i := len(sleeps) - 1; i >= 0 && len(recent) < 45; i-- {
		row := sleeps[i]
		meta := parseSleepRawMeta(row.RawJSON)
		awakeStr := fmt.Sprintf("%dm", row.AwakeSeconds/60)
		if meta.AwakeCount > 0 {
			awakeStr = fmt.Sprintf("%dm (%dx)", row.AwakeSeconds/60, meta.AwakeCount)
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
		recent = append(recent, nightRow{
			Date:        row.CalendarDate,
			DurationFmt: formatDur(float64(row.SleepSeconds)),
			AwakeFmt:    awakeStr,
			StressFmt:   stressStr,
			RestText:    restText,
			RestBadge:   restBadge,
			HRVFmt:      hrvStr,
			RHRFmt:      rhrStr,
			HasRaw:      rawSet[row.CalendarDate],
		})
	}

	type sleepView struct {
		baseLayout
		Range         string
		RangeOptions  []keyLabel
		BedSD         string
		WakeSD        string
		MedianBed     string
		MedianWake    string
		SocialJetlag  string
		MedianHours   string
		AvgEfficiency string
		RecentNights  []nightRow
	}

	s.renderPage(w, "sleep.html", sleepView{
		baseLayout:    s.baseData(r, "Sleep", "sleep"),
		Range:         rangeKey,
		RangeOptions:  rangeOptions,
		BedSD:         fmt.Sprintf("%.0f", slp.BedtimeSDMin30d),
		WakeSD:        fmt.Sprintf("%.0f", slp.WakeSDMin30d),
		MedianBed:     analytics.FormatOffset1800(slp.MedianBedtimeMin),
		MedianWake:    analytics.FormatOffset1800(slp.MedianWakeMin),
		SocialJetlag:  fmt.Sprintf("%+.0f", slp.SocialJetlagMin),
		MedianHours:   fmt.Sprintf("%.2f", slp.MedianHours),
		AvgEfficiency: fmt.Sprintf("%.1f", slp.AvgEfficiencyPct),
		RecentNights:  recent,
	})
}

func restlessnessBadge(qual string) (text, badge string) {
	switch qual {
	case "POOR":
		return "POOR", "badge-alert"
	case "FAIR":
		return "FAIR", "badge-warn"
	case "GOOD", "EXCELLENT":
		return qual, "badge-good"
	default:
		return "—", "badge-muted"
	}
}

func (s *Server) handleSleepNight(w http.ResponseWriter, r *http.Request) {
	dateStr := r.PathValue("date")
	nd, err := s.loadNightData(r.Context(), dateStr)
	if err != nil {
		http.NotFound(w, r)
		return
	}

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

	type nightView struct {
		baseLayout
		Date           string
		PrevDate       string
		NextDate       string
		HasRaw         bool
		Notice         string
		SleepWindowFmt string
		DurationFmt    string
		AwakeMinFmt    string
		AwakeCount     int
		EfficiencyFmt  string
		RestBadgeText  string
		RestBadgeClass string
		HRMinFmt       string
		HRMedFmt       string
		HRMaxFmt       string
		HRVMedFmt      string
		HRV1Fmt        string
		HRV2Fmt        string
		SleepStressFmt string
		RespFmt        string
	}

	s.renderPage(w, "sleep_night.html", nightView{
		baseLayout:     s.baseData(r, "Night "+dateStr, "sleep"),
		Date:           nd.Date,
		PrevDate:       nd.PrevDate,
		NextDate:       nd.NextDate,
		HasRaw:         nd.HasRaw,
		Notice:         r.URL.Query().Get("err"),
		SleepWindowFmt: winFmt,
		DurationFmt:    formatDur(float64(nd.Summary.SleepSeconds)),
		AwakeMinFmt:    fmt.Sprintf("%dm", nd.Summary.AwakeSeconds/60),
		AwakeCount:     nd.Meta.AwakeCount,
		EfficiencyFmt:  eff,
		RestBadgeText:  restText,
		RestBadgeClass: restBadge,
		HRMinFmt:       hrMin,
		HRMedFmt:       hrMed,
		HRMaxFmt:       hrMax,
		HRVMedFmt:      hrvMed,
		HRV1Fmt:        hrv1,
		HRV2Fmt:        hrv2,
		SleepStressFmt: slpStress,
		RespFmt:        respFmt,
	})
}

type corrDrillView struct {
	DriverKey    string
	DriverLabel  string
	OutcomeKey   string
	OutcomeLabel string
	Lag          int
	N            int
	Spearman     string
	PValue       string
	Strong       bool
	MutedReason  string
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
		reason = fmt.Sprintf("Muted: insufficient paired observations (n=%d < 14).", chosen.N)
	} else if !chosen.Strong {
		reason = fmt.Sprintf("Muted: weak or statistically non-significant signal (|rho|=%.2f, p=%.3f).", math.Abs(chosen.SpearmanR), chosen.PValue)
	}

	return corrDrillView{
		DriverKey:    chosen.Driver.Key,
		DriverLabel:  chosen.Driver.Label,
		OutcomeKey:   chosen.Outcome.Key,
		OutcomeLabel: chosen.Outcome.Label,
		Lag:          chosen.LagDays,
		N:            chosen.N,
		Spearman:     fmt.Sprintf("%+.2f", chosen.SpearmanR),
		PValue:       fmt.Sprintf("%.3f", chosen.PValue),
		Strong:       chosen.Strong,
		MutedReason:  reason,
	}
}

func (s *Server) handleCorrelations(w http.ResponseWriter, r *http.Request) {
	outcomeKey := r.URL.Query().Get("outcome")
	outDef, ok := analytics.FindMetric(analytics.Outcomes, outcomeKey)
	if !ok {
		outDef = analytics.Outcomes[0]
	}
	type corrView struct {
		baseLayout
		Outcome      string
		OutcomeLabel string
		Outcomes     []analytics.MetricDef
		Drill        corrDrillView
	}
	s.renderPage(w, "correlations.html", corrView{
		baseLayout:   s.baseData(r, "Correlations", "correlations"),
		Outcome:      outDef.Key,
		OutcomeLabel: outDef.Label,
		Outcomes:     analytics.Outcomes,
		Drill:        s.buildCorrDrill(r, "trimp", outDef.Key, 1),
	})
}

func (s *Server) handleCorrelationsDrilldown(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	lag, _ := strconv.Atoi(q.Get("lag"))
	drill := s.buildCorrDrill(r, q.Get("driver"), q.Get("outcome"), lag)
	s.renderPartial(w, "corr_drilldown_fragment", drill)
}

func (s *Server) handleActivities(w http.ResponseWriter, r *http.Request) {
	sport := r.URL.Query().Get("sport")
	if sport == "" {
		sport = "all"
	}
	acts, _ := s.store.ListActivities(r.Context(), "", "", "")

	type actRow struct {
		db.Activity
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
		if a.DistanceM > 0 || a.ElevationGainM > 0 {
			distElev = fmt.Sprintf("%.1f km / +%.0fm", a.DistanceM/1000.0, a.ElevationGainM)
		}
		hrFmt := "—"
		if a.AvgHR > 0 {
			hrFmt = fmt.Sprintf("%.0f / %.0f", a.AvgHR, a.MaxHR)
		}
		rows = append(rows, actRow{
			Activity:    a,
			DurationFmt: formatDur(a.DurationSec),
			DistElevFmt: distElev,
			HRFmt:       hrFmt,
			TRIMPFmt:    fmt.Sprintf("%.0f", a.TRIMPLoad),
		})
	}

	type actsView struct {
		baseLayout
		Sport        string
		SportOptions []keyLabel
		Activities   []actRow
	}
	s.renderPage(w, "activities.html", actsView{
		baseLayout:   s.baseData(r, "Activities", "activities"),
		Sport:        sport,
		SportOptions: sportOptions,
		Activities:   rows,
	})
}

func (s *Server) handleActivityDetail(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	act, err := s.store.GetActivity(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	st, streamErr := s.store.GetActivityStream(r.Context(), id)
	hasStream := streamErr == nil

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
		Name    string
		Minutes string
		Share   string
	}
	totZ := act.HRZ1Sec + act.HRZ2Sec + act.HRZ3Sec + act.HRZ4Sec + act.HRZ5Sec
	makeZone := func(name string, sec float64) zoneRow {
		share := "0%"
		if totZ > 0 {
			share = fmt.Sprintf("%.0f%%", (sec/totZ)*100)
		}
		return zoneRow{Name: name, Minutes: fmt.Sprintf("%.1f m", sec/60.0), Share: share}
	}

	hrRec := "—"
	if hasStream && st.HRRecovery1m > 0 {
		hrRec = fmt.Sprintf("-%.0f bpm", st.HRRecovery1m)
	}

	type detailView struct {
		baseLayout
		Activity    db.Activity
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
			makeZone("Z1 Recovery", act.HRZ1Sec),
			makeZone("Z2 Aerobic", act.HRZ2Sec),
			makeZone("Z3 Tempo", act.HRZ3Sec),
			makeZone("Z4 Threshold", act.HRZ4Sec),
			makeZone("Z5 Peak", act.HRZ5Sec),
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
		SyncProgress    syncStatusView
		CursorErrors    []string
	}

	s.renderPage(w, "settings.html", settingsView{
		baseLayout:      s.baseData(r, "Settings", "settings"),
		Region:          auth.Region,
		TokenExpiryText: expText,
		Coverage:        cov,
		Biometrics:      bio,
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
