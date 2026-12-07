package sync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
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
	log   *slog.Logger

	mu       stdsync.Mutex
	progress Progress
}

// NewSyncer creates a Syncer.
func NewSyncer(store *db.Store, vault *crypto.Vault) *Syncer {
	return &Syncer{store: store, vault: vault}
}

// SetLogger configures a structured logger for background sync warnings.
func (s *Syncer) SetLogger(log *slog.Logger) {
	s.log = log
}

func (s *Syncer) logger() *slog.Logger {
	if s.log != nil {
		return s.log
	}
	return slog.Default()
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

// StartSync launches a fast background sync covering the last `days` calendar days.
func (s *Syncer) StartSync(days int) error {
	if days <= 0 {
		days = 7
	}
	return s.startJob(func(ctx context.Context) error {
		return s.runSync(ctx, days, false)
	})
}

// StartSyncEverything runs a comprehensive, resumable sync across all Personal API metrics,
// raw intraday HR/HRV, SpO2, VO2 max, Body Battery, Hydration, Fitness Age, and activity FIT files.
func (s *Syncer) StartSyncEverything(days int) error {
	if days <= 0 {
		days = 365
	}
	return s.startJob(func(ctx context.Context) error {
		return s.runSync(ctx, days, true)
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

// StartFullRawSync backfills all missing raw intraday HR, HRV, sleep, and activity FIT files.
// Pass days <= 0 to cover all synced history.
func (s *Syncer) StartFullRawSync(days int) error {
	return s.startJob(func(ctx context.Context) error {
		client, _, err := s.BuildClient(ctx)
		if err != nil {
			return err
		}
		var from, to string
		if days > 0 {
			end := garmin.Today()
			from = end.AddDays(-(days - 1)).String()
			to = end.String()
		}

		missHR, err := s.store.ListDatesMissingIntradayHR(ctx, from, to)
		if err != nil {
			return err
		}
		missHRV, err := s.store.ListDatesMissingIntradayHRV(ctx, from, to)
		if err != nil {
			return err
		}
		missSleep, err := s.store.ListDatesMissingIntradaySleep(ctx, from, to)
		if err != nil {
			return err
		}
		missFIT, err := s.store.ListActivitiesMissingFIT(ctx)
		if err != nil {
			return err
		}

		needHR := toSet(missHR)
		needHRV := toSet(missHRV)
		needSleep := toSet(missSleep)

		dateSet := make(map[string]bool)
		for _, d := range missHR {
			dateSet[d] = true
		}
		for _, d := range missHRV {
			dateSet[d] = true
		}
		for _, d := range missSleep {
			dateSet[d] = true
		}
		allDates := make([]string, 0, len(dateSet))
		for d := range dateSet {
			allDates = append(allDates, d)
		}
		// Newest first so recent nights appear immediately.
		sort.Slice(allDates, func(i, j int) bool { return allDates[i] > allDates[j] })

		total := len(missHR) + len(missHRV) + len(missSleep) + len(missFIT)
		if total == 0 {
			return nil
		}
		s.mu.Lock()
		s.progress.ChunksTotal = total
		s.mu.Unlock()

		for _, dStr := range allDates {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := s.fetchDayIntraday(ctx, client, dStr, needHR[dStr], needHRV[dStr], needSleep[dStr], true); err != nil {
				return err
			}
		}

		if len(missFIT) > 0 {
			return s.syncMissingFITs(ctx, client, missFIT)
		}
		return nil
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
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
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

func (s *Syncer) runSync(ctx context.Context, days int, fullRaw bool) error {
	client, _, err := s.BuildClient(ctx)
	if err != nil {
		return err
	}

	end := garmin.Today()
	start := end.AddDays(-(days - 1))
	chunks := garmin.SplitDateRange(start, end, 28)

	// 7 chunked ranges (summaries, hrv, sleep, weight, maxmet, body_battery, hydration) + biometrics/fitAge + activities.
	s.mu.Lock()
	s.progress.ChunksTotal = len(chunks)*7 + 3
	s.mu.Unlock()

	s.setPhase("Fetching heart rate zones & fitness age")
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

	if n, err := s.syncFitnessAge(ctx, client, end); err == nil {
		s.addProgress(1, n)
	} else {
		s.logger().Warn("fitness age sync skipped", "err", err)
		s.addProgress(1, 0)
	}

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

		s.setPhase(fmt.Sprintf("Syncing VO2 max / Max MET (%s to %s)", ch.Start, ch.End))
		if n, err := s.syncMaxMETChunk(ctx, client, ch); err != nil {
			return err
		} else {
			s.addProgress(1, n)
		}

		s.setPhase(fmt.Sprintf("Syncing Body Battery (%s to %s)", ch.Start, ch.End))
		if n, err := s.syncBodyBatteryChunk(ctx, client, ch); err != nil {
			return err
		} else {
			s.addProgress(1, n)
		}

		s.setPhase(fmt.Sprintf("Syncing hydration (%s to %s)", ch.Start, ch.End))
		if n, err := s.syncHydrationChunk(ctx, client, ch); err != nil {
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

	// Intraday HR, 5-min HRV, and SpO2 window: full requested span when Sync Everything, otherwise last 7 days.
	rawStart := end.AddDays(-6)
	if fullRaw {
		rawStart = start
	}
	fromStr, toStr := rawStart.String(), end.String()
	missHR, _ := s.store.ListDatesMissingIntradayHR(ctx, fromStr, toStr)
	missHRV, _ := s.store.ListDatesMissingIntradayHRV(ctx, fromStr, toStr)
	missSpO2, _ := s.store.ListDatesMissingSpO2(ctx, fromStr, toStr)

	needHR := toSet(missHR)
	needHRV := toSet(missHRV)
	dateSet := make(map[string]bool)
	for _, d := range missHR {
		dateSet[d] = true
	}
	for _, d := range missHRV {
		dateSet[d] = true
	}
	rawDates := make([]string, 0, len(dateSet))
	for d := range dateSet {
		rawDates = append(rawDates, d)
	}
	sort.Slice(rawDates, func(i, j int) bool { return rawDates[i] > rawDates[j] })

	var missFIT []int64
	if fullRaw {
		missFIT, _ = s.store.ListActivitiesMissingFIT(ctx)
	}

	extraTotal := len(missHR) + len(missHRV) + len(missSpO2) + len(missFIT)
	if extraTotal > 0 {
		s.mu.Lock()
		s.progress.ChunksTotal += extraTotal
		s.mu.Unlock()
	}

	for _, dStr := range rawDates {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.fetchDayIntraday(ctx, client, dStr, needHR[dStr], needHRV[dStr], false, true); err != nil {
			return err
		}
	}

	if err := s.syncSpO2Dates(ctx, client, missSpO2); err != nil {
		return err
	}

	if fullRaw && len(missFIT) > 0 {
		if err := s.syncMissingFITs(ctx, client, missFIT); err != nil {
			return err
		}
	}
	return nil
}

func (s *Syncer) syncMissingFITs(ctx context.Context, client *garmin.Client, ids []int64) error {
	var fitErrs int
	var lastErrMsg string
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.setPhase(fmt.Sprintf("Downloading activity .FIT #%d", id))
		if err := s.fetchAndStoreFITWithClient(ctx, client, id); err != nil {
			if errors.Is(err, garmin.ErrRateLimited) || errors.Is(err, garmin.ErrUnauthorized) {
				_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{Endpoint: "activity_fit", LastSyncAt: time.Now().Unix(), LastError: err.Error()})
				return err
			}
			fitErrs++
			lastErrMsg = fmt.Sprintf("activity %d: %v", id, err)
			s.logger().Warn("FIT download/parse failed", "activity_id", id, "err", err)
			s.addProgress(1, 0)
			continue
		}
		s.addProgress(1, 1)
	}
	cursorErr := ""
	if fitErrs > 0 {
		cursorErr = fmt.Sprintf("%d failed (last: %s)", fitErrs, lastErrMsg)
	}
	_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{
		Endpoint:   "activity_fit",
		LastSyncAt: time.Now().Unix(),
		LastError:  cursorErr,
	})
	return nil
}

func (s *Syncer) syncFitnessAge(ctx context.Context, client *garmin.Client, date garmin.Date) (int, error) {
	fa, err := client.Health.FitnessAge(ctx, date)
	if err != nil {
		if errors.Is(err, garmin.ErrRateLimited) || errors.Is(err, garmin.ErrUnauthorized) {
			return 0, err
		}
		_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{Endpoint: "daily_fitness_age", LastSyncAt: time.Now().Unix(), LastError: err.Error()})
		return 0, err
	}
	if fa.FitnessAge <= 0 && fa.ChronologicalAge <= 0 {
		return 0, nil
	}
	calDate := fa.CalendarDate
	if calDate == "" {
		calDate = date.String()
	}
	if err := s.store.UpsertDailyFitnessAge(ctx, db.DailyFitnessAge{
		CalendarDate:     calDate,
		ChronologicalAge: fa.ChronologicalAge,
		FitnessAge:       fa.FitnessAge,
		AchievableAge:    fa.AchievableAge,
		RawJSON:          string(fa.Raw),
	}); err != nil {
		return 0, err
	}
	_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{
		Endpoint:         "daily_fitness_age",
		OldestSyncedDate: calDate,
		NewestSyncedDate: calDate,
		LastSyncAt:       time.Now().Unix(),
	})
	return 1, nil
}

func (s *Syncer) syncMaxMETChunk(ctx context.Context, client *garmin.Client, ch garmin.DateRange) (int, error) {
	items, err := client.Health.MaxMETRange(ctx, ch.Start, ch.End)
	if err != nil {
		if errors.Is(err, garmin.ErrRateLimited) || errors.Is(err, garmin.ErrUnauthorized) {
			return 0, err
		}
		_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{Endpoint: "daily_maxmet", LastSyncAt: time.Now().Unix(), LastError: err.Error()})
		return 0, nil
	}
	rows := make([]db.DailyMaxMET, 0, len(items))
	for _, it := range items {
		if it.CalendarDate == "" {
			continue
		}
		var vo2, mmet float64
		var fAge int
		if it.Generic != nil {
			vo2 = it.Generic.VO2MaxPrecise
			if vo2 == 0 {
				vo2 = it.Generic.VO2Max
			}
			mmet = it.Generic.MaxMET
			fAge = it.Generic.FitnessAge
		} else if it.Cycling != nil {
			vo2 = it.Cycling.VO2MaxPrecise
			if vo2 == 0 {
				vo2 = it.Cycling.VO2Max
			}
			mmet = it.Cycling.MaxMET
			fAge = it.Cycling.FitnessAge
		}
		rows = append(rows, db.DailyMaxMET{
			CalendarDate: it.CalendarDate,
			VO2Max:       vo2,
			MaxMET:       mmet,
			FitnessAge:   fAge,
			RawJSON:      string(it.Raw),
		})
	}
	if err := s.store.UpsertDailyMaxMET(ctx, rows); err != nil {
		return 0, err
	}
	_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{
		Endpoint:         "daily_maxmet",
		OldestSyncedDate: ch.Start.String(),
		NewestSyncedDate: ch.End.String(),
		LastSyncAt:       time.Now().Unix(),
	})
	return len(rows), nil
}

func (s *Syncer) syncBodyBatteryChunk(ctx context.Context, client *garmin.Client, ch garmin.DateRange) (int, error) {
	items, err := client.Wellness.BodyBatteryRange(ctx, ch.Start, ch.End, 24)
	if err != nil {
		if errors.Is(err, garmin.ErrRateLimited) || errors.Is(err, garmin.ErrUnauthorized) {
			return 0, err
		}
		_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{Endpoint: "daily_body_battery", LastSyncAt: time.Now().Unix(), LastError: err.Error()})
		return 0, nil
	}
	rows := make([]db.DailyBodyBattery, 0, len(items))
	for _, b := range items {
		d := b.Date
		if d == "" {
			d = b.CalendarDate
		}
		if d == "" {
			continue
		}
		rows = append(rows, db.DailyBodyBattery{
			CalendarDate: d,
			Charged:      b.Charged,
			Drained:      b.Drained,
			Highest:      b.Highest,
			Lowest:       b.Lowest,
			RawJSON:      string(b.Raw),
		})
	}
	if err := s.store.UpsertDailyBodyBattery(ctx, rows); err != nil {
		return 0, err
	}
	_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{
		Endpoint:         "daily_body_battery",
		OldestSyncedDate: ch.Start.String(),
		NewestSyncedDate: ch.End.String(),
		LastSyncAt:       time.Now().Unix(),
	})
	return len(rows), nil
}

