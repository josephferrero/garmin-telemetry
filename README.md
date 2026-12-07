# garmin-telemetry

Self-hosted, single-binary **Go + HTMX + SQLite + Apache ECharts + MapLibre GL** dashboard for transparent Garmin Connect Personal API telemetry—built around autonomic recovery, sleep regularity, load-to-recovery lag correlations, and strength / hiking / walking tracking.

## What It Computes

- **60-Day Rolling Autonomic Baselines**: Trailing `[d-60, d-1]` mean & SD for overnight HRV (`ms`) and resting HR (`bpm`), daily Z-scores, 7-day rolling trends, 2D Autonomic Quadrant, and deterministic anomaly flags.
- **Circadian Sleep Regularity**: Midnight-safe clock math (relative to 18:00) for bedtime/wake standard deviation, nightly sleep midpoint, Social Jetlag (weekend vs. weekday midpoint shift), efficiency, and stage composition.
- **HR-Based Training Load**: Banister TRIMP, Acute:Chronic Workload Ratio (`7d / 28d`), weekly HR zone distribution (`Z1–Z5`), elevation gain, and multi-year calendar heatmaps.
- **Lagged Driver → Outcome Explorer**: `T+0`, `T+1`, and `T+2` Spearman `ρ`, Pearson `r`, two-tailed `p`-values, and OLS regression lines. Low-sample (`n < 14`) or weak pairs are muted rather than hyped.
- **On-Demand `.FIT` & Trail Inspector**: Downloads `.FIT` archives via `garmin-personal-go`, decodes 1s telemetry via `muktihari/fit`, and pairs a MapLibre GL route map with a hover-synced ECharts HR/elevation/speed stack.

## Quickstart (Local)

> **Note:** Until `github.com/josephferrero/garmin-personal-go@v0.1.0` is pushed to GitHub, `go.mod` uses `replace github.com/josephferrero/garmin-personal-go => ../garmin-personal-go`. Remove that `replace` line after pushing `garmin-personal-go`.

```bash
go run ./cmd/server
```

Open `http://localhost:8080`, paste your Garmin Personal API Key (or click **Explore with 180-Day Demo Dataset**).

## Docker / VPS Deployment

```bash
cp .env.example .env
# Edit .env and set APP_SECRET_KEY=$(openssl rand -hex 32)
docker compose up -d --build
```

Put Caddy, Traefik, or Nginx in front with TLS (`X-Forwarded-Proto: https`). Session cookies automatically mark `Secure`, `HttpOnly`, and `SameSite=Lax`.
