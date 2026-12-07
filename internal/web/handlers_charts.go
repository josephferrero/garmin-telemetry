package web

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"

	"github.com/josephferrero/garmin-telemetry/internal/analytics"
	"github.com/josephferrero/garmin-telemetry/internal/sync"
)

func filterAutonomicDays(days []analytics.AutonomicDay, fromDate string) []analytics.AutonomicDay {
	if fromDate == "" {
		return days
	}
	var out []analytics.AutonomicDay
	for _, d := range days {
		if d.Date >= fromDate {
			out = append(out, d)
		}
	}
	return out
}

func (s *Server) handleChartAutonomic(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_, _, fromDate := s.resolveRange(nil, r)

	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	hrvs, _ := s.store.ListDailyHRV(ctx, "", "")
	acts, _ := s.store.ListActivities(ctx, "", "", "")

	load := analytics.BuildLoadSummary(sums, acts, "all")
	auto := analytics.BuildAutonomicSeries(sums, hrvs, load.ByDate)
	days := filterAutonomicDays(auto.Days, fromDate)

	dates := make([]string, len(days))
	hrvVals := make([]any, len(days))
	hrv7d := make([]any, len(days))
	hrvLow := make([]any, len(days))
	hrvBand := make([]any, len(days))
	rhrVals := make([]any, len(days))
	rhr7d := make([]any, len(days))
	rhrLow := make([]any, len(days))
	rhrBand := make([]any, len(days))
	trimpVals := make([]float64, len(days))
	stressVals := make([]int, len(days))

	var hrvBaseSum, rhrBaseSum float64
	var hrvBaseN, rhrBaseN int
	for i, d := range days {
		dates[i] = d.Date
		if d.HasHRV {
			hrvVals[i] = round1(d.HRV)
		}
		if d.HRV7d > 0 {
			hrv7d[i] = round1(d.HRV7d)
		}
		if d.HasHRVBase {
			lo := round1(d.HRVBaseMean - d.HRVBaseSD)
			hrvLow[i] = lo
			hrvBand[i] = round1(2 * d.HRVBaseSD)
			hrvBaseSum += d.HRVBaseMean
			hrvBaseN++
		}
		if d.HasRHR {
			rhrVals[i] = round1(d.RHR)
		}
		if d.RHR7d > 0 {
			rhr7d[i] = round1(d.RHR7d)
		}
		if d.HasRHRBase {
			lo := round1(d.RHRBaseMean - d.RHRBaseSD)
			rhrLow[i] = lo
			rhrBand[i] = round1(2 * d.RHRBaseSD)
			rhrBaseSum += d.RHRBaseMean
			rhrBaseN++
		}
		trimpVals[i] = round1(d.TRIMP)
		stressVals[i] = d.AvgStress
	}

	hrv7dSeries := map[string]any{"name": "HRV 7d", "type": "line", "xAxisIndex": 0, "yAxisIndex": 0, "data": hrv7d, "smooth": true, "symbol": "none", "lineStyle": map[string]any{"width": 2.2, "color": "#34d399"}}
	if hrvBaseN > 0 {
		hrv7dSeries["markLine"] = map[string]any{
			"silent":    true,
			"symbol":    "none",
			"lineStyle": map[string]any{"type": "dashed", "color": "rgba(52,211,153,0.5)", "width": 1},
			"label":     map[string]any{"formatter": "60d mean", "position": "insideEndTop", "color": "#94a3b8", "fontSize": 10},
			"data":      []map[string]any{{"yAxis": round1(hrvBaseSum / float64(hrvBaseN))}},
		}
	}

	rhr7dSeries := map[string]any{"name": "RHR 7d", "type": "line", "xAxisIndex": 1, "yAxisIndex": 1, "data": rhr7d, "smooth": true, "symbol": "none", "lineStyle": map[string]any{"width": 2.2, "color": "#fb7185"}}
	if rhrBaseN > 0 {
		rhr7dSeries["markLine"] = map[string]any{
			"silent":    true,
			"symbol":    "none",
			"lineStyle": map[string]any{"type": "dashed", "color": "rgba(251,113,133,0.5)", "width": 1},
			"label":     map[string]any{"formatter": "60d mean", "position": "insideEndTop", "color": "#94a3b8", "fontSize": 10},
			"data":      []map[string]any{{"yAxis": round1(rhrBaseSum / float64(rhrBaseN))}},
		}
	}

	opt := map[string]any{
		"_chartType":  "autonomic",
		"tooltip":     map[string]any{"trigger": "axis", "axisPointer": map[string]any{"type": "cross"}},
		"axisPointer": map[string]any{"link": []map[string]any{{"xAxisIndex": "all"}}},
		"dataZoom": []map[string]any{
			{"type": "inside", "xAxisIndex": []int{0, 1, 2}},
			{"type": "slider", "xAxisIndex": []int{0, 1, 2}, "height": 18, "bottom": 6},
		},
		"grid": []map[string]any{
			{"left": 48, "right": 20, "top": 24, "height": "26%"},
			{"left": 48, "right": 20, "top": "39%", "height": "24%"},
			{"left": 48, "right": 20, "top": "70%", "height": "19%"},
		},
		"xAxis": []map[string]any{
			{"type": "category", "gridIndex": 0, "data": dates, "axisLabel": map[string]any{"show": false}},
			{"type": "category", "gridIndex": 1, "data": dates, "axisLabel": map[string]any{"show": false}},
			{"type": "category", "gridIndex": 2, "data": dates},
		},
		"yAxis": []map[string]any{
			{"type": "value", "gridIndex": 0, "name": "HRV ms", "scale": true, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
			{"type": "value", "gridIndex": 1, "name": "RHR bpm", "scale": true, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
			{"type": "value", "gridIndex": 2, "name": "TRIMP", "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
		},
		"series": []map[string]any{
			{"name": "HRV -1SD", "type": "line", "xAxisIndex": 0, "yAxisIndex": 0, "data": hrvLow, "stack": "hrvBand", "lineStyle": map[string]any{"opacity": 0}, "symbol": "none", "silent": true, "tooltip": map[string]any{"show": false}},
			{"name": "HRV ±1SD", "type": "line", "xAxisIndex": 0, "yAxisIndex": 0, "data": hrvBand, "stack": "hrvBand", "lineStyle": map[string]any{"opacity": 0}, "areaStyle": map[string]any{"color": "rgba(52,211,153,0.14)"}, "symbol": "none", "silent": true},
			{"name": "HRV (ms)", "type": "scatter", "xAxisIndex": 0, "yAxisIndex": 0, "data": hrvVals, "symbolSize": 5, "itemStyle": map[string]any{"color": "rgba(52,211,153,0.65)"}},
			hrv7dSeries,

			{"name": "RHR -1SD", "type": "line", "xAxisIndex": 1, "yAxisIndex": 1, "data": rhrLow, "stack": "rhrBand", "lineStyle": map[string]any{"opacity": 0}, "symbol": "none", "silent": true, "tooltip": map[string]any{"show": false}},
			{"name": "RHR ±1SD", "type": "line", "xAxisIndex": 1, "yAxisIndex": 1, "data": rhrBand, "stack": "rhrBand", "lineStyle": map[string]any{"opacity": 0}, "areaStyle": map[string]any{"color": "rgba(251,113,133,0.12)"}, "symbol": "none", "silent": true},
			{"name": "RHR (bpm)", "type": "scatter", "xAxisIndex": 1, "yAxisIndex": 1, "data": rhrVals, "symbolSize": 5, "itemStyle": map[string]any{"color": "rgba(251,113,133,0.65)"}},
			rhr7dSeries,

			{"name": "TRIMP", "type": "bar", "xAxisIndex": 2, "yAxisIndex": 2, "data": trimpVals, "itemStyle": map[string]any{"color": "#38bdf8", "borderRadius": []int{4, 4, 0, 0}}},
			{"name": "Stress", "type": "line", "xAxisIndex": 2, "yAxisIndex": 2, "data": stressVals, "smooth": true, "symbol": "none", "lineStyle": map[string]any{"width": 1.5, "color": "#fbbf24"}},
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func (s *Server) handleChartHeartRate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_, _, fromDate := s.resolveRange(nil, r)

	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	hrvs, _ := s.store.ListDailyHRV(ctx, "", "")
	acts, _ := s.store.ListActivities(ctx, fromDate, "", "")

	load := analytics.BuildLoadSummary(sums, acts, "all")
	auto := analytics.BuildAutonomicSeries(sums, hrvs, load.ByDate)
	days := filterAutonomicDays(auto.Days, fromDate)

	// Duration-weighted average workout HR per calendar day.
	type hrAcc struct{ sum, dur float64 }
	actByDate := make(map[string]hrAcc)
	for _, a := range acts {
		if a.AvgHR > 0 && a.DurationSec > 0 {
			cur := actByDate[a.CalendarDate]
			cur.sum += a.AvgHR * a.DurationSec
			cur.dur += a.DurationSec
			actByDate[a.CalendarDate] = cur
		}
	}

	dates := make([]string, len(days))
	minHR := make([]any, len(days))
	hrBand := make([]any, len(days))
	avgHR := make([]any, len(days))
	avgHR7d := make([]any, len(days))
	rhr := make([]any, len(days))
	actHR := make([]any, len(days))

	for i, d := range days {
		dates[i] = d.Date
		if d.MinHR > 0 && d.MaxHR > d.MinHR {
			minHR[i] = d.MinHR
			hrBand[i] = d.MaxHR - d.MinHR
		}
		if d.HasAvgHR {
			avgHR[i] = round1(d.AvgHR)
		}
		if d.AvgHR7d > 0 {
			avgHR7d[i] = round1(d.AvgHR7d)
		}
		if d.HasRHR {
			rhr[i] = round1(d.RHR)
		}
		if acc, ok := actByDate[d.Date]; ok && acc.dur > 0 {
			actHR[i] = round1(acc.sum / acc.dur)
		}
	}

	opt := map[string]any{
		"_chartType": "heart-rate",
		"tooltip":    map[string]any{"trigger": "axis", "axisPointer": map[string]any{"type": "cross"}},
		"legend":     map[string]any{"top": 0, "textStyle": map[string]any{"color": "#8b98a8"}},
		"dataZoom": []map[string]any{
			{"type": "inside"},
			{"type": "slider", "height": 18, "bottom": 6},
		},
		"grid":  map[string]any{"left": 48, "right": 20, "top": 34, "bottom": 48},
		"xAxis": map[string]any{"type": "category", "data": dates},
		"yAxis": map[string]any{"type": "value", "name": "bpm", "scale": true, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
		"series": []map[string]any{
			{"name": "Min HR", "type": "line", "data": minHR, "stack": "hrBand", "lineStyle": map[string]any{"opacity": 0}, "symbol": "none", "silent": true, "tooltip": map[string]any{"show": false}},
			{"name": "Daily Min–Max", "type": "line", "data": hrBand, "stack": "hrBand", "lineStyle": map[string]any{"opacity": 0}, "areaStyle": map[string]any{"color": "rgba(56,189,248,0.10)"}, "symbol": "none", "silent": true},
			{"name": "24h Avg HR", "type": "scatter", "data": avgHR, "symbolSize": 6, "itemStyle": map[string]any{"color": "rgba(56,189,248,0.75)"}},
			{"name": "24h Avg 7d", "type": "line", "data": avgHR7d, "smooth": true, "symbol": "none", "lineStyle": map[string]any{"width": 2.4, "color": "#38bdf8"}},
			{"name": "Resting HR", "type": "line", "data": rhr, "smooth": true, "symbol": "none", "lineStyle": map[string]any{"width": 1.8, "type": "dashed", "color": "#34d399"}},
			{"name": "Activity Avg HR", "type": "scatter", "data": actHR, "symbolSize": 7, "itemStyle": map[string]any{"color": "#fbbf24"}},
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func (s *Server) handleChartQuadrant(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	hrvs, _ := s.store.ListDailyHRV(ctx, "", "")
	auto := analytics.BuildAutonomicSeries(sums, hrvs, map[string]analytics.DailyLoad{})

	start := max(0, len(auto.Days)-30)
	pts := make([][]any, 0)
	traj := make([][]any, 0)
	for i, d := range auto.Days[start:] {
		if !d.HasHRVBase || !d.HasRHRBase || !d.HasHRV || !d.HasRHR {
			continue
		}
		pt := []any{round2(d.RHRZ), round2(d.HRVZ), d.Date, string(d.Quadrant)}
		pts = append(pts, pt)
		if start+i >= len(auto.Days)-7 {
			traj = append(traj, []any{round2(d.RHRZ), round2(d.HRVZ), d.Date, string(d.Quadrant)})
		}
	}

	todayPts := make([][]any, 0, 1)
	if len(pts) > 0 {
		todayPts = append(todayPts, pts[len(pts)-1])
	}

	opt := map[string]any{
		"_chartType": "quadrant",
		"tooltip": map[string]any{
			"trigger": "item",
		},
		"grid":  map[string]any{"left": 44, "right": 20, "top": 24, "bottom": 40},
		"xAxis": map[string]any{"type": "value", "name": "RHR Z-Score", "nameLocation": "middle", "nameGap": 24, "min": -3, "max": 3, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
		"yAxis": map[string]any{"type": "value", "name": "HRV Z-Score", "min": -3, "max": 3, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
		"series": []map[string]any{
			{
				"name":       "Trailing 30d",
				"type":       "scatter",
				"data":       pts,
				"symbolSize": 8,
				"itemStyle":  map[string]any{"color": "#38bdf8", "opacity": 0.75},
				"markLine": map[string]any{
					"silent":    true,
					"symbol":    "none",
					"lineStyle": map[string]any{"type": "dashed", "color": "#8b98a8"},
					"data":      []map[string]any{{"xAxis": 0}, {"yAxis": 0}},
				},
				"markArea": map[string]any{
					"silent": true,
					"data": [][]map[string]any{
						{
							{
								"xAxis": -3, "yAxis": 0,
								"itemStyle": map[string]any{"color": "rgba(52,211,153,0.06)"},
								"label":     map[string]any{"show": true, "position": "insideTopLeft", "color": "rgba(52,211,153,0.8)", "fontSize": 10, "formatter": "Primed"},
							},
							{"xAxis": 0, "yAxis": 3},
						},
						{
							{
								"xAxis": 0, "yAxis": 0,
								"itemStyle": map[string]any{"color": "rgba(56,189,248,0.04)"},
								"label":     map[string]any{"show": true, "position": "insideTopRight", "color": "rgba(56,189,248,0.75)", "fontSize": 10, "formatter": "Aroused"},
							},
							{"xAxis": 3, "yAxis": 3},
						},
						{
							{
								"xAxis": -3, "yAxis": -3,
								"itemStyle": map[string]any{"color": "rgba(251,191,36,0.04)"},
								"label":     map[string]any{"show": true, "position": "insideBottomLeft", "color": "rgba(251,191,36,0.75)", "fontSize": 10, "formatter": "Fatigued"},
							},
							{"xAxis": 0, "yAxis": 0},
						},
						{
							{
								"xAxis": 0, "yAxis": -3,
								"itemStyle": map[string]any{"color": "rgba(251,113,133,0.07)"},
								"label":     map[string]any{"show": true, "position": "insideBottomRight", "color": "rgba(251,113,133,0.8)", "fontSize": 10, "formatter": "Sympathetic"},
							},
							{"xAxis": 3, "yAxis": 0},
						},
					},
				},
			},
			{
				"name":       "Last 7d Path",
				"type":       "line",
				"data":       traj,
				"symbol":     "circle",
				"symbolSize": 6,
				"lineStyle":  map[string]any{"color": "#34d399", "width": 2},
				"itemStyle":  map[string]any{"color": "#34d399"},
			},
			{
				"name":         "Today",
				"type":         "effectScatter",
				"data":         todayPts,
				"symbolSize":   13,
				"rippleEffect": map[string]any{"brushType": "stroke", "scale": 2.4},
				"itemStyle":    map[string]any{"color": "#34d399", "shadowBlur": 12, "shadowColor": "rgba(52,211,153,0.65)", "borderColor": "#ffffff", "borderWidth": 1.5},
				"z":            5,
			},
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func (s *Server) handleChartSleepRibbon(w http.ResponseWriter, r *http.Request) {
	_, _, fromDate := s.resolveRange(nil, r)
	sleeps, _ := s.store.ListDailySleep(r.Context(), fromDate, "")
	slp := analytics.BuildSleepSummary(sleeps)

	dates := make([]string, 0, len(slp.Nights))
	startBase := make([]any, 0, len(slp.Nights))
	durSpan := make([]any, 0, len(slp.Nights))
	midpoints := make([]any, 0, len(slp.Nights))
	for _, n := range slp.Nights {
		if !n.HasTiming {
			continue
		}
		dates = append(dates, n.Date)
		startBase = append(startBase, round1(n.StartOffsetMin))
		durSpan = append(durSpan, round1(n.EndOffsetMin-n.StartOffsetMin))
		midpoints = append(midpoints, round1(n.MidpointMin))
	}

	// Axis ticks from 20:00 (120m) to 12:00 (1080m) in 2h increments.
	opt := map[string]any{
		"_chartType": "sleep-ribbon",
		"tooltip":    map[string]any{"trigger": "axis"},
		"grid":       map[string]any{"left": 56, "right": 20, "top": 20, "bottom": 34},
		"xAxis":      map[string]any{"type": "category", "data": dates},
		"yAxis": map[string]any{
			"type": "value", "min": 120, "max": 1080, "interval": 120,
			"inverse":   true,
			"splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}},
		},
		"series": []map[string]any{
			{"name": "Bedtime", "type": "bar", "stack": "sleep", "data": startBase, "itemStyle": map[string]any{"color": "transparent"}, "silent": true},
			{"name": "Sleep Window (min from 18:00)", "type": "bar", "stack": "sleep", "data": durSpan, "itemStyle": map[string]any{"color": "rgba(129,140,248,0.55)", "borderRadius": 4}},
			{"name": "Sleep Midpoint", "type": "line", "data": midpoints, "smooth": true, "symbol": "none", "lineStyle": map[string]any{"color": "#fbbf24", "width": 2}},
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func (s *Server) handleChartSleepStages(w http.ResponseWriter, r *http.Request) {
	_, _, fromDate := s.resolveRange(nil, r)
	sleeps, _ := s.store.ListDailySleep(r.Context(), fromDate, "")
	slp := analytics.BuildSleepSummary(sleeps)

	dates := make([]string, len(slp.Nights))
	deep := make([]float64, len(slp.Nights))
	rem := make([]float64, len(slp.Nights))
	light := make([]float64, len(slp.Nights))
	awake := make([]float64, len(slp.Nights))
	for i, n := range slp.Nights {
		dates[i] = n.Date
		deep[i] = round2(n.DeepHours)
		rem[i] = round2(n.REMHours)
		light[i] = round2(n.LightHours)
		awake[i] = round2(n.AwakeHours)
	}

	opt := map[string]any{
		"_chartType": "sleep-stages",
		"tooltip":    map[string]any{"trigger": "axis"},
		"legend":     map[string]any{"top": 0, "textStyle": map[string]any{"color": "#8b98a8"}},
		"grid":       map[string]any{"left": 44, "right": 16, "top": 32, "bottom": 28},
		"xAxis":      map[string]any{"type": "category", "data": dates},
		"yAxis":      map[string]any{"type": "value", "name": "Hours", "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
		"series": []map[string]any{
			{"name": "Deep", "type": "bar", "stack": "s", "data": deep, "itemStyle": map[string]any{"color": "#4f46e5"}},
			{"name": "REM", "type": "bar", "stack": "s", "data": rem, "itemStyle": map[string]any{"color": "#38bdf8"}},
			{"name": "Light", "type": "bar", "stack": "s", "data": light, "itemStyle": map[string]any{"color": "#64748b"}},
			{"name": "Awake", "type": "bar", "stack": "s", "data": awake, "itemStyle": map[string]any{"color": "#fbbf24", "borderRadius": []int{3, 3, 0, 0}}},
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func (s *Server) handleChartSleepScatter(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_, _, fromDate := s.resolveRange(nil, r)
	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	hrvs, _ := s.store.ListDailyHRV(ctx, "", "")
	sleeps, _ := s.store.ListDailySleep(ctx, "", "")

	auto := analytics.BuildAutonomicSeries(sums, hrvs, map[string]analytics.DailyLoad{})
	slp := analytics.BuildSleepSummary(sleeps)

	pts := make([][]any, 0)
	for _, n := range slp.Nights {
		if !n.HasTiming || (fromDate != "" && n.Date < fromDate) {
			continue
		}
		ad, ok := auto.ByDate[n.Date]
		if !ok || !ad.HasHRVBase || !ad.HasHRV {
			continue
		}
		pts = append(pts, []any{round1(n.BedtimeDelay), round2(ad.HRVZ), n.Date})
	}

	opt := map[string]any{
		"_chartType": "sleep-scatter",
		"tooltip":    map[string]any{"trigger": "item"},
		"grid":       map[string]any{"left": 48, "right": 20, "top": 20, "bottom": 40},
		"xAxis":      map[string]any{"type": "value", "name": "Bedtime Delay (min vs median)", "nameLocation": "middle", "nameGap": 24, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
		"yAxis":      map[string]any{"type": "value", "name": "HRV Z-Score", "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
		"series": []map[string]any{
			{
				"name":       "Nights",
				"type":       "scatter",
				"data":       pts,
				"symbolSize": 7,
				"itemStyle":  map[string]any{"color": "#818cf8"},
				"markLine": map[string]any{
					"silent":    true,
					"symbol":    "none",
					"lineStyle": map[string]any{"type": "dashed", "color": "#8b98a8", "opacity": 0.6},
					"data":      []map[string]any{{"xAxis": 0}, {"yAxis": 0}},
				},
			},
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func (s *Server) handleChartCorrHeatmap(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	outcomeKey := r.URL.Query().Get("outcome")

	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	hrvs, _ := s.store.ListDailyHRV(ctx, "", "")
	sleeps, _ := s.store.ListDailySleep(ctx, "", "")
	acts, _ := s.store.ListActivities(ctx, "", "", "")

	load := analytics.BuildLoadSummary(sums, acts, "all")
	auto := analytics.BuildAutonomicSeries(sums, hrvs, load.ByDate)
	slp := analytics.BuildSleepSummary(sleeps)
	mat := analytics.BuildCorrelationMatrix(outcomeKey, auto, slp, load, acts)

	yLabels := make([]string, len(mat.Rows))
	type cellMeta struct {
		Col      int    `json:"col"`
		Row      int    `json:"row"`
		DrillURL string `json:"drillUrl"`
	}
	var metas []cellMeta
	var data [][]any

	for rowIdx, row := range mat.Rows {
		yLabels[rowIdx] = row.Driver.Label
		for lag := 0; lag <= 2; lag++ {
			c := row.Cells[lag]
			val := round2(c.SpearmanR)
			label := fmt.Sprintf("%+.2f", val)
			if c.Strong {
				label += "*"
			}
			data = append(data, []any{lag, rowIdx, val, c.N, round3(c.PValue), label})
			metas = append(metas, cellMeta{
				Col:      lag,
				Row:      rowIdx,
				DrillURL: fmt.Sprintf("/correlations/drilldown?driver=%s&outcome=%s&lag=%d", c.Driver.Key, c.Outcome.Key, lag),
			})
		}
	}

	opt := map[string]any{
		"_chartType": "corr-heatmap",
		"_meta":      map[string]any{"outcomeLabel": mat.Outcome.Label},
		"_cellMeta":  metas,
		"tooltip":    map[string]any{"position": "top"},
		"grid":       map[string]any{"left": 140, "right": 24, "top": 18, "bottom": 52},
		"xAxis":      map[string]any{"type": "category", "data": []string{"T+0 Same Day", "T+1 Next Day", "T+2 Two Days"}},
		"yAxis":      map[string]any{"type": "category", "data": yLabels},
		"visualMap": map[string]any{
			"min": -0.6, "max": 0.6, "calculable": true, "orient": "horizontal", "left": "center", "bottom": 0,
			"inRange": map[string]any{"color": []string{"#fb7185", "#1e293b", "#34d399"}},
		},
		"series": []map[string]any{
			{
				"name":  "Spearman ρ",
				"type":  "heatmap",
				"data":  data,
				"label": map[string]any{"show": true, "formatter": "{@[5]}", "color": "#e6edf3"},
			},
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func (s *Server) handleChartCorrScatter(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	driverKey := q.Get("driver")
	outcomeKey := q.Get("outcome")
	lag, _ := strconv.Atoi(q.Get("lag"))
	if lag < 0 || lag > 2 {
		lag = 1
	}

	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	hrvs, _ := s.store.ListDailyHRV(ctx, "", "")
	sleeps, _ := s.store.ListDailySleep(ctx, "", "")
	acts, _ := s.store.ListActivities(ctx, "", "", "")

	load := analytics.BuildLoadSummary(sums, acts, "all")
	auto := analytics.BuildAutonomicSeries(sums, hrvs, load.ByDate)
	slp := analytics.BuildSleepSummary(sleeps)
	mat := analytics.BuildCorrelationMatrix(outcomeKey, auto, slp, load, acts)

	var cell analytics.CorrelationCell
	for _, row := range mat.Rows {
		if row.Driver.Key == driverKey {
			cell = row.Cells[lag]
			break
		}
	}

	pts := make([][]any, 0, len(cell.Points))
	minX, maxX := math.Inf(1), math.Inf(-1)
	for _, p := range cell.Points {
		pts = append(pts, []any{round2(p.X), round2(p.Y), p.DriverDate, p.OutcomeDate})
		if p.X < minX {
			minX = p.X
		}
		if p.X > maxX {
			maxX = p.X
		}
	}

	var regLine [][]float64
	if len(cell.Points) >= 3 && !math.IsInf(minX, 0) && maxX > minX {
		regLine = [][]float64{
			{round2(minX), round2(cell.Intercept + cell.Slope*minX)},
			{round2(maxX), round2(cell.Intercept + cell.Slope*maxX)},
		}
	}

	opt := map[string]any{
		"_chartType": "corr-scatter",
		"_meta": map[string]any{
			"driverLabel":  cell.Driver.Label,
			"driverUnit":   cell.Driver.Unit,
			"outcomeLabel": cell.Outcome.Label,
			"outcomeUnit":  cell.Outcome.Unit,
			"lag":          lag,
		},
		"tooltip": map[string]any{"trigger": "item"},
		"grid":    map[string]any{"left": 50, "right": 20, "top": 20, "bottom": 42},
		"xAxis":   map[string]any{"type": "value", "name": cell.Driver.Label, "nameLocation": "middle", "nameGap": 26, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
		"yAxis":   map[string]any{"type": "value", "name": cell.Outcome.Label, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
		"series": []map[string]any{
			{"name": "Observed", "type": "scatter", "data": pts, "symbolSize": 7, "itemStyle": map[string]any{"color": "#38bdf8", "opacity": 0.78}},
			{"name": "OLS Fit", "type": "line", "data": regLine, "symbol": "none", "lineStyle": map[string]any{"color": "#fbbf24", "width": 2, "type": "dashed"}},
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func (s *Server) handleChartActivityCalendar(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sport := r.URL.Query().Get("sport")
	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	acts, _ := s.store.ListActivities(ctx, "", "", "")
	load := analytics.BuildLoadSummary(sums, acts, sport)

	calData := make([][]any, 0)
	var minDate, maxDate string
	for _, d := range load.Days {
		if minDate == "" {
			minDate = d.Date
		}
		maxDate = d.Date
		if d.TRIMP > 0 {
			calData = append(calData, []any{d.Date, round1(d.TRIMP)})
		}
	}
	if minDate == "" {
		minDate = "2026-01-01"
		maxDate = "2026-12-31"
	}

	opt := map[string]any{
		"_chartType": "activity-calendar",
		"tooltip":    map[string]any{"position": "top"},
		"visualMap": map[string]any{
			"min": 0, "max": 220, "type": "piecewise", "orient": "horizontal", "left": "center", "bottom": 0,
			"inRange": map[string]any{"color": []string{"#1e293b", "#0ea5e9", "#34d399", "#fbbf24"}},
		},
		"calendar": map[string]any{
			"top": 24, "left": 38, "right": 16, "bottom": 36, "cellSize": []any{"auto", 14},
			"range":     []string{minDate, maxDate},
			"itemStyle": map[string]any{"borderWidth": 2, "borderColor": "transparent", "color": "#171f2b"},
			"splitLine": map[string]any{"show": false},
		},
		"series": map[string]any{
			"type": "heatmap", "coordinateSystem": "calendar", "data": calData,
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func (s *Server) handleChartWeeklyZones(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sport := r.URL.Query().Get("sport")
	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	acts, _ := s.store.ListActivities(ctx, "", "", "")
	load := analytics.BuildLoadSummary(sums, acts, sport)

	weeks := make([]string, len(load.Weeks))
	z1 := make([]float64, len(load.Weeks))
	z2 := make([]float64, len(load.Weeks))
	z3 := make([]float64, len(load.Weeks))
	z4 := make([]float64, len(load.Weeks))
	z5 := make([]float64, len(load.Weeks))
	elev := make([]float64, len(load.Weeks))

	for i, w := range load.Weeks {
		weeks[i] = w.WeekStart
		z1[i] = round1(w.Z1Min)
		z2[i] = round1(w.Z2Min)
		z3[i] = round1(w.Z3Min)
		z4[i] = round1(w.Z4Min)
		z5[i] = round1(w.Z5Min)
		elev[i] = round1(w.ElevationGainM)
	}

	opt := map[string]any{
		"_chartType": "weekly-zones",
		"tooltip":    map[string]any{"trigger": "axis"},
		"legend":     map[string]any{"top": 0, "textStyle": map[string]any{"color": "#8b98a8"}},
		"grid":       map[string]any{"left": 48, "right": 52, "top": 34, "bottom": 30},
		"xAxis":      map[string]any{"type": "category", "data": weeks},
		"yAxis": []map[string]any{
			{"type": "value", "name": "Minutes", "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
			{"type": "value", "name": "Elev (m)", "splitLine": map[string]any{"show": false}},
		},
		"series": []map[string]any{
			{"name": "Z1", "type": "bar", "stack": "z", "data": z1, "itemStyle": map[string]any{"color": "#64748b"}},
			{"name": "Z2", "type": "bar", "stack": "z", "data": z2, "itemStyle": map[string]any{"color": "#38bdf8"}},
			{"name": "Z3", "type": "bar", "stack": "z", "data": z3, "itemStyle": map[string]any{"color": "#34d399"}},
			{"name": "Z4", "type": "bar", "stack": "z", "data": z4, "itemStyle": map[string]any{"color": "#fbbf24"}},
			{"name": "Z5", "type": "bar", "stack": "z", "data": z5, "itemStyle": map[string]any{"color": "#fb7185"}},
			{"name": "Elevation (m)", "type": "line", "yAxisIndex": 1, "data": elev, "symbol": "none", "lineStyle": map[string]any{"color": "#a78bfa", "width": 2}},
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func (s *Server) handleChartActivityTelemetry(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	st, err := s.store.GetActivityStream(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	var pts []sync.StreamPoint
	if err := json.Unmarshal([]byte(st.PointsJSON), &pts); err != nil {
		http.Error(w, "invalid stream", http.StatusInternalServerError)
		return
	}

	times := make([]string, len(pts))
	hr := make([]int, len(pts))
	alt := make([]float64, len(pts))
	spd := make([]float64, len(pts))
	for i, p := range pts {
		times[i] = formatDur(float64(p.T))
		hr[i] = p.HR
		alt[i] = round1(p.Alt)
		spd[i] = round2(p.Spd * 3.6) // km/h
	}

	opt := map[string]any{
		"_chartType":  "activity-telemetry",
		"tooltip":     map[string]any{"trigger": "axis", "axisPointer": map[string]any{"type": "cross"}},
		"axisPointer": map[string]any{"link": []map[string]any{{"xAxisIndex": "all"}}},
		"legend":      map[string]any{"top": 0, "textStyle": map[string]any{"color": "#8b98a8"}},
		"grid": []map[string]any{
			{"left": 52, "right": 52, "top": 34, "height": "36%"},
			{"left": 52, "right": 52, "top": "54%", "height": "34%"},
		},
		"xAxis": []map[string]any{
			{"type": "category", "gridIndex": 0, "data": times, "axisLabel": map[string]any{"show": false}},
			{"type": "category", "gridIndex": 1, "data": times},
		},
		"yAxis": []map[string]any{
			{"type": "value", "gridIndex": 0, "name": "HR bpm", "scale": true, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
			{"type": "value", "gridIndex": 1, "name": "Elev m", "scale": true, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
			{"type": "value", "gridIndex": 1, "name": "km/h", "scale": true, "splitLine": map[string]any{"show": false}},
		},
		"series": []map[string]any{
			{"name": "Heart Rate", "type": "line", "xAxisIndex": 0, "yAxisIndex": 0, "data": hr, "symbol": "none", "lineStyle": map[string]any{"color": "#fb7185", "width": 2}, "areaStyle": map[string]any{"color": "rgba(251,113,133,0.14)"}},
			{"name": "Elevation", "type": "line", "xAxisIndex": 1, "yAxisIndex": 1, "data": alt, "symbol": "none", "areaStyle": map[string]any{"color": "rgba(56,189,248,0.14)"}, "lineStyle": map[string]any{"color": "#38bdf8", "width": 1.6}},
			{"name": "Speed km/h", "type": "line", "xAxisIndex": 1, "yAxisIndex": 2, "data": spd, "symbol": "none", "lineStyle": map[string]any{"color": "#34d399", "width": 1.5, "opacity": 0.85}},
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func (s *Server) handleActivityTrack(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	st, err := s.store.GetActivityStream(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var pts []sync.StreamPoint
	if err := json.Unmarshal([]byte(st.PointsJSON), &pts); err != nil {
		http.Error(w, "invalid stream", http.StatusInternalServerError)
		return
	}
	var coords [][]float64
	for _, p := range pts {
		if p.Lat != 0 || p.Lon != 0 {
			coords = append(coords, []float64{p.Lon, p.Lat})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"coordinates": coords})
}

func (s *Server) handleChartNight(w http.ResponseWriter, r *http.Request) {
	dateStr := r.PathValue("date")
	nd, err := s.loadNightData(r.Context(), dateStr)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	var minTS, maxTS int64
	scanTS := func(pts [][]any) {
		for _, pt := range pts {
			if len(pt) == 0 {
				continue
			}
			var ts int64
			switch v := pt[0].(type) {
			case int64:
				ts = v
			case float64:
				ts = int64(v)
			}
			if ts <= 0 {
				continue
			}
			if minTS == 0 || ts < minTS {
				minTS = ts
			}
			if ts > maxTS {
				maxTS = ts
			}
		}
	}
	scanTS(nd.HRPoints)
	scanTS(nd.HRVPoints)

	var midTS int64
	if nd.Meta.HasWindow && nd.Meta.StartGMTMS > 0 && nd.Meta.EndGMTMS > nd.Meta.StartGMTMS {
		midTS = (nd.Meta.StartGMTMS+nd.Meta.EndGMTMS)/2 + nd.Meta.LocalOffsetMS
	} else if len(nd.HRVPoints) >= 2 {
		if ts, ok := nd.HRVPoints[len(nd.HRVPoints)/2][0].(int64); ok {
			midTS = ts
		}
	} else if minTS > 0 && maxTS > minTS {
		midTS = (minTS + maxTS) / 2
	}
	hasMidSplit := midTS > minTS && midTS < maxTS

	hrSeries := map[string]any{
		"name":       "2-min HR (bpm)",
		"type":       "line",
		"xAxisIndex": 0,
		"yAxisIndex": 0,
		"data":       nd.HRPoints,
		"symbol":     "none",
		"lineStyle":  map[string]any{"width": 1.8, "color": "#fb7185"},
	}
	if len(nd.HRPoints) > 0 {
		hrSeries["markPoint"] = map[string]any{
			"symbolSize": 34,
			"itemStyle":  map[string]any{"color": "#38bdf8"},
			"data":       []map[string]any{{"type": "min", "name": "Nadir"}},
		}
	}
	if hasMidSplit {
		hrSeries["markLine"] = map[string]any{
			"silent":    true,
			"symbol":    "none",
			"lineStyle": map[string]any{"type": "dashed", "color": "#8b98a8", "width": 1.2},
			"label":     map[string]any{"show": false},
			"data":      []map[string]any{{"xAxis": midTS}},
		}
	}

	hrvSeries := map[string]any{
		"name":       "5-min HRV (ms)",
		"type":       "line",
		"xAxisIndex": 1,
		"yAxisIndex": 1,
		"data":       nd.HRVPoints,
		"smooth":     true,
		"symbol":     "circle",
		"symbolSize": 4,
		"itemStyle":  map[string]any{"color": "#34d399"},
		"lineStyle":  map[string]any{"width": 2, "color": "#34d399"},
		"areaStyle": map[string]any{
			"color": map[string]any{
				"type": "linear", "x": 0, "y": 0, "x2": 0, "y2": 1,
				"colorStops": []map[string]any{
					{"offset": 0, "color": "rgba(52,211,153,0.32)"},
					{"offset": 1, "color": "rgba(52,211,153,0.02)"},
				},
			},
		},
	}
	if hasMidSplit {
		hrvSeries["markLine"] = map[string]any{
			"silent":    true,
			"symbol":    "none",
			"lineStyle": map[string]any{"type": "dashed", "color": "#8b98a8", "width": 1.2},
			"label":     map[string]any{"formatter": "1st | 2nd Half", "position": "insideEndTop", "color": "#94a3b8", "fontSize": 10},
			"data":      []map[string]any{{"xAxis": midTS}},
		}
	}

	opt := map[string]any{
		"_chartType":  "night",
		"tooltip":     map[string]any{"trigger": "axis", "axisPointer": map[string]any{"type": "cross"}},
		"axisPointer": map[string]any{"link": []map[string]any{{"xAxisIndex": "all"}}},
		"dataZoom": []map[string]any{
			{"type": "inside", "xAxisIndex": []int{0, 1}},
			{"type": "slider", "xAxisIndex": []int{0, 1}, "height": 18, "bottom": 6},
		},
		"grid": []map[string]any{
			{"left": 48, "right": 20, "top": 26, "height": "36%"},
			{"left": 48, "right": 20, "top": "52%", "height": "36%"},
		},
		"xAxis": []map[string]any{
			{"type": "time", "gridIndex": 0, "axisLabel": map[string]any{"show": false}},
			{"type": "time", "gridIndex": 1},
		},
		"yAxis": []map[string]any{
			{"type": "value", "gridIndex": 0, "name": "HR bpm", "scale": true, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
			{"type": "value", "gridIndex": 1, "name": "HRV ms", "scale": true, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
		},
		"series": []map[string]any{
			hrSeries,
			hrvSeries,
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func (s *Server) handleChartOvernightRecovery(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_, _, fromDate := s.resolveRange(nil, r)

	sleeps, _ := s.store.ListDailySleep(ctx, "", "")
	ov := s.getOvernightSummary(ctx, sleeps)

	nights := make([]analytics.OvernightNight, 0, len(ov.Nights))
	for _, n := range ov.Nights {
		if fromDate == "" || n.Date >= fromDate {
			nights = append(nights, n)
		}
	}

	dates := make([]string, len(nights))
	firstHalf := make([]any, len(nights))
	secondHalf := make([]any, len(nights))
	nadirPts := make([]any, len(nights))
	nadirBPM := make(map[string]float64, len(nights))

	for i, n := range nights {
		dates[i] = n.Date
		if n.HasHRV {
			firstHalf[i] = round1(n.HRVFirstHalf)
			secondHalf[i] = round1(n.HRVSecondHalf)
		}
		if n.HasHR {
			bpm := round1(n.HRNadirBPM)
			nadirPts[i] = map[string]any{
				"value": round1(n.HRNadirOffsetMin),
				"bpm":   bpm,
			}
			nadirBPM[n.Date] = bpm
		}
	}

	nadirSeries := map[string]any{
		"name":         "HR Nadir Time",
		"type":         "line",
		"xAxisIndex":   1,
		"yAxisIndex":   1,
		"data":         nadirPts,
		"connectNulls": true,
		"symbol":       "circle",
		"symbolSize":   6,
		"itemStyle":    map[string]any{"color": "#38bdf8"},
		"lineStyle":    map[string]any{"width": 1.6, "color": "#38bdf8"},
	}
	if ov.NightsWithHR > 0 && ov.MedianNadirOffset > 0 {
		nadirSeries["markLine"] = map[string]any{
			"silent":    true,
			"symbol":    "none",
			"lineStyle": map[string]any{"type": "dashed", "color": "#8b98a8", "width": 1.2},
			"label":     map[string]any{"formatter": fmt.Sprintf("Median %s", ov.MedianNadirClock), "position": "insideEndTop", "color": "#94a3b8", "fontSize": 10},
			"data":      []map[string]any{{"yAxis": round1(ov.MedianNadirOffset)}},
		}
	}

	opt := map[string]any{
		"_chartType":  "overnight-recovery",
		"_meta":       map[string]any{"nadirBPM": nadirBPM},
		"tooltip":     map[string]any{"trigger": "axis", "axisPointer": map[string]any{"type": "cross"}},
		"axisPointer": map[string]any{"link": []map[string]any{{"xAxisIndex": "all"}}},
		"legend":      map[string]any{"top": 0, "textStyle": map[string]any{"color": "#8b98a8"}},
		"dataZoom": []map[string]any{
			{"type": "inside", "xAxisIndex": []int{0, 1}},
			{"type": "slider", "xAxisIndex": []int{0, 1}, "height": 18, "bottom": 6},
		},
		"grid": []map[string]any{
			{"left": 56, "right": 20, "top": 34, "height": "36%"},
			{"left": 56, "right": 20, "top": "54%", "height": "32%"},
		},
		"xAxis": []map[string]any{
			{"type": "category", "gridIndex": 0, "data": dates, "axisLabel": map[string]any{"show": false}},
			{"type": "category", "gridIndex": 1, "data": dates},
		},
		"yAxis": []map[string]any{
			{"type": "value", "gridIndex": 0, "name": "HRV ms", "scale": true, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
			{"type": "value", "gridIndex": 1, "name": "HR Nadir Time", "min": 120, "max": 960, "interval": 120, "inverse": true, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
		},
		"series": []map[string]any{
			{
				"name": "1st-Half HRV (ms)", "type": "line", "xAxisIndex": 0, "yAxisIndex": 0,
				"data": firstHalf, "smooth": true, "connectNulls": true, "symbol": "circle", "symbolSize": 4,
				"itemStyle": map[string]any{"color": "#818cf8"},
				"lineStyle": map[string]any{"width": 2, "color": "#818cf8"},
			},
			{
				"name": "2nd-Half HRV (ms)", "type": "line", "xAxisIndex": 0, "yAxisIndex": 0,
				"data": secondHalf, "smooth": true, "connectNulls": true, "symbol": "circle", "symbolSize": 4,
				"itemStyle": map[string]any{"color": "#34d399"},
				"lineStyle": map[string]any{"width": 2, "color": "#34d399"},
				"areaStyle": map[string]any{"color": "rgba(52,211,153,0.10)"},
			},
			nadirSeries,
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func (s *Server) loadInsightsReport(r *http.Request) analytics.InsightsReport {
	ctx := r.Context()
	sums, _ := s.store.ListDailySummaries(ctx, "", "")
	hrvs, _ := s.store.ListDailyHRV(ctx, "", "")
	sleeps, _ := s.store.ListDailySleep(ctx, "", "")
	acts, _ := s.store.ListActivities(ctx, "", "", "")
	bio, _ := s.store.GetBiometrics(ctx)

	load := analytics.BuildLoadSummary(sums, acts, "all")
	auto := analytics.BuildAutonomicSeries(sums, hrvs, load.ByDate)
	slp := analytics.BuildSleepSummary(sleeps)
	ov := s.getOvernightSummary(ctx, sleeps)
	return analytics.BuildInsights(auto, slp, load, ov, acts, bio)
}

func (s *Server) handleChartWeeklyRhythm(w http.ResponseWriter, r *http.Request) {
	insights := s.loadInsightsReport(r)

	days := make([]string, len(insights.WeeklyRhythm))
	avgHRV := make([]any, len(insights.WeeklyRhythm))
	avgStress := make([]any, len(insights.WeeklyRhythm))

	for i, ws := range insights.WeeklyRhythm {
		days[i] = ws.Weekday
		if ws.AvgHRV > 0 {
			avgHRV[i] = round1(ws.AvgHRV)
		}
		if ws.AvgStress > 0 {
			avgStress[i] = round1(ws.AvgStress)
		}
	}

	opt := map[string]any{
		"_chartType": "weekly-rhythm",
		"tooltip":    map[string]any{"trigger": "axis", "axisPointer": map[string]any{"type": "cross"}},
		"legend":     map[string]any{"top": 0, "textStyle": map[string]any{"color": "#8b98a8"}},
		"grid":       map[string]any{"left": 48, "right": 48, "top": 36, "bottom": 28},
		"xAxis":      map[string]any{"type": "category", "data": days},
		"yAxis": []map[string]any{
			{"type": "value", "name": "HRV ms", "scale": true, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
			{"type": "value", "name": "Stress", "scale": true, "splitLine": map[string]any{"show": false}},
		},
		"series": []map[string]any{
			{
				"name":        "Average HRV (ms)",
				"type":        "bar",
				"yAxisIndex":  0,
				"data":        avgHRV,
				"barMaxWidth": 34,
				"itemStyle":   map[string]any{"color": "rgba(52,211,153,0.78)", "borderRadius": []int{4, 4, 0, 0}},
			},
			{
				"name":       "Daytime Stress",
				"type":       "line",
				"yAxisIndex": 1,
				"data":       avgStress,
				"smooth":     true,
				"symbol":     "circle",
				"symbolSize": 6,
				"itemStyle":  map[string]any{"color": "#fbbf24"},
				"lineStyle":  map[string]any{"width": 2.2, "color": "#fbbf24"},
			},
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func (s *Server) handleChartSportRecovery(w http.ResponseWriter, r *http.Request) {
	insights := s.loadInsightsReport(r)

	sports := make([]string, len(insights.SportRecovery))
	t1 := make([]any, len(insights.SportRecovery))
	t2 := make([]any, len(insights.SportRecovery))

	for i, sr := range insights.SportRecovery {
		sports[i] = sr.Sport
		if sr.PairedT1 > 0 {
			t1[i] = round1(sr.AvgNextDayHRV)
		}
		if sr.PairedT2 > 0 {
			t2[i] = round1(sr.AvgDay2HRV)
		}
	}

	opt := map[string]any{
		"_chartType": "sport-recovery",
		"tooltip":    map[string]any{"trigger": "axis", "axisPointer": map[string]any{"type": "shadow"}},
		"legend":     map[string]any{"top": 0, "textStyle": map[string]any{"color": "#8b98a8"}},
		"grid":       map[string]any{"left": 48, "right": 20, "top": 36, "bottom": 34},
		"xAxis":      map[string]any{"type": "category", "data": sports},
		"yAxis":      map[string]any{"type": "value", "name": "HRV Δ ms", "scale": true, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
		"series": []map[string]any{
			{
				"name":        "T+1 Next Night HRV Delta (ms)",
				"type":        "bar",
				"data":        t1,
				"barMaxWidth": 28,
				"itemStyle":   map[string]any{"color": "#38bdf8", "borderRadius": 3},
				"markLine": map[string]any{
					"silent":    true,
					"symbol":    "none",
					"lineStyle": map[string]any{"type": "dashed", "color": "#8b98a8", "width": 1.2},
					"data":      []map[string]any{{"yAxis": 0}},
				},
			},
			{
				"name":        "T+2 Rebound HRV Delta (ms)",
				"type":        "bar",
				"data":        t2,
				"barMaxWidth": 28,
				"itemStyle":   map[string]any{"color": "#34d399", "borderRadius": 3},
			},
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func (s *Server) handleChartChronicLag(w http.ResponseWriter, r *http.Request) {
	insights := s.loadInsightsReport(r)

	labels := make([]string, len(insights.ChronicLags))
	hrvRho := make([]any, len(insights.ChronicLags))
	rhrRho := make([]any, len(insights.ChronicLags))

	for i, pt := range insights.ChronicLags {
		labels[i] = pt.Label
		if pt.N >= 14 {
			hrvRho[i] = round2(pt.HRVRho)
			rhrRho[i] = round2(pt.RHRRho)
		}
	}

	opt := map[string]any{
		"_chartType": "chronic-lag",
		"tooltip":    map[string]any{"trigger": "axis", "axisPointer": map[string]any{"type": "cross"}},
		"legend":     map[string]any{"top": 0, "textStyle": map[string]any{"color": "#8b98a8"}},
		"grid":       map[string]any{"left": 48, "right": 20, "top": 36, "bottom": 28},
		"xAxis":      map[string]any{"type": "category", "data": labels},
		"yAxis":      map[string]any{"type": "value", "name": "Spearman ρ", "scale": true, "splitLine": map[string]any{"lineStyle": map[string]any{"opacity": 0.12}}},
		"series": []map[string]any{
			{
				"name":       "HRV Correlation (ρ)",
				"type":       "line",
				"data":       hrvRho,
				"smooth":     true,
				"symbol":     "circle",
				"symbolSize": 6,
				"itemStyle":  map[string]any{"color": "#34d399"},
				"lineStyle":  map[string]any{"width": 2.2, "color": "#34d399"},
				"markLine": map[string]any{
					"silent":    true,
					"symbol":    "none",
					"lineStyle": map[string]any{"type": "dashed", "color": "#8b98a8", "width": 1.2},
					"data":      []map[string]any{{"yAxis": 0}},
				},
			},
			{
				"name":       "Resting HR Correlation (ρ)",
				"type":       "line",
				"data":       rhrRho,
				"smooth":     true,
				"symbol":     "circle",
				"symbolSize": 6,
				"itemStyle":  map[string]any{"color": "#fb7185"},
				"lineStyle":  map[string]any{"width": 2.2, "color": "#fb7185"},
			},
		},
	}
	writeJSON(w, http.StatusOK, opt)
}

func sanitizeFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func round1(v float64) float64 { return sanitizeFloat(math.Round(sanitizeFloat(v)*10) / 10) }
func round2(v float64) float64 { return sanitizeFloat(math.Round(sanitizeFloat(v)*100) / 100) }
func round3(v float64) float64 { return sanitizeFloat(math.Round(sanitizeFloat(v)*1000) / 1000) }
