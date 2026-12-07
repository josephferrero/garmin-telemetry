package demo

import (
	"context"
	"encoding/json"
	"math"
	"math/rand/v2"
	"time"

	"github.com/josephferrero/garmin-telemetry/internal/analytics"
	"github.com/josephferrero/garmin-telemetry/internal/crypto"
	"github.com/josephferrero/garmin-telemetry/internal/db"
	"github.com/josephferrero/garmin-telemetry/internal/sync"
)

// Seed populates 180 days of correlated physiological data, strength/walk/hike activities,
// and realistic GPS trail telemetry so every dashboard view works without live Garmin credentials.
func Seed(ctx context.Context, store *db.Store, vault *crypto.Vault) error {
	rng := rand.New(rand.NewPCG(20261207, 424242))

	encKey, err := vault.Encrypt([]byte("DEMO_MODE_KEY"))
	if err != nil {
		return err
	}
	if err := store.UpsertAuthState(ctx, db.AuthState{
		Region:     "global",
		APIKeyEnc:  encKey,
		APIKeyHash: vault.KeyDigest("DEMO_MODE_KEY"),
		DemoMode:   true,
	}); err != nil {
		return err
	}
	if err := store.UpsertBiometrics(ctx, db.UserBiometrics{
		MaxHR:             186,
		RestingHRFallback: 52,
		HRZonesJSON:       `[{"sport":"DEFAULT","restingHeartRateUsed":52,"maxHeartRateUsed":186}]`,
	}); err != nil {
		return err
	}

	const days = 180
	end := time.Now().Truncate(24 * time.Hour)
	start := end.AddDate(0, 0, -(days - 1))

	summaries := make([]db.DailySummary, 0, days)
	hrvs := make([]db.DailyHRV, 0, days)
	sleeps := make([]db.DailySleep, 0, days)
	weights := make([]db.DailyWeight, 0, days)
	var activities []db.Activity
	var streams []struct {
		stream sync.ParsedFIT
		id     int64
	}

	// Track previous day's load & late bedtime to induce realistic T+1 HRV/RHR lag.
	prevLoad := 0.0
	prevBedDelay := 0.0
	nextActivityID := int64(900001)

	for i := range days {
		day := start.AddDate(0, 0, i)
		dStr := day.Format("2006-01-02")
		wd := day.Weekday()

		// Two realistic stress/strain blocks: days 105..112 and 166..171.
		strainBlock := (i >= 105 && i <= 112) || (i >= 166 && i <= 171)
		reboundBlock := i >= 174 && i <= 178

		// Determine today's planned activity so we know load -> next night recovery.
		dayLoad := 0.0
		var dayAct *db.Activity
		var hikePts []sync.StreamPoint

		switch wd {
		case time.Monday, time.Wednesday, time.Friday:
			// Strength session (~55m, moderate-high HR variability).
			dur := float64(48*60 + rng.IntN(16*60))
			avgHR := 118.0 + rng.NormFloat64()*5
			maxHR := avgHR + 32 + rng.Float64()*10
			trimp := analytics.ComputeTRIMP(dur, avgHR, 52, 186)
			dayLoad += trimp
			z1, z2, z3, z4 := dur*0.42, dur*0.36, dur*0.16, dur*0.06
			dayAct = &db.Activity{
				ActivityID:     nextActivityID,
				ActivityName:   strengthName(wd),
				ActivityType:   "strength_training",
				StartTimeLocal: dStr + "T17:30:00",
				CalendarDate:   dStr,
				DurationSec:    dur,
				AvgHR:          math.Round(avgHR),
				MaxHR:          math.Round(maxHR),
				Calories:       math.Round(dur / 60 * 7.8),
				TRIMPLoad:      trimp,
				HRZ1Sec:        z1,
				HRZ2Sec:        z2,
				HRZ3Sec:        z3,
				HRZ4Sec:        z4,
				RawJSON:        `{"demo":true}`,
			}
			nextActivityID++

		case time.Saturday:
			// Weekend hike with GPS loop + elevation gain + cached FIT stream.
			dur := float64(110*60 + rng.IntN(75*60))
			if strainBlock {
				dur += 45 * 60
			}
			dist := (dur / 3600.0) * (4100 + rng.Float64()*600)
			elev := 320 + rng.Float64()*420
			avgHR := 131 + rng.NormFloat64()*6
			maxHR := avgHR + 28 + rng.Float64()*10
			trimp := analytics.ComputeTRIMP(dur, avgHR, 52, 186)
			dayLoad += trimp
			hikePts = generateHikePoints(int(dur), avgHR, elev, i)
			dayAct = &db.Activity{
				ActivityID:     nextActivityID,
				ActivityName:   hikeName(i / 7),
				ActivityType:   "hiking",
				StartTimeLocal: dStr + "T08:15:00",
				CalendarDate:   dStr,
				DurationSec:    dur,
				DistanceM:      math.Round(dist),
				ElevationGainM: math.Round(elev),
				AvgHR:          math.Round(avgHR),
				MaxHR:          math.Round(maxHR),
				Calories:       math.Round(dur / 60 * 9.6),
				TRIMPLoad:      trimp,
				HRZ1Sec:        dur * 0.16,
				HRZ2Sec:        dur * 0.44,
				HRZ3Sec:        dur * 0.28,
				HRZ4Sec:        dur * 0.10,
				HRZ5Sec:        dur * 0.02,
				HasGPS:         true,
				FITFetched:     true,
				RawJSON:        `{"demo":true}`,
			}
			nextActivityID++

		case time.Tuesday, time.Sunday:
			// Recovery walk.
			dur := float64(34*60 + rng.IntN(22*60))
			dist := (dur / 3600.0) * 4900
			avgHR := 99 + rng.NormFloat64()*4
			trimp := analytics.ComputeTRIMP(dur, avgHR, 52, 186)
			dayLoad += trimp
			dayAct = &db.Activity{
				ActivityID:     nextActivityID,
				ActivityName:   "Neighborhood Walk",
				ActivityType:   "walking",
				StartTimeLocal: dStr + "T12:30:00",
				CalendarDate:   dStr,
				DurationSec:    dur,
				DistanceM:      math.Round(dist),
				ElevationGainM: math.Round(35 + rng.Float64()*40),
				AvgHR:          math.Round(avgHR),
				MaxHR:          math.Round(avgHR + 16),
				Calories:       math.Round(dur / 60 * 4.7),
				TRIMPLoad:      trimp,
				HRZ1Sec:        dur * 0.72,
				HRZ2Sec:        dur * 0.26,
				HRZ3Sec:        dur * 0.02,
				RawJSON:        `{"demo":true}`,
			}
			nextActivityID++
		}

		if dayAct != nil {
			activities = append(activities, *dayAct)
			if len(hikePts) > 0 {
				streams = append(streams, struct {
					stream sync.ParsedFIT
					id     int64
				}{
					id: dayAct.ActivityID,
					stream: sync.ParsedFIT{
						Points:       hikePts,
						HRRecovery1m: 24 + float64(rng.IntN(9)),
						HasGPS:       true,
						Laps: []sync.LapSummary{
							{LapIndex: 1, DurationSec: dayAct.DurationSec * 0.48, DistanceM: dayAct.DistanceM * 0.45, AvgHR: int(dayAct.AvgHR + 4), MaxHR: int(dayAct.MaxHR), ElevGainM: dayAct.ElevationGainM * 0.75},
							{LapIndex: 2, DurationSec: dayAct.DurationSec * 0.52, DistanceM: dayAct.DistanceM * 0.55, AvgHR: int(dayAct.AvgHR - 4), MaxHR: int(dayAct.MaxHR - 7), ElevGainM: dayAct.ElevationGainM * 0.25},
						},
					},
				})
			}
		}

		// Autonomic response driven by previous day's load, bedtime delay, and strain blocks.
		hrv := 55.0 - 0.065*prevLoad - 0.04*prevBedDelay + rng.NormFloat64()*3.6
		rhr := 51.8 + 0.020*prevLoad + 0.015*prevBedDelay + rng.NormFloat64()*1.3
		stress := int(math.Round(24 + 0.05*dayLoad + rng.NormFloat64()*5))
		if strainBlock {
			hrv -= 9.0
			rhr += 3.8
			stress += 14
		} else if reboundBlock {
			hrv += 6.5
			rhr -= 1.8
			stress -= 5
		}
		hrv = clamp(hrv, 28, 86)
		rhr = clamp(rhr, 45, 66)
		stress = int(clamp(float64(stress), 12, 72))

		// Sleep timing: weekdays ~23:10 -> 06:50, Fri/Sat nights ~00:15 -> 08:15 (social jetlag ~75m).
		isWknd := wd == time.Saturday || wd == time.Sunday
		bedHour, bedMin := 23, 10
		durMins := 455 + rng.IntN(40) - 20
		if isWknd {
			bedHour, bedMin = 0, 15
			durMins += 25
		}
		bedOffset := int(math.Round(rng.NormFloat64() * 18))
		if strainBlock {
			bedOffset += 35
			durMins -= 35
		}

		var bedTime time.Time
		if bedHour >= 18 {
			prevDay := day.AddDate(0, 0, -1)
			bedTime = time.Date(prevDay.Year(), prevDay.Month(), prevDay.Day(), bedHour, bedMin, 0, 0, time.UTC).Add(time.Duration(bedOffset) * time.Minute)
		} else {
			bedTime = time.Date(day.Year(), day.Month(), day.Day(), bedHour, bedMin, 0, 0, time.UTC).Add(time.Duration(bedOffset) * time.Minute)
		}
		awakeMins := 14 + rng.IntN(16)
		if strainBlock {
			awakeMins += 18
		}
		wakeTime := bedTime.Add(time.Duration(durMins+awakeMins) * time.Minute)

		sleepSec := durMins * 60
		deepSec := int(float64(sleepSec) * (0.19 + rng.Float64()*0.05))
		remSec := int(float64(sleepSec) * (0.22 + rng.Float64()*0.05))
		lightSec := sleepSec - deepSec - remSec

		awakeCount := 1 + rng.IntN(3)
		sleepStress := 11.0 + float64(strainInt(strainBlock))*6.0 + rng.Float64()*4.0
		restQual := "GOOD"
		if awakeCount >= 3 || strainBlock {
			restQual = "POOR"
		} else if awakeCount == 2 {
			restQual = "FAIR"
		}
		rawSleepBytes, _ := json.Marshal(map[string]any{
			"demo":                     true,
			"awakeCount":               awakeCount,
			"avgSleepStress":           math.Round(sleepStress),
			"sleepStartTimestampGMT":   bedTime.UnixMilli(),
			"sleepStartTimestampLocal": bedTime.UnixMilli(),
			"sleepEndTimestampGMT":     wakeTime.UnixMilli(),
			"sleepEndTimestampLocal":   wakeTime.UnixMilli(),
			"sleepScores": map[string]any{
				"restlessness": map[string]any{"qualifierKey": restQual},
			},
		})

		sleeps = append(sleeps, db.DailySleep{
			CalendarDate:      dStr,
			SleepStartLocalMS: bedTime.UnixMilli(),
			SleepEndLocalMS:   wakeTime.UnixMilli(),
			SleepSeconds:      sleepSec,
			DeepSeconds:       deepSec,
			LightSeconds:      lightSec,
			REMSeconds:        remSec,
			AwakeSeconds:      awakeMins * 60,
			AvgOvernightHR:    math.Round(rhr + 1.5),
			AvgRespiration:    14.2 + rng.NormFloat64()*0.5,
			RawJSON:           string(rawSleepBytes),
		})

		if i >= days-8 {
			// Seed 2-min continuous HR across the day (used for overnight window).
			dayStartMS := day.UnixMilli()
			var hrVals [][]any
			for m := 0; m < 1440; m += 2 {
				tMS := dayStartMS + int64(m)*60*1000
				bpm := rhr + 16 + 10*math.Sin(float64(m)/220.0) + rng.NormFloat64()*3
				if m < 420 || m > 1350 {
					bpm = rhr + 2 + rng.NormFloat64()*2.5
				}
				hrVals = append(hrVals, []any{tMS, math.Round(clamp(bpm, 44, 140))})
			}
			hrRaw, _ := json.Marshal(map[string]any{"calendarDate": dStr, "heartRateValues": hrVals})
			_ = store.UpsertIntradayHR(ctx, dStr, math.Round((rhr+13)*10)/10, string(hrRaw))
		}
		if i >= days-7 {
			// Seed 5-min overnight HRV readings & minute-level sleep movement.
			var hrvReads []map[string]any
			var mov []map[string]any
			totalNightMin := int(wakeTime.Sub(bedTime).Minutes())
			for m := 0; m < totalNightMin; m += 5 {
				ts := bedTime.Add(time.Duration(m) * time.Minute)
				val := hrv + 4*math.Sin(float64(m)/90.0) + rng.NormFloat64()*4
				hrvReads = append(hrvReads, map[string]any{
					"hrvValue":         math.Round(clamp(val, 22, 95)),
					"readingTimeGMT":   ts.Format("2006-01-02T15:04:05.0"),
					"readingTimeLocal": ts.Format("2006-01-02T15:04:05.0"),
				})
				actLvl := 0.1 + math.Abs(rng.NormFloat64())*0.35
				if m > 120 && m < 145 {
					actLvl = 1.8
				}
				mov = append(mov, map[string]any{
					"startGMT":      ts.Format("2006-01-02T15:04:05.0"),
					"endGMT":        ts.Add(5 * time.Minute).Format("2006-01-02T15:04:05.0"),
					"activityLevel": math.Round(actLvl*100) / 100,
				})
			}
			hrvRaw, _ := json.Marshal(map[string]any{"hrvReadings": hrvReads})
			_ = store.UpsertIntradayHRV(ctx, dStr, string(hrvRaw))
			slpRaw, _ := json.Marshal(map[string]any{
				"dailySleepDTO": map[string]any{
					"calendarDate":             dStr,
					"sleepTimeSeconds":         sleepSec,
					"awakeSleepSeconds":        awakeMins * 60,
					"awakeCount":               awakeCount,
					"avgSleepStress":           math.Round(sleepStress),
					"sleepStartTimestampGMT":   bedTime.UnixMilli(),
					"sleepStartTimestampLocal": bedTime.UnixMilli(),
					"sleepEndTimestampGMT":     wakeTime.UnixMilli(),
					"sleepEndTimestampLocal":   wakeTime.UnixMilli(),
				},
				"sleepMovement": mov,
			})
			_ = store.UpsertIntradaySleep(ctx, dStr, string(slpRaw))
		}

		bbCharged := int(clamp(68-0.12*prevLoad+rng.NormFloat64()*6, 32, 92))
		bbDrained := int(clamp(55+0.15*dayLoad+float64(stress-25)*0.4, 30, 88))
		steps := 7800 + rng.IntN(3200)
		if dayAct != nil {
			steps += int(dayAct.DistanceM * 1.25)
		}

		summaries = append(summaries, db.DailySummary{
			CalendarDate: dStr,
			RestingHR:    int(math.Round(rhr)),
			MinHR:        int(math.Round(rhr)) - 4,
			MaxHR: int(math.Max(118, func() float64 {
				if dayAct != nil {
					return dayAct.MaxHR
				}
				return 118
			}())),
			AvgHR:                math.Round((rhr+13+0.08*dayLoad+rng.NormFloat64()*2.0)*10) / 10,
			AvgStress:            stress,
			MaxStress:            min(99, stress+35),
			BodyBatteryHigh:      min(100, 30+bbCharged),
			BodyBatteryLow:       max(5, 30+bbCharged-bbDrained),
			BodyBatteryCharged:   bbCharged,
			BodyBatteryDrained:   bbDrained,
			Steps:                steps,
			ModerateIntensityMin: int(dayLoad * 0.45),
			VigorousIntensityMin: int(dayLoad * 0.15),
			RawJSON:              `{"demo":true}`,
		})

		status := "BALANCED"
		if hrv < 46 {
			status = "LOW"
		} else if hrv > 62 {
			status = "BALANCED"
		}
		hrvs = append(hrvs, db.DailyHRV{
			CalendarDate: dStr,
			LastNightAvg: math.Round(hrv*10) / 10,
			WeeklyAvg:    math.Round(hrv*10) / 10,
			Status:       status,
			BaselineLow:  47,
			BaselineHigh: 63,
			RawJSON:      `{"demo":true}`,
		})

		if i%3 == 0 {
			weights = append(weights, db.DailyWeight{
				CalendarDate: dStr,
				WeightKG:     math.Round((76.4-float64(i)*0.008+rng.NormFloat64()*0.25)*10) / 10,
				BodyFatPct:   math.Round((15.8-float64(i)*0.004)*10) / 10,
				RawJSON:      `{"demo":true}`,
			})
		}

		prevLoad = dayLoad
		prevBedDelay = float64(bedOffset)
		if isWknd {
			prevBedDelay += 50
		}
	}

	if err := store.UpsertDailySummaries(ctx, summaries); err != nil {
		return err
	}
	if err := store.UpsertDailyHRV(ctx, hrvs); err != nil {
		return err
	}
	if err := store.UpsertDailySleep(ctx, sleeps); err != nil {
		return err
	}
	if err := store.UpsertDailyWeight(ctx, weights); err != nil {
		return err
	}
	if err := store.UpsertActivities(ctx, activities); err != nil {
		return err
	}
	for _, st := range streams {
		dbSt, err := st.stream.ToDBStream(st.id)
		if err != nil {
			return err
		}
		var act db.Activity
		for _, a := range activities {
			if a.ActivityID == st.id {
				act = a
				break
			}
		}
		if err := store.SaveActivityStream(ctx, dbSt, act.HRZ1Sec, act.HRZ2Sec, act.HRZ3Sec, act.HRZ4Sec, act.HRZ5Sec, act.TRIMPLoad, true); err != nil {
			return err
		}
	}

	_ = store.UpsertSyncCursor(ctx, db.SyncCursor{
		Endpoint:         "demo_seed",
		OldestSyncedDate: start.Format("2006-01-02"),
		NewestSyncedDate: end.Format("2006-01-02"),
		LastSyncAt:       time.Now().Unix(),
	})
	return nil
}

