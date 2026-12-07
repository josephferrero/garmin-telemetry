package web

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/josephferrero/garmin-telemetry/internal/db"
)

type sleepMeta struct {
	AwakeCount    int
	SleepStress   float64
	Restlessness  string
	StartGMTMS    int64
	StartLocalMS  int64
	EndGMTMS      int64
	EndLocalMS    int64
	HasWindow     bool
	LocalOffsetMS int64
}

func parseSleepRawMeta(rawJSON string) sleepMeta {
	if rawJSON == "" || rawJSON == "{}" {
		return sleepMeta{}
	}
	var top map[string]any
	if json.Unmarshal([]byte(rawJSON), &top) != nil {
		return sleepMeta{}
	}
	// Handle both daily_sleep (flat) and dailySleep (nested dailySleepDTO).
	dto := top
	if nested, ok := top["dailySleepDTO"].(map[string]any); ok {
		dto = nested
	}

	var m sleepMeta
	m.AwakeCount = int(numField(dto, "awakeCount"))
	m.SleepStress = numField(dto, "avgSleepStress")
	if scores, ok := dto["sleepScores"].(map[string]any); ok {
		if rest, ok := scores["restlessness"].(map[string]any); ok {
			if q, ok := rest["qualifierKey"].(string); ok {
				m.Restlessness = q
			}
		}
	}
	m.StartGMTMS = int64(numField(dto, "sleepStartTimestampGMT"))
	m.StartLocalMS = int64(numField(dto, "sleepStartTimestampLocal"))
	m.EndGMTMS = int64(numField(dto, "sleepEndTimestampGMT"))
	m.EndLocalMS = int64(numField(dto, "sleepEndTimestampLocal"))
	if m.StartGMTMS > 0 && m.EndGMTMS > m.StartGMTMS {
		m.HasWindow = true
		if m.StartLocalMS > 0 {
			m.LocalOffsetMS = m.StartLocalMS - m.StartGMTMS
		}
	}
	return m
}

func numField(m map[string]any, k string) float64 {
	v, ok := m[k]
	if !ok || v == nil {
		return 0
	}
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}

type nightData struct {
	Date           string
	PrevDate       string
	NextDate       string
	HasRaw         bool
	HasHR          bool
	HasHRV         bool
	HasSleepDetail bool
	Summary        db.DailySleep
	Meta           sleepMeta

	HRPoints       [][]any // [localEpochMS, bpm]
	HRVPoints      [][]any // [localEpochMS, rMSSD]
	MovementPoints [][]any // [localEpochMS, activityLevel]
	StressPoints   [][]any // [localEpochMS, stress]

	HRMin, HRMed, HRMax      float64
	HRVMin, HRVMed, HRVPeak  float64
	HRVFirstHalf, HRVSecHalf float64
}