func (s *Syncer) syncHydrationChunk(ctx context.Context, client *garmin.Client, ch garmin.DateRange) (int, error) {
	items, err := client.Wellness.HydrationRange(ctx, ch.Start, ch.End)
	if err != nil {
		if errors.Is(err, garmin.ErrRateLimited) || errors.Is(err, garmin.ErrUnauthorized) {
			return 0, err
		}
		_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{Endpoint: "daily_hydration", LastSyncAt: time.Now().Unix(), LastError: err.Error()})
		return 0, nil
	}
	rows := make([]db.DailyHydration, 0, len(items))
	for _, h := range items {
		if h.CalendarDate == "" {
			continue
		}
		rows = append(rows, db.DailyHydration{
			CalendarDate: h.CalendarDate,
			ValueML:      h.ValueInML,
			GoalML:       h.GoalInML,
			RawJSON:      string(h.Raw),
		})
	}
	if err := s.store.UpsertDailyHydration(ctx, rows); err != nil {
		return 0, err
	}
	_ = s.store.UpsertSyncCursor(ctx, db.SyncCursor{
		Endpoint:         "daily_hydration",
		OldestSyncedDate: ch.Start.String(),
		NewestSyncedDate: ch.End.String(),
		LastSyncAt:       time.Now().Unix(),
	})
	return len(rows), nil
}

