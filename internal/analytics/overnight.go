package analytics

import (
	"encoding/json"
	"sort"
	"time"

	"github.com/josephferrero/garmin-telemetry/internal/db"
)

// OvernightNight captures intra-night HR nadir timing and first-vs-second-half HRV slope.
type OvernightNight struct {
	Date             string
	HasHR            bool
	HRNadirBPM       float64
	HRNadirOffsetMin float64 // minutes since 18:00 via OffsetFrom1800
	HRNadirClock     string  // HH:MM
	HasHRV           bool
	HRVFirstHalf     float64
	HRVSecondHalf    float64
	HRVSlope         float64 // HRVSecondHalf - HRVFirstHalf
	EarlyDropDeficit bool    // HasHRV && HRVFirstHalf < HRVSecondHalf-6.0
}

// OvernightSummary aggregates overnight recovery curve metrics across synced nights.
type OvernightSummary struct {
	Nights             []OvernightNight
	ByDate             map[string]OvernightNight
	MedianNadirOffset  float64
	MedianNadirClock   string
	AvgFirstHalfHRV    float64
	AvgSecondHalfHRV   float64
	Recent7dNadirClock string
	Recent7dFirstHalf  float64
	Recent7dSecondHalf float64
	NightsWithHRV      int
	NightsWithHR       int
}

type hrSample struct {
	tsMS int64
	bpm  float64
}

type rawHRDoc struct {
	HeartRateValues [][2]*float64 `json:"heartRateValues"`
}

type rawHRVDoc struct {
	HRVReadings []struct {
		HRVValue float64 `json:"hrvValue"`
	} `json:"hrvReadings"`
}

type sleepWindowFields struct {
	StartGMTMS   float64 `json:"sleepStartTimestampGMT"`
	StartLocalMS float64 `json:"sleepStartTimestampLocal"`
	EndGMTMS     float64 `json:"sleepEndTimestampGMT"`
	EndLocalMS   float64 `json:"sleepEndTimestampLocal"`
}

type rawSleepDoc struct {
	sleepWindowFields
	DailySleepDTO *sleepWindowFields `json:"dailySleepDTO"`
}

