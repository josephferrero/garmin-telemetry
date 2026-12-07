package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	stdsync "sync"
	"time"

	"github.com/josephferrero/garmin-personal-go"
	"github.com/josephferrero/garmin-telemetry/internal/analytics"
	"github.com/josephferrero/garmin-telemetry/internal/crypto"
	"github.com/josephferrero/garmin-telemetry/internal/db"
)

// Progress reports live sync state for HTMX status polling.
type Progress struct {
	Running         bool
	Phase           string
	ChunksDone      int
	ChunksTotal     int
	RecordsUpserted int
	LastError       string
	StartedAt       time.Time
	FinishedAt      time.Time
}

// Syncer orchestrates chunked Garmin Personal API pulls and on-demand FIT decoding.
type Syncer struct {
	store *db.Store
	vault *crypto.Vault

	mu       stdsync.Mutex
	progress Progress
}

// NewSyncer creates a Syncer.
func NewSyncer(store *db.Store, vault *crypto.Vault) *Syncer {
	return &Syncer{store: store, vault: vault}
}

// Progress returns a snapshot of the current sync status.
func (s *Syncer) Progress() Progress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progress
}

// BuildClient constructs an authenticated garmin.Client from SQLite auth_state.
func (s *Syncer) BuildClient(ctx context.Context) (*garmin.Client, db.AuthState, error) {
	st, err := s.store.GetAuthState(ctx)
	if err != nil {
		return nil, db.AuthState{}, err
	}
	if st.DemoMode {
		return nil, st, errors.New("demo mode active: live Garmin sync is disabled")
	}
	keyBytes, err := s.vault.Decrypt(st.APIKeyEnc)
	if err != nil {
		return nil, st, fmt.Errorf("decrypt API key: %w", err)
	}
	reg := garmin.RegionGlobal
	if st.Region == "cn" {
		reg = garmin.RegionChina
	}
	client, err := garmin.NewClient(
		string(keyBytes),
		garmin.WithRegion(reg),
		garmin.WithTokenStore(NewSQLiteTokenStore(s.store, s.vault)),
	)
	return client, st, err
}

// StartSync launches a single-flight background sync covering the last `days` calendar days.
func (s *Syncer) StartSync(days int) error {
	if days <= 0 {
		days = 7
	}
	return s.startJob(func(ctx context.Context) error {
		return s.runSync(ctx, days)
	})
}

// StartAvgHRSync backfills 24h average HR for dates missing avg_hr over the last `days` days.
func (s *Syncer) StartAvgHRSync(days int) error {
	if days <= 0 {
		days = 90
	}
	return s.startJob(func(ctx context.Context) error {
		client, _, err := s.BuildClient(ctx)
		if err != nil {
			return err
		}
		end := garmin.Today()
		start := end.AddDays(-(days - 1))
		dates, err := s.store.ListDatesMissingAvgHR(ctx, start.String(), end.String())
		if err != nil {
			return err
		}
		if len(dates) == 0 {
			return nil
		}
		s.mu.Lock()
		s.progress.ChunksTotal = len(dates)
		s.mu.Unlock()
		return s.syncAvgHRDates(ctx, client, dates)
	})
}

func (s *Syncer) startJob(fn func(context.Context) error) error {
	s.mu.Lock()
	if s.progress.Running {
		s.mu.Unlock()
		return errors.New("sync already in progress")
	}
	s.progress = Progress{
		Running:   true,
		Phase:     "Authenticating with Garmin Personal API",
		StartedAt: time.Now(),
	}
	s.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		err := fn(ctx)
		s.mu.Lock()
		s.progress.Running = false
		s.progress.FinishedAt = time.Now()
		if err != nil {
			s.progress.LastError = err.Error()
			s.progress.Phase = "Failed"
		} else {
			s.progress.Phase = "Complete"
		}
		s.mu.Unlock()
	}()
	return nil
}

func (s *Syncer) setPhase(phase string) {
	s.mu.Lock()
	s.progress.Phase = phase
	s.mu.Unlock()
}

func (s *Syncer) addProgress(chunks, records int) {
	s.mu.Lock()
	s.progress.ChunksDone += chunks
	s.progress.RecordsUpserted += records
	s.mu.Unlock()
}

