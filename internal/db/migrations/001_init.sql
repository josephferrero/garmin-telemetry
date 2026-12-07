CREATE TABLE IF NOT EXISTS auth_state (
    id                  INTEGER PRIMARY KEY CHECK (id = 1),
    region              TEXT NOT NULL DEFAULT 'global',
    api_key_enc         BLOB NOT NULL,
    api_key_hash        TEXT NOT NULL,
    access_token_enc    BLOB,
    access_token_exp    INTEGER NOT NULL DEFAULT 0,
    demo_mode           INTEGER NOT NULL DEFAULT 0,
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
    token_hash          TEXT PRIMARY KEY,
    expires_at          INTEGER NOT NULL,
    created_at          INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_exp ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS sync_cursors (
    endpoint            TEXT PRIMARY KEY,
    oldest_synced_date  TEXT NOT NULL DEFAULT '',
    newest_synced_date  TEXT NOT NULL DEFAULT '',
    last_sync_at        INTEGER NOT NULL DEFAULT 0,
    last_error          TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS daily_summaries (
    calendar_date           TEXT PRIMARY KEY,
    resting_hr              INTEGER NOT NULL DEFAULT 0,
    min_hr                  INTEGER NOT NULL DEFAULT 0,
    max_hr                  INTEGER NOT NULL DEFAULT 0,
    avg_hr                  REAL NOT NULL DEFAULT 0,
    avg_stress              INTEGER NOT NULL DEFAULT 0,
    max_stress              INTEGER NOT NULL DEFAULT 0,
    body_battery_high       INTEGER NOT NULL DEFAULT 0,
    body_battery_low        INTEGER NOT NULL DEFAULT 0,
    body_battery_charged    INTEGER NOT NULL DEFAULT 0,
    body_battery_drained    INTEGER NOT NULL DEFAULT 0,
    steps                   INTEGER NOT NULL DEFAULT 0,
    moderate_intensity_min  INTEGER NOT NULL DEFAULT 0,
    vigorous_intensity_min  INTEGER NOT NULL DEFAULT 0,
    raw_json                TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS daily_hrv (
    calendar_date       TEXT PRIMARY KEY,
    last_night_avg      REAL NOT NULL DEFAULT 0,
    weekly_avg          REAL NOT NULL DEFAULT 0,
    status              TEXT NOT NULL DEFAULT '',
    baseline_low        REAL NOT NULL DEFAULT 0,
    baseline_high       REAL NOT NULL DEFAULT 0,
    raw_json            TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS daily_sleep (
    calendar_date           TEXT PRIMARY KEY,
    sleep_start_local_ms    INTEGER NOT NULL DEFAULT 0,
    sleep_end_local_ms      INTEGER NOT NULL DEFAULT 0,
    sleep_seconds           INTEGER NOT NULL DEFAULT 0,
    deep_seconds            INTEGER NOT NULL DEFAULT 0,
    light_seconds           INTEGER NOT NULL DEFAULT 0,
    rem_seconds             INTEGER NOT NULL DEFAULT 0,
    awake_seconds           INTEGER NOT NULL DEFAULT 0,
    avg_overnight_hr        REAL NOT NULL DEFAULT 0,
    avg_respiration         REAL NOT NULL DEFAULT 0,
    raw_json                TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS activities (
    activity_id         INTEGER PRIMARY KEY,
    activity_name       TEXT NOT NULL DEFAULT '',
    activity_type       TEXT NOT NULL DEFAULT '',
    start_time_local    TEXT NOT NULL,
    calendar_date       TEXT NOT NULL,
    duration_sec        REAL NOT NULL DEFAULT 0,
    distance_m          REAL NOT NULL DEFAULT 0,
    elevation_gain_m    REAL NOT NULL DEFAULT 0,
    avg_hr              REAL NOT NULL DEFAULT 0,
    max_hr              REAL NOT NULL DEFAULT 0,
    calories            REAL NOT NULL DEFAULT 0,
    trimp_load          REAL NOT NULL DEFAULT 0,
    hr_z1_sec           REAL NOT NULL DEFAULT 0,
    hr_z2_sec           REAL NOT NULL DEFAULT 0,
    hr_z3_sec           REAL NOT NULL DEFAULT 0,
    hr_z4_sec           REAL NOT NULL DEFAULT 0,
    hr_z5_sec           REAL NOT NULL DEFAULT 0,
    has_gps             INTEGER NOT NULL DEFAULT 0,
    fit_fetched         INTEGER NOT NULL DEFAULT 0,
    raw_json            TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_activities_date ON activities(calendar_date);
CREATE INDEX IF NOT EXISTS idx_activities_type ON activities(activity_type);

CREATE TABLE IF NOT EXISTS activity_streams (
    activity_id         INTEGER PRIMARY KEY REFERENCES activities(activity_id) ON DELETE CASCADE,
    points_json         TEXT NOT NULL,
    laps_json           TEXT NOT NULL DEFAULT '[]',
    hr_recovery_1min    REAL NOT NULL DEFAULT 0,
    fetched_at          INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS daily_weight (
    calendar_date       TEXT PRIMARY KEY,
    weight_kg           REAL NOT NULL DEFAULT 0,
    body_fat_pct        REAL NOT NULL DEFAULT 0,
    raw_json            TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS user_biometrics (
    id                  INTEGER PRIMARY KEY CHECK (id = 1),
    max_hr              INTEGER NOT NULL DEFAULT 185,
    resting_hr_fallback INTEGER NOT NULL DEFAULT 55,
    hr_zones_json       TEXT NOT NULL DEFAULT '[]',
    updated_at          INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS daily_intraday_hr (
    calendar_date TEXT PRIMARY KEY,
    avg_hr        REAL NOT NULL DEFAULT 0,
    raw_json      TEXT NOT NULL,
    fetched_at    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS daily_intraday_hrv (
    calendar_date TEXT PRIMARY KEY,
    raw_json      TEXT NOT NULL,
    fetched_at    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS daily_intraday_sleep (
    calendar_date TEXT PRIMARY KEY,
    raw_json      TEXT NOT NULL,
    fetched_at    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS daily_maxmet (
    calendar_date TEXT PRIMARY KEY,
    vo2max        REAL NOT NULL DEFAULT 0,
    max_met       REAL NOT NULL DEFAULT 0,
    fitness_age   INTEGER NOT NULL DEFAULT 0,
    raw_json      TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS daily_fitness_age (
    calendar_date     TEXT PRIMARY KEY,
    chronological_age REAL NOT NULL DEFAULT 0,
    fitness_age       REAL NOT NULL DEFAULT 0,
    achievable_age    REAL NOT NULL DEFAULT 0,
    raw_json          TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS daily_spo2 (
    calendar_date TEXT PRIMARY KEY,
    avg_spo2      REAL NOT NULL DEFAULT 0,
    lowest_spo2   REAL NOT NULL DEFAULT 0,
    latest_spo2   REAL NOT NULL DEFAULT 0,
    avg_altitude  REAL NOT NULL DEFAULT 0,
    raw_json      TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS daily_body_battery (
    calendar_date TEXT PRIMARY KEY,
    charged       INTEGER NOT NULL DEFAULT 0,
    drained       INTEGER NOT NULL DEFAULT 0,
    highest       INTEGER NOT NULL DEFAULT 0,
    lowest        INTEGER NOT NULL DEFAULT 0,
    raw_json      TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS daily_hydration (
    calendar_date TEXT PRIMARY KEY,
    value_ml      REAL NOT NULL DEFAULT 0,
    goal_ml       REAL NOT NULL DEFAULT 0,
    raw_json      TEXT NOT NULL
);