func (s *Server) loadNightData(ctx context.Context, dateStr string) (nightData, error) {
	t, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return nightData{}, err
	}
	nd := nightData{
		Date:     dateStr,
		PrevDate: t.AddDate(0, 0, -1).Format("2006-01-02"),
		NextDate: t.AddDate(0, 0, 1).Format("2006-01-02"),
	}

	// Load summary sleep metadata if available.
	sleeps, _ := s.store.ListDailySleep(ctx, dateStr, dateStr)
	if len(sleeps) > 0 {
		nd.Summary = sleeps[0]
		nd.Meta = parseSleepRawMeta(sleeps[0].RawJSON)
	}

	// Load raw detailed sleep (overrides/augments window & movement/stress).
	if rawSlp, err := s.store.GetIntradaySleep(ctx, dateStr); err == nil && rawSlp != "" && rawSlp != "{}" {
		nd.HasSleepDetail = true
		nd.HasRaw = true
		meta := parseSleepRawMeta(rawSlp)
		if meta.HasWindow {
			nd.Meta = meta
		}
		nd.MovementPoints, nd.StressPoints = parseSleepStreams(rawSlp, nd.Meta.LocalOffsetMS)
	}

	// Load 24h HR from previous evening + wake day, sliced to [sleepStart-30m, sleepEnd+30m].
	winStart := nd.Meta.StartGMTMS - 30*60*1000
	winEnd := nd.Meta.EndGMTMS + 30*60*1000
	var hrVals []float64
	for _, hrDate := range []string{nd.PrevDate, dateStr} {
		rawHR, err := s.store.GetIntradayHR(ctx, hrDate)
		if err != nil || rawHR == "" || rawHR == "{}" {
			continue
		}
		var doc struct {
			HeartRateValues [][]any `json:"heartRateValues"`
		}
		if json.Unmarshal([]byte(rawHR), &doc) != nil || len(doc.HeartRateValues) == 0 {
			continue
		}
		nd.HasHR = true
		nd.HasRaw = true
		for _, pair := range doc.HeartRateValues {
			if len(pair) < 2 || pair[0] == nil || pair[1] == nil {
				continue
			}
			tsF, ok1 := pair[0].(float64)
			bpm, ok2 := pair[1].(float64)
			if !ok1 || !ok2 || bpm <= 25 || bpm >= 250 {
				continue
			}
			tsMS := int64(tsF)
			if nd.Meta.HasWindow && (tsMS < winStart || tsMS > winEnd) {
				continue
			}
			// If we only have single day without window, skip prevDate daytime points.
			if !nd.Meta.HasWindow && hrDate == nd.PrevDate {
				continue
			}
			nd.HRPoints = append(nd.HRPoints, []any{tsMS + nd.Meta.LocalOffsetMS, bpm})
			hrVals = append(hrVals, bpm)
		}
	}
	if len(hrVals) > 0 {
		nd.HRMin, nd.HRMed, nd.HRMax = minMedMax(hrVals)
	}

	// Load 5-min overnight HRV readings.
	if rawHRV, err := s.store.GetIntradayHRV(ctx, dateStr); err == nil && rawHRV != "" && rawHRV != "{}" {
		var doc struct {
			HRVReadings []struct {
				HRVValue         float64 `json:"hrvValue"`
				ReadingTimeGMT   string  `json:"readingTimeGMT"`
				ReadingTimeLocal string  `json:"readingTimeLocal"`
			} `json:"hrvReadings"`
		}
		if json.Unmarshal([]byte(rawHRV), &doc) == nil && len(doc.HRVReadings) > 0 {
			nd.HasHRV = true
			nd.HasRaw = true
			var hrvVals []float64
			for _, r := range doc.HRVReadings {
				if r.HRVValue <= 0 {
					continue
				}
				var localMS int64
				if r.ReadingTimeLocal != "" {
					if pt, ok := parseGarminTS(r.ReadingTimeLocal); ok {
						localMS = pt.UnixMilli()
					}
				} else if r.ReadingTimeGMT != "" {
					if pt, ok := parseGarminTS(r.ReadingTimeGMT); ok {
						localMS = pt.UnixMilli() + nd.Meta.LocalOffsetMS
					}
				}
				if localMS > 0 {
					nd.HRVPoints = append(nd.HRVPoints, []any{localMS, r.HRVValue})
					hrvVals = append(hrvVals, r.HRVValue)
				}
			}
			if len(hrvVals) > 0 {
				nd.HRVMin, nd.HRVMed, nd.HRVPeak = minMedMax(hrvVals)
				mid := len(hrvVals) / 2
				if mid > 0 {
					nd.HRVFirstHalf = meanFloat(hrvVals[:mid])
					nd.HRVSecHalf = meanFloat(hrvVals[mid:])
				}
			}
		}
	}
	return nd, nil
}

func parseSleepStreams(rawSlp string, offsetMS int64) (movPts, stressPts [][]any) {
	var doc struct {
		SleepMovement []struct {
			StartGMT      string  `json:"startGMT"`
			ActivityLevel float64 `json:"activityLevel"`
		} `json:"sleepMovement"`
		SleepStress []struct {
			StartGMT string  `json:"startGMT"`
			Value    float64 `json:"value"`
		} `json:"sleepStress"`
	}
	if json.Unmarshal([]byte(rawSlp), &doc) != nil {
		return nil, nil
	}
	for _, m := range doc.SleepMovement {
		if t, ok := parseGarminTS(m.StartGMT); ok {
			movPts = append(movPts, []any{t.UnixMilli() + offsetMS, math.Round(m.ActivityLevel*100) / 100})
		}
	}
	for _, st := range doc.SleepStress {
		if st.Value < 0 {
			continue
		}
		if t, ok := parseGarminTS(st.StartGMT); ok {
			stressPts = append(stressPts, []any{t.UnixMilli() + offsetMS, st.Value})
		}
	}
	return movPts, stressPts
}

func parseGarminTS(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	layouts := []string{
		"2006-01-02T15:04:05.000",
		"2006-01-02T15:04:05.0",
		"2006-01-02T15:04:05",
		time.RFC3339,
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func minMedMax(vals []float64) (mn, med, mx float64) {
	cp := make([]float64, len(vals))
	copy(cp, vals)
	sort.Float64s(cp)
	mn = cp[0]
	mx = cp[len(cp)-1]
	m := len(cp) / 2
	if len(cp)%2 == 1 {
		med = cp[m]
	} else {
		med = (cp[m-1] + cp[m]) / 2.0
	}
	return mn, med, mx
}

func meanFloat(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	var sum float64
	for _, v := range vals {
		sum += v
	}
	return sum / float64(len(vals))
}