func (s *Syncer) runSync(ctx context.Context, days int) error {
	client, _, err := s.BuildClient(ctx)
	if err != nil {
		return err
	}

	end := garmin.Today()
	start := end.AddDays(-(days - 1))
	chunks := garmin.SplitDateRange(start, end, 28)

	// 4 chunked ranges (summaries, hrv, sleep, weight) + 1 biometrics + 1 activity search.
	s.mu.Lock()
	s.progress.ChunksTotal = len(chunks)*4 + 2
	s.mu.Unlock()

	s.setPhase("Fetching heart rate zones")
	bio, _ := s.store.GetBiometrics(ctx)
	if zones, err := client.Health.HeartRateZones(ctx); err == nil && len(zones) > 0 {
		if b, mErr := json.Marshal(zones); mErr == nil {
			bio.HRZonesJSON = string(b)
		}
		if zones[0].MaxHR > 0 {
			bio.MaxHR = zones[0].MaxHR
		}
		if zones[0].RestingHR > 0 {
			bio.RestingHRFallback = zones[0].RestingHR
		}
		_ = s.store.UpsertBiometrics(ctx, bio)
	}
	s.addProgress(1, 0)

	// Process chunks newest -> oldest so recent days appear first.
	for i := len(chunks) - 1; i >= 0; i-- {
		ch := chunks[i]
		if ctx.Err() != nil {
			return ctx.Err()
		}

		s.setPhase(fmt.Sprintf("Syncing daily summaries (%s to %s)", ch.Start, ch.End))
		if n, err := s.syncSummariesChunk(ctx, client, ch); err != nil {
			return err
		} else {
			s.addProgress(1, n)
		}

		s.setPhase(fmt.Sprintf("Syncing HRV (%s to %s)", ch.Start, ch.End))
		if n, err := s.syncHRVChunk(ctx, client, ch); err != nil {
			return err
		} else {
			s.addProgress(1, n)
		}

		s.setPhase(fmt.Sprintf("Syncing sleep (%s to %s)", ch.Start, ch.End))
		if n, err := s.syncSleepChunk(ctx, client, ch); err != nil {
			return err
		} else {
			s.addProgress(1, n)
		}

		s.setPhase(fmt.Sprintf("Syncing weight (%s to %s)", ch.Start, ch.End))
		if n, err := s.syncWeightChunk(ctx, client, ch); err != nil {
			return err
		} else {
			s.addProgress(1, n)
		}
	}

	s.setPhase(fmt.Sprintf("Syncing activities (%s to %s)", start, end))
	nAct, err := s.syncActivities(ctx, client, start, end, bio)
	if err != nil {
		return err
	}
	s.addProgress(1, nAct)

	// Automatically fetch 24h DailyHeartRate for missing days in the last 30 days.
	avgDays := min(days, 30)
	avgStart := end.AddDays(-(avgDays - 1))
	if missing, err := s.store.ListDatesMissingAvgHR(ctx, avgStart.String(), end.String()); err == nil && len(missing) > 0 {
		s.mu.Lock()
		s.progress.ChunksTotal += len(missing)
		s.mu.Unlock()
		if err := s.syncAvgHRDates(ctx, client, missing); err != nil {
			return err
		}
	}
	return nil
}

func (s *Syncer) syncAvgHRDates(ctx context.Context, client *garmin.Client, dates []string) error {
	for _, dStr := range dates {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		d, err := garmin.ParseDate(dStr)
		if err != nil {
			s.addProgress(1, 0)
			continue
		}
		s.setPhase(fmt.Sprintf("Fetching 24h average HR (%s)", dStr))
		dhr, err := client.Wellness.DailyHeartRate(ctx, d)
		if err != nil {
			// Skip individual missing/404 days without failing the whole sync; fail on rate-limit/auth.
			if errors.Is(err, garmin.ErrRateLimited) || errors.Is(err, garmin.ErrUnauthorized) {
				return err
			}
			s.addProgress(1, 0)
			continue
		}
		avg := computeAvgHR(dhr.HeartRateValues)
		if avg > 0 {
			if err := s.store.UpdateDailyAvgHR(ctx, dStr, avg); err != nil {
				return err
			}
			s.addProgress(1, 1)
		} else {
			s.addProgress(1, 0)
		}
	}
	return nil
}

func computeAvgHR(vals [][]any) float64 {
	var sum float64
	var count int
	for _, pair := range vals {
		if len(pair) < 2 || pair[1] == nil {
			continue
		}
		bpm, ok := pair[1].(float64)
		if ok && bpm > 25 && bpm < 250 {
			sum += bpm
			count++
		}
	}
	if count == 0 {
		return 0
	}
	return sum / float64(count)
}

