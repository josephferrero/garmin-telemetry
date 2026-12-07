package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// AuthState stores the single-user encrypted Garmin API key, cached JWT, and mode.
type AuthState struct {
	Region         string
	APIKeyEnc      []byte
	APIKeyHash     string
	AccessTokenEnc []byte
	AccessTokenExp int64
	DemoMode       bool
	CreatedAt      int64
	UpdatedAt      int64
}

// DailySummary represents a day's wellness summary.
type DailySummary struct {
	CalendarDate         string
	RestingHR            int
	MinHR                int
	MaxHR                int
	AvgHR                float64
	AvgStress            int
	MaxStress            int
	BodyBatteryHigh      int
	BodyBatteryLow       int
	BodyBatteryCharged   int
	BodyBatteryDrained   int
	Steps                int
	ModerateIntensityMin int
	VigorousIntensityMin int
	RawJSON              string
}

// DailyHRV represents a night's HRV summary.
type DailyHRV struct {
	CalendarDate string
	LastNightAvg float64
	WeeklyAvg    float64
	Status       string
	BaselineLow  float64
	BaselineHigh float64
	RawJSON      string
}

// DailySleep represents a night's sleep summary.
type DailySleep struct {
	CalendarDate      string
	SleepStartLocalMS int64
	SleepEndLocalMS   int64
	SleepSeconds      int
	DeepSeconds       int
	LightSeconds      int
	REMSeconds        int
	AwakeSeconds      int
	AvgOvernightHR    float64
	AvgRespiration    float64
	RawJSON           string
}

// Activity represents a recorded Garmin activity.
type Activity struct {
	ActivityID     int64
	ActivityName   string
	ActivityType   string
	StartTimeLocal string
	CalendarDate   string
	DurationSec    float64
	DistanceM      float64
	ElevationGainM float64
	AvgHR          float64
	MaxHR          float64
	Calories       float64
	TRIMPLoad      float64
	HRZ1Sec        float64
	HRZ2Sec        float64
	HRZ3Sec        float64
	HRZ4Sec        float64
	HRZ5Sec        float64
	HasGPS         bool
	FITFetched     bool
	RawJSON        string
}

// ActivityStream holds downsampled telemetry points and laps from a FIT file.
type ActivityStream struct {
	ActivityID   int64
	PointsJSON   string
	LapsJSON     string
	HRRecovery1m float64
	FetchedAt    int64
}

// DailyWeight holds a daily weight entry.
type DailyWeight struct {
	CalendarDate string
	WeightKG     float64
	BodyFatPct   float64
	RawJSON      string
}

// UserBiometrics holds HR max, resting HR fallback, and zone configuration.
type UserBiometrics struct {
	MaxHR             int
	RestingHRFallback int
	HRZonesJSON       string
	UpdatedAt         int64
}

// SyncCursor tracks sync progress for an endpoint group.
type SyncCursor struct {
	Endpoint         string
	OldestSyncedDate string
	NewestSyncedDate string
	LastSyncAt       int64
	LastError        string
}

// CoverageStats summarizes stored row counts and date spans.
type CoverageStats struct {
	SummaryDays       int
	HRVDays           int
	SleepDays         int
	Activities        int
	FITStreams        int
	WeightDays        int
	IntradayHRDays    int
	IntradayHRVDays   int
	IntradaySleepDays int
	MaxMETDays        int
	FitnessAgeDays    int
	SpO2Days          int
	BodyBatteryDays   int
	HydrationDays     int
	EarliestDate      string
	LatestDate        string
}

// DailyMaxMET holds VO2 max / Max MET metrics.
type DailyMaxMET struct {
	CalendarDate string
	VO2Max       float64
	MaxMET       float64
	FitnessAge   int
	RawJSON      string
}

// DailyFitnessAge holds Garmin fitness age metrics.
type DailyFitnessAge struct {
	CalendarDate     string
	ChronologicalAge float64
	FitnessAge       float64
	AchievableAge    float64
	RawJSON          string
}

// DailySpO2 holds daily pulse oximetry metrics.
type DailySpO2 struct {
	CalendarDate string
	AvgSpO2      float64
	LowestSpO2   float64
	LatestSpO2   float64
	AvgAltitude  float64
	RawJSON      string
}

// DailyBodyBattery holds daily Body Battery report totals.
type DailyBodyBattery struct {
	CalendarDate string
	Charged      int
	Drained      int
	Highest      int
	Lowest       int
	RawJSON      string
}

// DailyHydration holds daily hydration intake metrics.
type DailyHydration struct {
	CalendarDate string
	ValueML      float64
	GoalML       float64
	RawJSON      string
}

// IntradayRawRow holds a calendar date and its raw intraday JSON payload.
type IntradayRawRow struct {
	CalendarDate string
	RawJSON      string
}