func (s *Syncer) syncSpO2Dates(ctx context.Context, client *garmin.Client, dates []string) error {
	for _, dStr := range dates {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		d, err := garmin.ParseDate(dStr)
		if err != nil {
			s.addProgress(1, 0)
			continue
		}
		olderThan3Days := time.Since(d.Time()) > 72*time.Hour
		s.setPhase(fmt.Sprintf("Fetching SpO2 (%s)", dStr))
		sp, err := client.Wellness.SpO2Acclimation(ctx, d)
		if err != nil {
			if errors.Is(err, garmin.ErrRateLimited) || errors.Is(err, garmin.ErrUnauthorized) {
				return err
			}
			s.addProgress(1, 0)
			continue
		}
		raw := string(sp.Raw)
		if sp.AverageSpO2 == 0 && sp.LatestSpO2 == 0 {
			if olderThan3Days {
				raw = "{}"
			} else {
				raw = ""
			}
		}
		if raw != "" {
			_ = s.store.UpsertDailySpO2(ctx, db.DailySpO2{
				CalendarDate: dStr,
				AvgSpO2:      sp.AverageSpO2,
				LowestSpO2:   sp.LowestSpO2,
				LatestSpO2:   sp.LatestSpO2,
				AvgAltitude:  sp.AverageAltitude,
				RawJSON:      raw,
			})
		}
		if raw != "" && raw != "{}" {
			s.addProgress(1, 1)
		} else {
			s.addProgress(1, 0)
		}
	}
	return nil
}