// BuildOvernightSummary parses intraday HR and HRV payloads to compute sleep HR nadir timing
// and first-half vs second-half HRV rebound across nights.
func BuildOvernightSummary(sleeps []db.DailySleep, rawHRV, rawHR []db.IntradayRawRow) OvernightSummary {
	if len(sleeps) == 0 && len(rawHRV) == 0 {
		return OvernightSummary{ByDate: map[string]OvernightNight{}}
	}

	hrByDate := make(map[string][]hrSample, len(rawHR))
	for _, r := range rawHR {
		if r.CalendarDate == "" || r.RawJSON == "" || r.RawJSON == "{}" {
			continue
		}
		var doc rawHRDoc
		if json.Unmarshal([]byte(r.RawJSON), &doc) != nil || len(doc.HeartRateValues) == 0 {
			continue
		}
		samples := make([]hrSample, 0, len(doc.HeartRateValues))
		for _, pair := range doc.HeartRateValues {
			if pair[0] == nil || pair[1] == nil {
				continue
			}
			bpm := *pair[1]
			if bpm < 30 || bpm > 180 {
				continue
			}
			samples = append(samples, hrSample{tsMS: int64(*pair[0]), bpm: bpm})
		}
		if len(samples) > 0 {
			hrByDate[r.CalendarDate] = samples
		}
	}

	hrvByDate := make(map[string][2]float64, len(rawHRV))
	for _, r := range rawHRV {
		if r.CalendarDate == "" || r.RawJSON == "" || r.RawJSON == "{}" {
			continue
		}
		var doc rawHRVDoc
		if json.Unmarshal([]byte(r.RawJSON), &doc) != nil || len(doc.HRVReadings) == 0 {
			continue
		}
		vals := make([]float64, 0, len(doc.HRVReadings))
		for _, item := range doc.HRVReadings {
			if item.HRVValue > 0 {
				vals = append(vals, item.HRVValue)
			}
		}
		mid := len(vals) / 2
		if mid > 0 {
			hrvByDate[r.CalendarDate] = [2]float64{
				meanSlice(vals[:mid]),
				meanSlice(vals[mid:]),
			}
		}
	}

	sleepByDate := make(map[string]db.DailySleep, len(sleeps))
	dateSet := make(map[string]struct{}, len(sleeps)+len(hrvByDate))
	for _, s := range sleeps {
		if s.CalendarDate != "" {
			sleepByDate[s.CalendarDate] = s
			dateSet[s.CalendarDate] = struct{}{}
		}
	}
	for d := range hrvByDate {
		dateSet[d] = struct{}{}
	}

	dates := make([]string, 0, len(dateSet))
	for d := range dateSet {
		dates = append(dates, d)
	}
	sort.Strings(dates)

	nights := make([]OvernightNight, 0, len(dates))
	byDate := make(map[string]OvernightNight, len(dates))
	var nadirOffsets, firstHalves, secondHalves []float64

	for _, d := range dates {
		n := OvernightNight{Date: d}

		if halves, ok := hrvByDate[d]; ok {
			n.HasHRV = true
			n.HRVFirstHalf = halves[0]
			n.HRVSecondHalf = halves[1]
			n.HRVSlope = halves[1] - halves[0]
			n.EarlyDropDeficit = halves[0] < halves[1]-6.0
		}

		if slp, ok := sleepByDate[d]; ok {
			if winStart, winEnd, localOffsetMS, hasWin := extractSleepWindow(slp); hasWin {
				var minBPM float64
				var minTS int64
				found := false

				checkSamples := func(samples []hrSample) {
					for _, s := range samples {
						if s.tsMS < winStart || s.tsMS > winEnd {
							continue
						}
						if !found || s.bpm < minBPM || (s.bpm == minBPM && s.tsMS < minTS) {
							minBPM = s.bpm
							minTS = s.tsMS
							found = true
						}
					}
				}

				if t, err := time.Parse("2006-01-02", d); err == nil {
					prevDate := t.AddDate(0, 0, -1).Format("2006-01-02")
					if prevSamples, ok := hrByDate[prevDate]; ok {
						checkSamples(prevSamples)
					}
				}
				if curSamples, ok := hrByDate[d]; ok {
					checkSamples(curSamples)
				}

				if found {
					n.HasHR = true
					n.HRNadirBPM = minBPM
					n.HRNadirOffsetMin = OffsetFrom1800(minTS + localOffsetMS)
					n.HRNadirClock = FormatOffset1800(n.HRNadirOffsetMin)
				}
			}
		}

		if !n.HasHR && !n.HasHRV {
			continue
		}
		if n.HasHR {
			nadirOffsets = append(nadirOffsets, n.HRNadirOffsetMin)
		}
		if n.HasHRV {
			firstHalves = append(firstHalves, n.HRVFirstHalf)
			secondHalves = append(secondHalves, n.HRVSecondHalf)
		}
		nights = append(nights, n)
		byDate[d] = n
	}

	out := OvernightSummary{
		Nights:        nights,
		ByDate:        byDate,
		NightsWithHR:  len(nadirOffsets),
		NightsWithHRV: len(firstHalves),
	}
	if len(nadirOffsets) > 0 {
		out.MedianNadirOffset = median(nadirOffsets)
		out.MedianNadirClock = FormatOffset1800(out.MedianNadirOffset)
		last7 := nadirOffsets[max(0, len(nadirOffsets)-7):]
		out.Recent7dNadirClock = FormatOffset1800(median(last7))
	}
	if len(firstHalves) > 0 {
		out.AvgFirstHalfHRV = meanSlice(firstHalves)
		out.AvgSecondHalfHRV = meanSlice(secondHalves)
		start7 := max(0, len(firstHalves)-7)
		out.Recent7dFirstHalf = meanSlice(firstHalves[start7:])
		out.Recent7dSecondHalf = meanSlice(secondHalves[start7:])
	}
	return out
}

func extractSleepWindow(s db.DailySleep) (winStart, winEnd, localOffsetMS int64, ok bool) {
	var startGMT, startLocal, endGMT, endLocal int64
	if s.RawJSON != "" && s.RawJSON != "{}" {
		var doc rawSleepDoc
		if json.Unmarshal([]byte(s.RawJSON), &doc) == nil {
			f := &doc.sleepWindowFields
			if doc.DailySleepDTO != nil && (doc.DailySleepDTO.StartGMTMS > 0 || doc.DailySleepDTO.StartLocalMS > 0) {
				f = doc.DailySleepDTO
			}
			startGMT = int64(f.StartGMTMS)
			startLocal = int64(f.StartLocalMS)
			endGMT = int64(f.EndGMTMS)
			endLocal = int64(f.EndLocalMS)
		}
	}
	if startGMT > 0 && endGMT > startGMT {
		if startLocal > 0 {
			localOffsetMS = startLocal - startGMT
		} else if s.SleepStartLocalMS > 0 {
			localOffsetMS = s.SleepStartLocalMS - startGMT
		}
		return startGMT, endGMT, localOffsetMS, true
	}
	if s.SleepStartLocalMS > 0 && s.SleepEndLocalMS > s.SleepStartLocalMS {
		return s.SleepStartLocalMS, s.SleepEndLocalMS, 0, true
	}
	if startLocal > 0 && endLocal > startLocal {
		return startLocal, endLocal, 0, true
	}
	return 0, 0, 0, false
}

func meanSlice(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	var sum float64
	for _, v := range vals {
		sum += v
	}
	return sum / float64(len(vals))
}