// GetAuthState returns the configured single-user auth state, or sql.ErrNoRows if uninitialized.
func (s *Store) GetAuthState(ctx context.Context) (AuthState, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT region, api_key_enc, api_key_hash, access_token_enc, access_token_exp, demo_mode, created_at, updated_at
		FROM auth_state WHERE id = 1`)
	var a AuthState
	var demo int
	err := row.Scan(&a.Region, &a.APIKeyEnc, &a.APIKeyHash, &a.AccessTokenEnc, &a.AccessTokenExp, &demo, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return AuthState{}, err
	}
	a.DemoMode = demo == 1
	return a, nil
}

// UpsertAuthState saves or updates the single-user auth state.
func (s *Store) UpsertAuthState(ctx context.Context, a AuthState) error {
	now := time.Now().Unix()
	if a.CreatedAt == 0 {
		a.CreatedAt = now
	}
	a.UpdatedAt = now
	demo := 0
	if a.DemoMode {
		demo = 1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO auth_state (id, region, api_key_enc, api_key_hash, access_token_enc, access_token_exp, demo_mode, created_at, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			region = excluded.region,
			api_key_enc = excluded.api_key_enc,
			api_key_hash = excluded.api_key_hash,
			access_token_enc = excluded.access_token_enc,
			access_token_exp = excluded.access_token_exp,
			demo_mode = excluded.demo_mode,
			updated_at = excluded.updated_at`,
		a.Region, a.APIKeyEnc, a.APIKeyHash, a.AccessTokenEnc, a.AccessTokenExp, demo, a.CreatedAt, a.UpdatedAt)
	return err
}

// UpdateAccessToken updates only the cached encrypted JWT and expiration.
func (s *Store) UpdateAccessToken(ctx context.Context, tokenEnc []byte, exp int64) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE auth_state SET access_token_enc = ?, access_token_exp = ?, updated_at = ? WHERE id = 1`,
		tokenEnc, exp, time.Now().Unix())
	return err
}

// CreateSession inserts a hashed session token with an expiration unix timestamp.
func (s *Store) CreateSession(ctx context.Context, tokenHash string, expiresAt int64) error {
	now := time.Now().Unix()
	_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, now)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sessions (token_hash, expires_at, created_at) VALUES (?, ?, ?)`,
		tokenHash, expiresAt, now)
	return err
}

// ValidSession reports whether tokenHash maps to an unexpired session.
func (s *Store) ValidSession(ctx context.Context, tokenHash string) bool {
	var exp int64
	err := s.db.QueryRowContext(ctx, `SELECT expires_at FROM sessions WHERE token_hash = ?`, tokenHash).Scan(&exp)
	if err != nil {
		return false
	}
	return exp > time.Now().Unix()
}

// DeleteSession removes a session token.
func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// PurgeKeyAndSessions removes auth credentials and sessions while preserving synced telemetry data.
func (s *Store) PurgeKeyAndSessions(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM auth_state`); err != nil {
		return err
	}
	return tx.Commit()
}

// ResetAllData wipes all synced telemetry, activities, cursors, biometrics, auth, and sessions.
func (s *Store) ResetAllData(ctx context.Context) error {
	tables := []string{
		"sessions", "auth_state", "sync_cursors", "activity_streams",
		"activities", "daily_summaries", "daily_hrv", "daily_sleep",
		"daily_weight", "daily_intraday_hr", "daily_intraday_hrv",
		"daily_intraday_sleep", "daily_maxmet", "daily_fitness_age",
		"daily_spo2", "daily_body_battery", "daily_hydration", "user_biometrics",
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, tbl := range tables {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+tbl); err != nil {
			return fmt.Errorf("clear %s: %w", tbl, err)
		}
	}
	return tx.Commit()
}

// GetBiometrics returns user biometrics or sensible defaults if unset.
func (s *Store) GetBiometrics(ctx context.Context) (UserBiometrics, error) {
	var b UserBiometrics
	err := s.db.QueryRowContext(ctx, `
		SELECT max_hr, resting_hr_fallback, hr_zones_json, updated_at FROM user_biometrics WHERE id = 1`,
	).Scan(&b.MaxHR, &b.RestingHRFallback, &b.HRZonesJSON, &b.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return UserBiometrics{MaxHR: 185, RestingHRFallback: 55, HRZonesJSON: "[]"}, nil
	}
	return b, err
}

// UpsertBiometrics saves user HR max, resting HR fallback, and zone JSON.
func (s *Store) UpsertBiometrics(ctx context.Context, b UserBiometrics) error {
	if b.MaxHR <= 0 {
		b.MaxHR = 185
	}
	if b.RestingHRFallback <= 0 {
		b.RestingHRFallback = 55
	}
	if b.HRZonesJSON == "" {
		b.HRZonesJSON = "[]"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO user_biometrics (id, max_hr, resting_hr_fallback, hr_zones_json, updated_at)
		VALUES (1, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			max_hr = excluded.max_hr,
			resting_hr_fallback = excluded.resting_hr_fallback,
			hr_zones_json = excluded.hr_zones_json,
			updated_at = excluded.updated_at`,
		b.MaxHR, b.RestingHRFallback, b.HRZonesJSON, time.Now().Unix())
	return err
}