// FetchNightIntraday fetches raw intraday HR (including previous evening), 5-min HRV, and detailed sleep for dateStr.
func (s *Syncer) FetchNightIntraday(ctx context.Context, dateStr string) error {
	client, _, err := s.BuildClient(ctx)
	if err != nil {
		return err
	}
	d, err := garmin.ParseDate(dateStr)
	if err != nil {
		return err
	}
	prevStr := d.AddDays(-1).String()
	needPrevHR := s.missingRaw(ctx, s.store.GetIntradayHR, prevStr)
	needHR := s.missingRaw(ctx, s.store.GetIntradayHR, dateStr)
	needHRV := s.missingRaw(ctx, s.store.GetIntradayHRV, dateStr)
	needSleep := s.missingRaw(ctx, s.store.GetIntradaySleep, dateStr)

	if needPrevHR {
		if err := s.fetchDayIntraday(ctx, client, prevStr, true, false, false, false); err != nil {
			return err
		}
	}
	return s.fetchDayIntraday(ctx, client, dateStr, needHR, needHRV, needSleep, false)
}

func (s *Syncer) missingRaw(ctx context.Context, getter func(context.Context, string) (string, error), dateStr string) bool {
	raw, err := getter(ctx, dateStr)
	return errors.Is(err, sql.ErrNoRows) || raw == "" || raw == "{}"
}