func (s *Syncer) syncSummariesChunk(ctx context.Context, client *garmin.Client, ch garmin.DateRange) (int, error) {
	resp, err := client.Wellness.DailySummariesV2(ctx, ch.Start, ch.End)
	if err != nil {
		_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{Endpoint: "daily_summaries", LastSyncAt: time.Now().Unix(), LastError: err.Error()})
		return 0, err
	}
	rows := make([]db.DailySummary, 0, len(resp.Data))
	for _, d := range resp.Data {
		if d.CalendarDate == "" {
			continue
		}
		rows = append(rows, db.DailySummary{
			CalendarDate:         d.CalendarDate,
			RestingHR:            d.HeartRate.RestingValue,
			MinHR:                d.HeartRate.MinValue,
			MaxHR:                d.HeartRate.MaxValue,
			AvgStress:            d.Stress.AvgLevel,
			MaxStress:            d.Stress.MaxLevel,
			BodyBatteryHigh:      d.BodyBattery.MaxValue,
			BodyBatteryLow:       d.BodyBattery.MinValue,
			BodyBatteryCharged:   d.BodyBattery.ChargedValue,
			BodyBatteryDrained:   d.BodyBattery.DrainedValue,
			Steps:                d.Movement.Steps.Value,
			ModerateIntensityMin: d.IntensityMinutes.Moderate,
			VigorousIntensityMin: d.IntensityMinutes.Vigorous,
			RawJSON:              string(d.Raw),
		})
	}
	if err := s.store.UpsertDailySummaries(ctx, rows); err != nil {
		return 0, err
	}
	_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{
		Endpoint:         "daily_summaries",
		OldestSyncedDate: ch.Start.String(),
		NewestSyncedDate: ch.End.String(),
		LastSyncAt:       time.Now().Unix(),
	})
	return len(rows), nil
}

func (s *Syncer) syncHRVChunk(ctx context.Context, client *garmin.Client, ch garmin.DateRange) (int, error) {
	resp, err := client.Health.HRVRange(ctx, ch.Start, ch.End)
	if err != nil {
		_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{Endpoint: "daily_hrv", LastSyncAt: time.Now().Unix(), LastError: err.Error()})
		return 0, err
	}
	rows := make([]db.DailyHRV, 0, len(resp.HRVSummaries))
	for _, h := range resp.HRVSummaries {
		if h.CalendarDate == "" {
			continue
		}
		var bLow, bHigh float64
		if h.Baseline != nil {
			bLow = h.Baseline.BalancedLow
			if bLow == 0 {
				bLow = h.Baseline.LowBalanced
			}
			bHigh = h.Baseline.BalancedHi
			if bHigh == 0 {
				bHigh = h.Baseline.UpperBound
			}
		}
		rows = append(rows, db.DailyHRV{
			CalendarDate: h.CalendarDate,
			LastNightAvg: h.LastNightAvg,
			WeeklyAvg:    h.WeeklyAvg,
			Status:       h.Status,
			BaselineLow:  bLow,
			BaselineHigh: bHigh,
			RawJSON:      string(h.Raw),
		})
	}
	if err := s.store.UpsertDailyHRV(ctx, rows); err != nil {
		return 0, err
	}
	_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{
		Endpoint:         "daily_hrv",
		OldestSyncedDate: ch.Start.String(),
		NewestSyncedDate: ch.End.String(),
		LastSyncAt:       time.Now().Unix(),
	})
	return len(rows), nil
}

func (s *Syncer) syncSleepChunk(ctx context.Context, client *garmin.Client, ch garmin.DateRange) (int, error) {
	items, err := client.Health.SleepSummariesRange(ctx, ch.Start, ch.End)
	if err != nil {
		_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{Endpoint: "daily_sleep", LastSyncAt: time.Now().Unix(), LastError: err.Error()})
		return 0, err
	}
	rows := make([]db.DailySleep, 0, len(items))
	for _, item := range items {
		dto := item.Normalized()
		if dto.CalendarDate == "" {
			continue
		}
		rows = append(rows, db.DailySleep{
			CalendarDate:      dto.CalendarDate,
			SleepStartLocalMS: dto.SleepStartLocal,
			SleepEndLocalMS:   dto.SleepEndLocal,
			SleepSeconds:      dto.SleepTimeSeconds,
			DeepSeconds:       dto.DeepSleepSeconds,
			LightSeconds:      dto.LightSleepSeconds,
			REMSeconds:        dto.REMSleepSeconds,
			AwakeSeconds:      dto.AwakeSleepSeconds,
			AvgOvernightHR:    dto.AvgOvernightHR,
			AvgRespiration:    dto.AverageRespiration,
			RawJSON:           string(item.Raw),
		})
	}
	if err := s.store.UpsertDailySleep(ctx, rows); err != nil {
		return 0, err
	}
	_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{
		Endpoint:         "daily_sleep",
		OldestSyncedDate: ch.Start.String(),
		NewestSyncedDate: ch.End.String(),
		LastSyncAt:       time.Now().Unix(),
	})
	return len(rows), nil
}