// UpsertDailySummaries batch-upserts daily summary rows inside a transaction.
func (s *Store) UpsertDailySummaries(ctx context.Context, rows []DailySummary) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO daily_summaries (
			calendar_date, resting_hr, min_hr, max_hr, avg_hr, avg_stress, max_stress,
			body_battery_high, body_battery_low, body_battery_charged, body_battery_drained,
			steps, moderate_intensity_min, vigorous_intensity_min, raw_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(calendar_date) DO UPDATE SET
			resting_hr = excluded.resting_hr,
			min_hr = excluded.min_hr,
			max_hr = excluded.max_hr,
			avg_hr = CASE WHEN excluded.avg_hr > 0 THEN excluded.avg_hr ELSE daily_summaries.avg_hr END,
			avg_stress = excluded.avg_stress,
			max_stress = excluded.max_stress,
			body_battery_high = excluded.body_battery_high,
			body_battery_low = excluded.body_battery_low,
			body_battery_charged = excluded.body_battery_charged,
			body_battery_drained = excluded.body_battery_drained,
			steps = excluded.steps,
			moderate_intensity_min = excluded.moderate_intensity_min,
			vigorous_intensity_min = excluded.vigorous_intensity_min,
			raw_json = excluded.raw_json`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, r := range rows {
		if _, err := stmt.ExecContext(ctx,
			r.CalendarDate, r.RestingHR, r.MinHR, r.MaxHR, r.AvgHR, r.AvgStress, r.MaxStress,
			r.BodyBatteryHigh, r.BodyBatteryLow, r.BodyBatteryCharged, r.BodyBatteryDrained,
			r.Steps, r.ModerateIntensityMin, r.VigorousIntensityMin, r.RawJSON,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpdateDailyAvgHR updates the 24h average heart rate for a calendar date.
func (s *Store) UpdateDailyAvgHR(ctx context.Context, calendarDate string, avgHR float64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE daily_summaries SET avg_hr = ? WHERE calendar_date = ?`, avgHR, calendarDate)
	return err
}