func (s *Syncer) fetchDayIntraday(ctx context.Context, client *garmin.Client, dStr string, wantHR, wantHRV, wantSleep, trackProgress bool) error {
	d, err := garmin.ParseDate(dStr)
	if err != nil {
		return nil
	}
	olderThan3Days := time.Since(d.Time()) > 72*time.Hour

	if wantHR {
		if trackProgress {
			s.setPhase(fmt.Sprintf("Fetching 24h HR (%s)", dStr))
		}
		dhr, err := client.Wellness.DailyHeartRate(ctx, d)
		if err != nil {
			if errors.Is(err, garmin.ErrRateLimited) || errors.Is(err, garmin.ErrUnauthorized) {
				return err
			}
			if trackProgress {
				s.addProgress(1, 0)
			}
		} else {
			avg := computeAvgHR(dhr.HeartRateValues)
			raw := string(dhr.Raw)
			if len(dhr.HeartRateValues) == 0 {
				if olderThan3Days {
					raw = "{}"
				} else {
					raw = ""
				}
			}
			if raw != "" {
				_ = s.store.UpsertIntradayHR(ctx, dStr, avg, raw)
			}
			if avg > 0 {
				_ = s.store.UpdateDailyAvgHR(ctx, dStr, avg)
			}
			if trackProgress {
				if raw != "" && raw != "{}" {
					s.addProgress(1, 1)
				} else {
					s.addProgress(1, 0)
				}
			}
		}
	}

	if wantHRV {
		if trackProgress {
			s.setPhase(fmt.Sprintf("Fetching 5-min HRV (%s)", dStr))
		}
		hrvDay, err := client.Health.HRV(ctx, d)
		if err != nil {
			if errors.Is(err, garmin.ErrRateLimited) || errors.Is(err, garmin.ErrUnauthorized) {
				return err
			}
			if trackProgress {
				s.addProgress(1, 0)
			}
		} else {
			raw := string(hrvDay.Raw)
			if len(hrvDay.HRVReadings) == 0 && len(raw) <= 2 {
				if olderThan3Days {
					raw = "{}"
				} else {
					raw = ""
				}
			}
			if raw != "" {
				_ = s.store.UpsertIntradayHRV(ctx, dStr, raw)
			}
			if trackProgress {
				if raw != "" && raw != "{}" {
					s.addProgress(1, 1)
				} else {
					s.addProgress(1, 0)
				}
			}
		}
	}

	if wantSleep {
		if trackProgress {
			s.setPhase(fmt.Sprintf("Fetching raw sleep epochs (%s)", dStr))
		}
		slp, err := client.Health.DailySleep(ctx, d)
		if err != nil {
			if errors.Is(err, garmin.ErrRateLimited) || errors.Is(err, garmin.ErrUnauthorized) {
				return err
			}
			if trackProgress {
				s.addProgress(1, 0)
			}
		} else {
			raw := string(slp.Raw)
			if slp.DailySleepDTO.SleepTimeSeconds == 0 && len(raw) <= 2 {
				if olderThan3Days {
					raw = "{}"
				} else {
					raw = ""
				}
			}
			if raw != "" {
				_ = s.store.UpsertIntradaySleep(ctx, dStr, raw)
			}
			if trackProgress {
				if raw != "" && raw != "{}" {
					s.addProgress(1, 1)
				} else {
					s.addProgress(1, 0)
				}
			}
		}
	}
	return nil
}

func toSet(items []string) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, s := range items {
		out[s] = true
	}
	return out
}

func (s *Syncer) syncAvgHRDates(ctx context.Context, client *garmin.Client, dates []string) error {
	for _, dStr := range dates {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.fetchDayIntraday(ctx, client, dStr, true, false, false, true); err != nil {
			return err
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
	return s.fetchAndStoreFITStream(ctx, client, activityID)
}

func (s *Syncer) fetchAndStoreFITWithClient(ctx context.Context, client *garmin.Client, activityID int64) error {
	_, err := s.fetchAndStoreFITStream(ctx, client, activityID)
	return err
}

func (s *Syncer) fetchAndStoreFITStream(ctx context.Context, client *garmin.Client, activityID int64) (db.ActivityStream, error) {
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