func strengthName(wd time.Weekday) string {
	switch wd {
	case time.Monday:
		return "Upper Body Hypertrophy"
	case time.Wednesday:
		return "Lower Body & Posterior Chain"
	default:
		return "Full Body Strength & Core"
	}
}

func hikeName(week int) string {
	names := []string{
		"Dipsea to Steep Ravine Loop",
		"Matt Davis Ridge Trail",
		"Cataract Falls Ascent",
		"Tennessee Valley Coastal Loop",
		"Alamere Ridge Out-and-Back",
	}
	return names[week%len(names)]
}

func generateHikePoints(durSec int, avgHR, elevGain float64, seedOffset int) []sync.StreamPoint {
	const count = 240
	pts := make([]sync.StreamPoint, count)
	centerLat := 37.906 + float64(seedOffset%5)*0.004
	centerLon := -122.615 - float64(seedOffset%3)*0.005
	radiusLat := 0.011
	radiusLon := 0.014

	for i := range count {
		frac := float64(i) / float64(count-1)
		theta := frac * 2.0 * math.Pi
		// Smooth figure-loop trail.
		lat := centerLat + radiusLat*math.Sin(theta) + 0.002*math.Sin(3*theta)
		lon := centerLon + radiusLon*math.Cos(theta) + 0.002*math.Cos(2*theta)
		// Climb up first half, descend second half.
		alt := 85.0 + elevGain*math.Sin(frac*math.Pi) + 12.0*math.Sin(frac*6*math.Pi)
		hr := avgHR - 12 + 24*math.Sin(frac*math.Pi) + 7*math.Sin(frac*10*math.Pi)
		if i > count-12 {
			// Cooldown drop at end.
			hr -= float64(i-(count-12)) * 2.2
		}
		pts[i] = sync.StreamPoint{
			T:   int(math.Round(frac * float64(durSec))),
			HR:  int(math.Round(clamp(hr, 88, 174))),
			Alt: math.Round(alt*10) / 10,
			Spd: math.Round((1.25+0.25*math.Cos(frac*4*math.Pi))*100) / 100,
			Cad: 54 + int(4*math.Sin(frac*6*math.Pi)),
			Lat: math.Round(lat*1e6) / 1e6,
			Lon: math.Round(lon*1e6) / 1e6,
		}
	}
	return pts
}

func strainInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