func (s *Syncer) syncWeightChunk(ctx context.Context, client *garmin.Client, ch garmin.DateRange) (int, error) {
	resp, err := client.Health.WeightRange(ctx, ch.Start, ch.End)
	if err != nil {
		// Weight is optional for many users; record error on cursor without aborting entire sync.
		_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{Endpoint: "daily_weight", LastSyncAt: time.Now().Unix(), LastError: err.Error()})
		return 0, nil
	}
	entries := resp.DailyWeightSummary
	if len(entries) == 0 {
		entries = resp.DateWeightList
	}
	rows := make([]db.DailyWeight, 0, len(entries))
	for _, w := range entries {
		if w.CalendarDate == "" || w.WeightGrams <= 0 {
			continue
		}
		kg := w.WeightGrams
		if kg > 500 {
			kg = kg / 1000.0
		}
		raw, _ := json.Marshal(w)
		rows = append(rows, db.DailyWeight{
			CalendarDate: w.CalendarDate,
			WeightKG:     kg,
			BodyFatPct:   w.BodyFatPct,
			RawJSON:      string(raw),
		})
	}
	if err := s.store.UpsertDailyWeight(ctx, rows); err != nil {
		return 0, err
	}
	_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{
		Endpoint:         "daily_weight",
		OldestSyncedDate: ch.Start.String(),
		NewestSyncedDate: ch.End.String(),
		LastSyncAt:       time.Now().Unix(),
	})
	return len(rows), nil
}

func (s *Syncer) syncActivities(ctx context.Context, client *garmin.Client, start, end garmin.Date, bio db.UserBiometrics) (int, error) {
	const pageSize = 100
	total := 0
	for offset := 0; ; offset += pageSize {
		items, err := client.Activities.SearchActivities(ctx, garmin.ActivitySearchParams{
			Start:     offset,
			Limit:     pageSize,
			StartDate: start,
			EndDate:   end,
		})
		if err != nil {
			_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{Endpoint: "activities", LastSyncAt: time.Now().Unix(), LastError: err.Error()})
			return total, err
		}
		if len(items) == 0 {
			break
		}
		rows := make([]db.Activity, 0, len(items))
		for _, a := range items {
			calDate := a.StartTimeLocal
			if len(calDate) >= 10 {
				calDate = calDate[:10]
			}
			trimp := analytics.ComputeTRIMP(a.Duration, a.AverageHR, float64(bio.RestingHRFallback), float64(bio.MaxHR))
			rows = append(rows, db.Activity{
				ActivityID:     a.ActivityID,
				ActivityName:   a.ActivityName,
				ActivityType:   a.ActivityType.TypeKey,
				StartTimeLocal: a.StartTimeLocal,
				CalendarDate:   calDate,
				DurationSec:    a.Duration,
				DistanceM:      a.Distance,
				ElevationGainM: a.ElevationGain,
				AvgHR:          a.AverageHR,
				MaxHR:          a.MaxHR,
				Calories:       a.Calories,
				TRIMPLoad:      trimp,
				HRZ1Sec:        a.HRTimeInZone1,
				HRZ2Sec:        a.HRTimeInZone2,
				HRZ3Sec:        a.HRTimeInZone3,
				HRZ4Sec:        a.HRTimeInZone4,
				HRZ5Sec:        a.HRTimeInZone5,
				HasGPS:         a.HasPolyline,
				RawJSON:        string(a.Raw),
			})
		}
		if err := s.store.UpsertActivities(ctx, rows); err != nil {
			return total, err
		}
		total += len(rows)
		if len(items) < pageSize {
			break
		}
	}
	_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{
		Endpoint:         "activities",
		OldestSyncedDate: start.String(),
		NewestSyncedDate: end.String(),
		LastSyncAt:       time.Now().Unix(),
	})
	return total, nil
}

// FetchAndStoreActivityFIT downloads the FIT archive for activityID, parses telemetry, and caches it.
func (s *Syncer) FetchAndStoreActivityFIT(ctx context.Context, activityID int64) (db.ActivityStream, error) {
	client, _, err := s.BuildClient(ctx)
	if err != nil {
		return db.ActivityStream{}, err
	}
	rc, err := client.Activities.DownloadActivity(ctx, activityID)
	if err != nil {
		return db.ActivityStream{}, err
	}
	defer rc.Close()

	raw, err := io.ReadAll(io.LimitReader(rc, 32<<20))
	if err != nil {
		return db.ActivityStream{}, err
	}

	bio, _ := s.store.GetBiometrics(ctx)
	zb := DefaultZoneBounds(bio.RestingHRFallback, bio.MaxHR)
	parsed, err := ParseActivityArchive(raw, zb)
	if err != nil {
		return db.ActivityStream{}, err
	}
	st, err := parsed.ToDBStream(activityID)
	if err != nil {
		return db.ActivityStream{}, err
	}
	if err := s.store.SaveActivityStream(ctx, st, parsed.Z1, parsed.Z2, parsed.Z3, parsed.Z4, parsed.Z5, parsed.TRIMP, parsed.HasGPS); err != nil {
		return db.ActivityStream{}, err
	}
	return st, nil
}