// ListDatesMissingAvgHR returns calendar_dates in [from, to] ordered newest first where avg_hr <= 0
// and not yet checked in daily_intraday_hr.
func (s *Store) ListDatesMissingAvgHR(ctx context.Context, from, to string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.calendar_date FROM daily_summaries s
		LEFT JOIN daily_intraday_hr h ON h.calendar_date = s.calendar_date
		WHERE h.calendar_date IS NULL
		  AND s.avg_hr <= 0 AND (s.resting_hr > 0 OR s.min_hr > 0 OR s.max_hr > 0)
		  AND (? = '' OR s.calendar_date >= ?) AND (? = '' OR s.calendar_date <= ?)
		ORDER BY s.calendar_date DESC`, from, from, to, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// UpsertDailyHRV batch-upserts HRV rows inside a transaction.
func (s *Store) UpsertDailyHRV(ctx context.Context, rows []DailyHRV) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO daily_hrv (calendar_date, last_night_avg, weekly_avg, status, baseline_low, baseline_high, raw_json)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(calendar_date) DO UPDATE SET
			last_night_avg = excluded.last_night_avg,
			weekly_avg = excluded.weekly_avg,
			status = excluded.status,
			baseline_low = excluded.baseline_low,
			baseline_high = excluded.baseline_high,
			raw_json = excluded.raw_json`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, r := range rows {
		if _, err := stmt.ExecContext(ctx,
			r.CalendarDate, r.LastNightAvg, r.WeeklyAvg, r.Status, r.BaselineLow, r.BaselineHigh, r.RawJSON,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpsertDailySleep batch-upserts sleep rows inside a transaction.
func (s *Store) UpsertDailySleep(ctx context.Context, rows []DailySleep) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO daily_sleep (
			calendar_date, sleep_start_local_ms, sleep_end_local_ms, sleep_seconds,
			deep_seconds, light_seconds, rem_seconds, awake_seconds,
			avg_overnight_hr, avg_respiration, raw_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(calendar_date) DO UPDATE SET
			sleep_start_local_ms = excluded.sleep_start_local_ms,
			sleep_end_local_ms = excluded.sleep_end_local_ms,
			sleep_seconds = excluded.sleep_seconds,
			deep_seconds = excluded.deep_seconds,
			light_seconds = excluded.light_seconds,
			rem_seconds = excluded.rem_seconds,
			awake_seconds = excluded.awake_seconds,
			avg_overnight_hr = excluded.avg_overnight_hr,
			avg_respiration = excluded.avg_respiration,
			raw_json = excluded.raw_json`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, r := range rows {
		if _, err := stmt.ExecContext(ctx,
			r.CalendarDate, r.SleepStartLocalMS, r.SleepEndLocalMS, r.SleepSeconds,
			r.DeepSeconds, r.LightSeconds, r.REMSeconds, r.AwakeSeconds,
			r.AvgOvernightHR, r.AvgRespiration, r.RawJSON,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpsertActivities batch-upserts activity rows, preserving existing fit_fetched status when true.
func (s *Store) UpsertActivities(ctx context.Context, rows []Activity) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO activities (
			activity_id, activity_name, activity_type, start_time_local, calendar_date,
			duration_sec, distance_m, elevation_gain_m, avg_hr, max_hr, calories, trimp_load,
			hr_z1_sec, hr_z2_sec, hr_z3_sec, hr_z4_sec, hr_z5_sec, has_gps, fit_fetched, raw_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(activity_id) DO UPDATE SET
			activity_name = excluded.activity_name,
			activity_type = excluded.activity_type,
			start_time_local = excluded.start_time_local,
			calendar_date = excluded.calendar_date,
			duration_sec = excluded.duration_sec,
			distance_m = excluded.distance_m,
			elevation_gain_m = excluded.elevation_gain_m,
			avg_hr = excluded.avg_hr,
			max_hr = excluded.max_hr,
			calories = excluded.calories,
			trimp_load = CASE WHEN activities.fit_fetched = 1 THEN activities.trimp_load ELSE excluded.trimp_load END,
			hr_z1_sec = CASE WHEN activities.fit_fetched = 1 THEN activities.hr_z1_sec ELSE excluded.hr_z1_sec END,
			hr_z2_sec = CASE WHEN activities.fit_fetched = 1 THEN activities.hr_z2_sec ELSE excluded.hr_z2_sec END,
			hr_z3_sec = CASE WHEN activities.fit_fetched = 1 THEN activities.hr_z3_sec ELSE excluded.hr_z3_sec END,
			hr_z4_sec = CASE WHEN activities.fit_fetched = 1 THEN activities.hr_z4_sec ELSE excluded.hr_z4_sec END,
			hr_z5_sec = CASE WHEN activities.fit_fetched = 1 THEN activities.hr_z5_sec ELSE excluded.hr_z5_sec END,
			has_gps = MAX(activities.has_gps, excluded.has_gps),
			fit_fetched = MAX(activities.fit_fetched, excluded.fit_fetched),
			raw_json = excluded.raw_json`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, a := range rows {
		hasGPS, fitFetched := 0, 0
		if a.HasGPS {
			hasGPS = 1
		}
		if a.FITFetched {
			fitFetched = 1
		}
		if _, err := stmt.ExecContext(ctx,
			a.ActivityID, a.ActivityName, a.ActivityType, a.StartTimeLocal, a.CalendarDate,
			a.DurationSec, a.DistanceM, a.ElevationGainM, a.AvgHR, a.MaxHR, a.Calories, a.TRIMPLoad,
			a.HRZ1Sec, a.HRZ2Sec, a.HRZ3Sec, a.HRZ4Sec, a.HRZ5Sec, hasGPS, fitFetched, a.RawJSON,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SaveActivityStream stores parsed FIT stream points and updates the activity's zone/TRIMP totals.
func (s *Store) SaveActivityStream(ctx context.Context, st ActivityStream, z1, z2, z3, z4, z5, trimp float64, hasGPS bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO activity_streams (activity_id, points_json, laps_json, hr_recovery_1min, fetched_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(activity_id) DO UPDATE SET
			points_json = excluded.points_json,
			laps_json = excluded.laps_json,
			hr_recovery_1min = excluded.hr_recovery_1min,
			fetched_at = excluded.fetched_at`,
		st.ActivityID, st.PointsJSON, st.LapsJSON, st.HRRecovery1m, st.FetchedAt,
	); err != nil {
		return err
	}

	gpsInt := 0
	if hasGPS {
		gpsInt = 1
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE activities SET
			hr_z1_sec = ?, hr_z2_sec = ?, hr_z3_sec = ?, hr_z4_sec = ?, hr_z5_sec = ?,
			trimp_load = CASE WHEN ? > 0 THEN ? ELSE trimp_load END,
			has_gps = MAX(has_gps, ?),
			fit_fetched = 1
		WHERE activity_id = ?`,
		z1, z2, z3, z4, z5, trimp, trimp, gpsInt, st.ActivityID,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// UpsertDailyWeight batch-upserts weight rows.
func (s *Store) UpsertDailyWeight(ctx context.Context, rows []DailyWeight) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO daily_weight (calendar_date, weight_kg, body_fat_pct, raw_json)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(calendar_date) DO UPDATE SET
			weight_kg = excluded.weight_kg,
			body_fat_pct = excluded.body_fat_pct,
			raw_json = excluded.raw_json`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, r := range rows {
		if _, err := stmt.ExecContext(ctx, r.CalendarDate, r.WeightKG, r.BodyFatPct, r.RawJSON); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListDailySummaries returns daily summaries ordered ascending by calendar_date within [from, to].
func (s *Store) ListDailySummaries(ctx context.Context, from, to string) ([]DailySummary, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT calendar_date, resting_hr, min_hr, max_hr, avg_hr, avg_stress, max_stress,
		       body_battery_high, body_battery_low, body_battery_charged, body_battery_drained,
		       steps, moderate_intensity_min, vigorous_intensity_min, raw_json
		FROM daily_summaries
		WHERE (? = '' OR calendar_date >= ?) AND (? = '' OR calendar_date <= ?)
		ORDER BY calendar_date ASC`, from, from, to, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DailySummary
	for rows.Next() {
		var r DailySummary
		if err := rows.Scan(
			&r.CalendarDate, &r.RestingHR, &r.MinHR, &r.MaxHR, &r.AvgHR, &r.AvgStress, &r.MaxStress,
			&r.BodyBatteryHigh, &r.BodyBatteryLow, &r.BodyBatteryCharged, &r.BodyBatteryDrained,
			&r.Steps, &r.ModerateIntensityMin, &r.VigorousIntensityMin, &r.RawJSON,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListDailyHRV returns HRV summaries ordered ascending by calendar_date within [from, to].
func (s *Store) ListDailyHRV(ctx context.Context, from, to string) ([]DailyHRV, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT calendar_date, last_night_avg, weekly_avg, status, baseline_low, baseline_high, raw_json
		FROM daily_hrv
		WHERE (? = '' OR calendar_date >= ?) AND (? = '' OR calendar_date <= ?)
		ORDER BY calendar_date ASC`, from, from, to, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DailyHRV
	for rows.Next() {
		var r DailyHRV
		if err := rows.Scan(&r.CalendarDate, &r.LastNightAvg, &r.WeeklyAvg, &r.Status, &r.BaselineLow, &r.BaselineHigh, &r.RawJSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListDailySleep returns sleep summaries ordered ascending by calendar_date within [from, to].
func (s *Store) ListDailySleep(ctx context.Context, from, to string) ([]DailySleep, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT calendar_date, sleep_start_local_ms, sleep_end_local_ms, sleep_seconds,
		       deep_seconds, light_seconds, rem_seconds, awake_seconds,
		       avg_overnight_hr, avg_respiration, raw_json
		FROM daily_sleep
		WHERE (? = '' OR calendar_date >= ?) AND (? = '' OR calendar_date <= ?)
		ORDER BY calendar_date ASC`, from, from, to, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DailySleep
	for rows.Next() {
		var r DailySleep
		if err := rows.Scan(
			&r.CalendarDate, &r.SleepStartLocalMS, &r.SleepEndLocalMS, &r.SleepSeconds,
			&r.DeepSeconds, &r.LightSeconds, &r.REMSeconds, &r.AwakeSeconds,
			&r.AvgOvernightHR, &r.AvgRespiration, &r.RawJSON,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListActivities returns activities ordered descending by start_time_local within optional [from, to] and sport filter.
func (s *Store) ListActivities(ctx context.Context, from, to, sportFilter string) ([]Activity, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT activity_id, activity_name, activity_type, start_time_local, calendar_date,
		       duration_sec, distance_m, elevation_gain_m, avg_hr, max_hr, calories, trimp_load,
		       hr_z1_sec, hr_z2_sec, hr_z3_sec, hr_z4_sec, hr_z5_sec, has_gps, fit_fetched, raw_json
		FROM activities
		WHERE (? = '' OR calendar_date >= ?)
		  AND (? = '' OR calendar_date <= ?)
		  AND (? = '' OR LOWER(activity_type) LIKE '%' || LOWER(?) || '%')
		ORDER BY start_time_local DESC`,
		from, from, to, to, sportFilter, sportFilter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Activity
	for rows.Next() {
		a, err := scanActivity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetActivity returns a single activity by ID.
func (s *Store) GetActivity(ctx context.Context, id int64) (Activity, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT activity_id, activity_name, activity_type, start_time_local, calendar_date,
		       duration_sec, distance_m, elevation_gain_m, avg_hr, max_hr, calories, trimp_load,
		       hr_z1_sec, hr_z2_sec, hr_z3_sec, hr_z4_sec, hr_z5_sec, has_gps, fit_fetched, raw_json
		FROM activities WHERE activity_id = ?`, id)
	return scanActivity(row)
}

type scannable interface {
	Scan(dest ...any) error
}

func scanActivity(r scannable) (Activity, error) {
	var a Activity
	var gps, fit int
	err := r.Scan(
		&a.ActivityID, &a.ActivityName, &a.ActivityType, &a.StartTimeLocal, &a.CalendarDate,
		&a.DurationSec, &a.DistanceM, &a.ElevationGainM, &a.AvgHR, &a.MaxHR, &a.Calories, &a.TRIMPLoad,
		&a.HRZ1Sec, &a.HRZ2Sec, &a.HRZ3Sec, &a.HRZ4Sec, &a.HRZ5Sec, &gps, &fit, &a.RawJSON,
	)
	if err != nil {
		return Activity{}, err
	}
	a.HasGPS = gps == 1
	a.FITFetched = fit == 1
	return a, nil
}

// GetActivityStream returns cached FIT telemetry for activityID, or sql.ErrNoRows if not fetched yet.
func (s *Store) GetActivityStream(ctx context.Context, activityID int64) (ActivityStream, error) {
	var st ActivityStream
	err := s.db.QueryRowContext(ctx, `
		SELECT activity_id, points_json, laps_json, hr_recovery_1min, fetched_at
		FROM activity_streams WHERE activity_id = ?`, activityID,
	).Scan(&st.ActivityID, &st.PointsJSON, &st.LapsJSON, &st.HRRecovery1m, &st.FetchedAt)
	return st, err
}

// UpsertSyncCursor updates the sync cursor for an endpoint.
func (s *Store) UpsertSyncCursor(ctx context.Context, c SyncCursor) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sync_cursors (endpoint, oldest_synced_date, newest_synced_date, last_sync_at, last_error)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(endpoint) DO UPDATE SET
			oldest_synced_date = CASE
				WHEN sync_cursors.oldest_synced_date = '' THEN excluded.oldest_synced_date
				WHEN excluded.oldest_synced_date != '' AND excluded.oldest_synced_date < sync_cursors.oldest_synced_date THEN excluded.oldest_synced_date
				ELSE sync_cursors.oldest_synced_date
			END,
			newest_synced_date = CASE
				WHEN sync_cursors.newest_synced_date = '' THEN excluded.newest_synced_date
				WHEN excluded.newest_synced_date > sync_cursors.newest_synced_date THEN excluded.newest_synced_date
				ELSE sync_cursors.newest_synced_date
			END,
			last_sync_at = excluded.last_sync_at,
			last_error = excluded.last_error`,
		c.Endpoint, c.OldestSyncedDate, c.NewestSyncedDate, c.LastSyncAt, c.LastError)
	return err
}

// ListSyncCursors returns all endpoint sync cursors.
func (s *Store) ListSyncCursors(ctx context.Context) ([]SyncCursor, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT endpoint, oldest_synced_date, newest_synced_date, last_sync_at, last_error
		FROM sync_cursors ORDER BY endpoint ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SyncCursor
	for rows.Next() {
		var c SyncCursor
		if err := rows.Scan(&c.Endpoint, &c.OldestSyncedDate, &c.NewestSyncedDate, &c.LastSyncAt, &c.LastError); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetCoverageStats returns row counts and earliest/latest synced dates.
func (s *Store) GetCoverageStats(ctx context.Context) (CoverageStats, error) {
	var cs CoverageStats
	queries := []struct {
		sql string
		dst *int
	}{
		{"SELECT COUNT(*) FROM daily_summaries", &cs.SummaryDays},
		{"SELECT COUNT(*) FROM daily_hrv", &cs.HRVDays},
		{"SELECT COUNT(*) FROM daily_sleep", &cs.SleepDays},
		{"SELECT COUNT(*) FROM activities", &cs.Activities},
		{"SELECT COUNT(*) FROM activity_streams", &cs.FITStreams},
		{"SELECT COUNT(*) FROM daily_weight", &cs.WeightDays},
		{"SELECT COUNT(*) FROM daily_intraday_hr WHERE raw_json != '{}'", &cs.IntradayHRDays},
		{"SELECT COUNT(*) FROM daily_intraday_hrv WHERE raw_json != '{}'", &cs.IntradayHRVDays},
		{"SELECT COUNT(*) FROM daily_intraday_sleep WHERE raw_json != '{}'", &cs.IntradaySleepDays},
		{"SELECT COUNT(*) FROM daily_maxmet", &cs.MaxMETDays},
		{"SELECT COUNT(*) FROM daily_fitness_age", &cs.FitnessAgeDays},
		{"SELECT COUNT(*) FROM daily_spo2 WHERE raw_json != '{}'", &cs.SpO2Days},
		{"SELECT COUNT(*) FROM daily_body_battery", &cs.BodyBatteryDays},
		{"SELECT COUNT(*) FROM daily_hydration", &cs.HydrationDays},
	}
	for _, q := range queries {
		if err := s.db.QueryRowContext(ctx, q.sql).Scan(q.dst); err != nil {
			return CoverageStats{}, err
		}
	}
	_ = s.db.QueryRowContext(ctx, `
		SELECT COALESCE(MIN(calendar_date), ''), COALESCE(MAX(calendar_date), '')
		FROM daily_summaries`).Scan(&cs.EarliestDate, &cs.LatestDate)
	return cs, nil
}

// UpsertIntradayHR saves raw continuous daily heart rate JSON and computed avg_hr.
func (s *Store) UpsertIntradayHR(ctx context.Context, date string, avgHR float64, rawJSON string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO daily_intraday_hr (calendar_date, avg_hr, raw_json, fetched_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(calendar_date) DO UPDATE SET
			avg_hr = excluded.avg_hr,
			raw_json = excluded.raw_json,
			fetched_at = excluded.fetched_at`,
		date, avgHR, rawJSON, time.Now().Unix())
	return err
}

// UpsertIntradayHRV saves raw 5-minute overnight HRV JSON for a calendar date.
func (s *Store) UpsertIntradayHRV(ctx context.Context, date, rawJSON string) error {
	return s.upsertIntradayTable(ctx, "daily_intraday_hrv", date, rawJSON)
}

// UpsertIntradaySleep saves raw minute-level daily sleep JSON for a calendar date.
func (s *Store) UpsertIntradaySleep(ctx context.Context, date, rawJSON string) error {
	return s.upsertIntradayTable(ctx, "daily_intraday_sleep", date, rawJSON)
}

func (s *Store) upsertIntradayTable(ctx context.Context, table, date, rawJSON string) error {
	_, err := s.db.ExecContext(ctx, fmt.Sprintf(`
		INSERT INTO %s (calendar_date, raw_json, fetched_at)
		VALUES (?, ?, ?)
		ON CONFLICT(calendar_date) DO UPDATE SET
			raw_json = excluded.raw_json,
			fetched_at = excluded.fetched_at`, table),
		date, rawJSON, time.Now().Unix())
	return err
}

// GetIntradayHR returns raw continuous HR JSON for date, or sql.ErrNoRows if not fetched.
func (s *Store) GetIntradayHR(ctx context.Context, date string) (string, error) {
	return s.getIntradayTable(ctx, "daily_intraday_hr", date)
}

// GetIntradayHRV returns raw 5-min HRV JSON for date, or sql.ErrNoRows if not fetched.
func (s *Store) GetIntradayHRV(ctx context.Context, date string) (string, error) {
	return s.getIntradayTable(ctx, "daily_intraday_hrv", date)
}

// GetIntradaySleep returns raw detailed sleep JSON for date, or sql.ErrNoRows if not fetched.
func (s *Store) GetIntradaySleep(ctx context.Context, date string) (string, error) {
	return s.getIntradayTable(ctx, "daily_intraday_sleep", date)
}

func (s *Store) getIntradayTable(ctx context.Context, table, date string) (string, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT raw_json FROM %s WHERE calendar_date = ?`, table), date).Scan(&raw)
	return raw, err
}

// ListDatesMissingIntradayHR returns summary dates in [from, to] not yet in daily_intraday_hr, newest first.
func (s *Store) ListDatesMissingIntradayHR(ctx context.Context, from, to string) ([]string, error) {
	return s.listMissingIntraday(ctx, "daily_summaries", "daily_intraday_hr", from, to)
}

// ListDatesMissingIntradayHRV returns HRV dates in [from, to] not yet in daily_intraday_hrv, newest first.
func (s *Store) ListDatesMissingIntradayHRV(ctx context.Context, from, to string) ([]string, error) {
	return s.listMissingIntraday(ctx, "daily_hrv", "daily_intraday_hrv", from, to)
}

// ListDatesMissingIntradaySleep returns sleep dates in [from, to] not yet in daily_intraday_sleep, newest first.
func (s *Store) ListDatesMissingIntradaySleep(ctx context.Context, from, to string) ([]string, error) {
	return s.listMissingIntraday(ctx, "daily_sleep", "daily_intraday_sleep", from, to)
}

func (s *Store) listMissingIntraday(ctx context.Context, srcTable, dstTable, from, to string) ([]string, error) {
	q := fmt.Sprintf(`
		SELECT s.calendar_date FROM %s s
		LEFT JOIN %s d ON d.calendar_date = s.calendar_date
		WHERE d.calendar_date IS NULL
		  AND (? = '' OR s.calendar_date >= ?) AND (? = '' OR s.calendar_date <= ?)
		ORDER BY s.calendar_date DESC`, srcTable, dstTable)
	rows, err := s.db.QueryContext(ctx, q, from, from, to, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ListIntradayHRVDates returns a set of dates that have non-empty raw 5-min HRV or 2-min HR data.
func (s *Store) ListIntradayHRVDates(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT calendar_date FROM daily_intraday_hrv WHERE raw_json != '{}'
		UNION
		SELECT calendar_date FROM daily_intraday_hr WHERE raw_json != '{}'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]bool)
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out[d] = true
	}
	return out, rows.Err()
}

// ListIntradayHRV returns non-empty raw 5-minute overnight HRV JSON payloads ordered ascending by calendar_date within [from, to].
func (s *Store) ListIntradayHRV(ctx context.Context, from, to string) ([]IntradayRawRow, error) {
	return s.listIntradayRaw(ctx, "daily_intraday_hrv", from, to)
}

// ListIntradayHR returns non-empty raw continuous heart rate JSON payloads ordered ascending by calendar_date within [from, to].
func (s *Store) ListIntradayHR(ctx context.Context, from, to string) ([]IntradayRawRow, error) {
	return s.listIntradayRaw(ctx, "daily_intraday_hr", from, to)
}

func (s *Store) listIntradayRaw(ctx context.Context, table, from, to string) ([]IntradayRawRow, error) {
	q := fmt.Sprintf(`
		SELECT calendar_date, raw_json
		FROM %s
		WHERE raw_json != '{}'
		  AND (? = '' OR calendar_date >= ?)
		  AND (? = '' OR calendar_date <= ?)
		ORDER BY calendar_date ASC`, table)
	rows, err := s.db.QueryContext(ctx, q, from, from, to, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []IntradayRawRow
	for rows.Next() {
		var r IntradayRawRow
		if err := rows.Scan(&r.CalendarDate, &r.RawJSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetIntradayCacheVersion returns a composite version string from row counts and max fetched_at timestamps
// across daily_intraday_hrv and daily_intraday_hr for cache invalidation.
func (s *Store) GetIntradayCacheVersion(ctx context.Context) (string, error) {
	var hrvCnt, hrvMaxTS, hrCnt, hrMaxTS int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(COUNT(*),0), COALESCE(MAX(fetched_at),0) FROM daily_intraday_hrv`).Scan(&hrvCnt, &hrvMaxTS); err != nil {
		return "", err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(COUNT(*),0), COALESCE(MAX(fetched_at),0) FROM daily_intraday_hr`).Scan(&hrCnt, &hrMaxTS); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d:%d:%d:%d", hrvCnt, hrvMaxTS, hrCnt, hrMaxTS), nil
}

// UpsertDailyMaxMET batch-upserts VO2 max / Max MET entries.
func (s *Store) UpsertDailyMaxMET(ctx context.Context, rows []DailyMaxMET) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO daily_maxmet (calendar_date, vo2max, max_met, fitness_age, raw_json)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(calendar_date) DO UPDATE SET
			vo2max = excluded.vo2max,
			max_met = excluded.max_met,
			fitness_age = excluded.fitness_age,
			raw_json = excluded.raw_json`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range rows {
		if _, err := stmt.ExecContext(ctx, r.CalendarDate, r.VO2Max, r.MaxMET, r.FitnessAge, r.RawJSON); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpsertDailyFitnessAge upserts a fitness age record.
func (s *Store) UpsertDailyFitnessAge(ctx context.Context, r DailyFitnessAge) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO daily_fitness_age (calendar_date, chronological_age, fitness_age, achievable_age, raw_json)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(calendar_date) DO UPDATE SET
			chronological_age = excluded.chronological_age,
			fitness_age = excluded.fitness_age,
			achievable_age = excluded.achievable_age,
			raw_json = excluded.raw_json`,
		r.CalendarDate, r.ChronologicalAge, r.FitnessAge, r.AchievableAge, r.RawJSON)
	return err
}

// UpsertDailySpO2 upserts an SpO2 acclimation record.
func (s *Store) UpsertDailySpO2(ctx context.Context, r DailySpO2) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO daily_spo2 (calendar_date, avg_spo2, lowest_spo2, latest_spo2, avg_altitude, raw_json)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(calendar_date) DO UPDATE SET
			avg_spo2 = excluded.avg_spo2,
			lowest_spo2 = excluded.lowest_spo2,
			latest_spo2 = excluded.latest_spo2,
			avg_altitude = excluded.avg_altitude,
			raw_json = excluded.raw_json`,
		r.CalendarDate, r.AvgSpO2, r.LowestSpO2, r.LatestSpO2, r.AvgAltitude, r.RawJSON)
	return err
}

// UpsertDailyBodyBattery batch-upserts Body Battery report entries.
func (s *Store) UpsertDailyBodyBattery(ctx context.Context, rows []DailyBodyBattery) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO daily_body_battery (calendar_date, charged, drained, highest, lowest, raw_json)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(calendar_date) DO UPDATE SET
			charged = excluded.charged,
			drained = excluded.drained,
			highest = excluded.highest,
			lowest = excluded.lowest,
			raw_json = excluded.raw_json`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range rows {
		if _, err := stmt.ExecContext(ctx, r.CalendarDate, r.Charged, r.Drained, r.Highest, r.Lowest, r.RawJSON); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpsertDailyHydration batch-upserts hydration records.
func (s *Store) UpsertDailyHydration(ctx context.Context, rows []DailyHydration) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO daily_hydration (calendar_date, value_ml, goal_ml, raw_json)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(calendar_date) DO UPDATE SET
			value_ml = excluded.value_ml,
			goal_ml = excluded.goal_ml,
			raw_json = excluded.raw_json`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range rows {
		if _, err := stmt.ExecContext(ctx, r.CalendarDate, r.ValueML, r.GoalML, r.RawJSON); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListDatesMissingSpO2 returns summary dates in [from, to] not yet in daily_spo2, newest first.
func (s *Store) ListDatesMissingSpO2(ctx context.Context, from, to string) ([]string, error) {
	return s.listMissingIntraday(ctx, "daily_summaries", "daily_spo2", from, to)
}

// GetLatestVitals returns the most recent non-zero VO2 max, Fitness Age, and SpO2 values.
func (s *Store) GetLatestVitals(ctx context.Context) (vo2max float64, fitAge float64, avgSpO2 float64) {
	_ = s.db.QueryRowContext(ctx, `SELECT vo2max FROM daily_maxmet WHERE vo2max > 0 ORDER BY calendar_date DESC LIMIT 1`).Scan(&vo2max)
	_ = s.db.QueryRowContext(ctx, `SELECT fitness_age FROM daily_fitness_age WHERE fitness_age > 0 ORDER BY calendar_date DESC LIMIT 1`).Scan(&fitAge)
	_ = s.db.QueryRowContext(ctx, `SELECT avg_spo2 FROM daily_spo2 WHERE avg_spo2 > 0 ORDER BY calendar_date DESC LIMIT 1`).Scan(&avgSpO2)
	return vo2max, fitAge, avgSpO2
}

// GetLatestFitnessAge returns the most recent daily_fitness_age row with fitness_age > 0, or sql.ErrNoRows when empty.
func (s *Store) GetLatestFitnessAge(ctx context.Context) (DailyFitnessAge, error) {
	var r DailyFitnessAge
	err := s.db.QueryRowContext(ctx, `
		SELECT calendar_date, chronological_age, fitness_age, achievable_age, raw_json
		FROM daily_fitness_age
		WHERE fitness_age > 0
		ORDER BY calendar_date DESC
		LIMIT 1`,
	).Scan(&r.CalendarDate, &r.ChronologicalAge, &r.FitnessAge, &r.AchievableAge, &r.RawJSON)
	return r, err
}

// ListActivitiesMissingFIT returns activity IDs without parsed FIT telemetry, newest first.
func (s *Store) ListActivitiesMissingFIT(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT activity_id FROM activities WHERE fit_fetched = 0 ORDER BY start_time_local DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
