package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"html/template"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	stdsync "sync"
	"time"

	"github.com/josephferrero/garmin-telemetry/internal/analytics"
	"github.com/josephferrero/garmin-telemetry/internal/config"
	"github.com/josephferrero/garmin-telemetry/internal/crypto"
	"github.com/josephferrero/garmin-telemetry/internal/db"
	"github.com/josephferrero/garmin-telemetry/internal/sync"
)

//go:embed static/* static/vendor/*
var staticEmbed embed.FS

//go:embed templates/*.html
var templateEmbed embed.FS

const sessionCookieName = "garmin_telemetry_session"
const sessionDuration = 30 * 24 * time.Hour

// Server serves the Garmin Telemetry HTMX UI and JSON chart API.
type Server struct {
	cfg      config.Config
	log      *slog.Logger
	store    *db.Store
	vault    *crypto.Vault
	syncer   *sync.Syncer
	pages    map[string]*template.Template
	loginTpl *template.Template
	partials *template.Template
	handler  http.Handler

	overnightMu    stdsync.Mutex
	overnightVer   string
	overnightCache analytics.OvernightSummary
}

// NewServer constructs and wires all HTTP routes, templates, static assets, and CSRF protection.
func NewServer(cfg config.Config, log *slog.Logger, store *db.Store, vault *crypto.Vault, syncer *sync.Syncer) (*Server, error) {
	// Ensure .mjs serves with valid JS MIME type even on minimal alpine/distroless containers.
	_ = mime.AddExtensionType(".mjs", "text/javascript; charset=utf-8")

	s := &Server{
		cfg:    cfg,
		log:    log,
		store:  store,
		vault:  vault,
		syncer: syncer,
		pages:  make(map[string]*template.Template),
	}

	if err := s.loadTemplates(); err != nil {
		return nil, err
	}

	mux := http.NewServeMux()
	staticSub, err := fs.Sub(staticEmbed, "static")
	if err != nil {
		return nil, err
	}
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticSub))))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	// Auth routes.
	mux.HandleFunc("GET /login", s.handleLoginGet)
	mux.HandleFunc("POST /login", s.handleLoginPost)
	mux.HandleFunc("POST /demo", s.handleDemoPost)
	mux.HandleFunc("POST /logout", s.handleLogout)

	// Protected pages.
	mux.Handle("GET /{$}", s.requireAuth(s.handleOverview))
	mux.Handle("GET /sleep", s.requireAuth(s.handleSleep))
	mux.Handle("GET /sleep/{date}", s.requireAuth(s.handleSleepNight))
	mux.Handle("GET /correlations", s.requireAuth(s.handleCorrelations))
	mux.Handle("GET /correlations/drilldown", s.requireAuth(s.handleCorrelationsDrilldown))
	mux.Handle("GET /activities", s.requireAuth(s.handleActivities))
	mux.Handle("GET /activities/{id}", s.requireAuth(s.handleActivityDetail))
	mux.Handle("GET /settings", s.requireAuth(s.handleSettings))

	// Protected actions & HTMX sync fragments.
	mux.Handle("POST /sync", s.requireAuth(s.handleSyncStart))
	mux.Handle("POST /sync/all", s.requireAuth(s.handleSyncAll))
	mux.Handle("POST /sync/avg-hr", s.requireAuth(s.handleSyncAvgHR))
	mux.Handle("POST /sync/raw", s.requireAuth(s.handleSyncRaw))
	mux.Handle("GET /sync/status", s.requireAuth(s.handleSyncStatus))
	mux.Handle("POST /sleep/{date}/fetch", s.requireAuth(s.handleFetchNight))
	mux.Handle("POST /activities/{id}/fetch-fit", s.requireAuth(s.handleFetchFIT))
	mux.Handle("POST /settings/biometrics", s.requireAuth(s.handleSaveBiometrics))
	mux.Handle("POST /settings/purge-key", s.requireAuth(s.handlePurgeKey))
	mux.Handle("POST /settings/reset-db", s.requireAuth(s.handleResetDB))

	// Protected chart JSON & GPS track endpoints.
	mux.Handle("GET /api/charts/autonomic", s.requireAuth(s.handleChartAutonomic))
	mux.Handle("GET /api/charts/heart-rate", s.requireAuth(s.handleChartHeartRate))
	mux.Handle("GET /api/charts/quadrant", s.requireAuth(s.handleChartQuadrant))
	mux.Handle("GET /api/charts/sleep-ribbon", s.requireAuth(s.handleChartSleepRibbon))
	mux.Handle("GET /api/charts/sleep-stages", s.requireAuth(s.handleChartSleepStages))
	mux.Handle("GET /api/charts/sleep-scatter", s.requireAuth(s.handleChartSleepScatter))
	mux.Handle("GET /api/charts/night/{date}", s.requireAuth(s.handleChartNight))
	mux.Handle("GET /api/charts/corr-heatmap", s.requireAuth(s.handleChartCorrHeatmap))
	mux.Handle("GET /api/charts/corr-scatter", s.requireAuth(s.handleChartCorrScatter))
	mux.Handle("GET /api/charts/activity-calendar", s.requireAuth(s.handleChartActivityCalendar))
	mux.Handle("GET /api/charts/weekly-zones", s.requireAuth(s.handleChartWeeklyZones))
	mux.Handle("GET /api/charts/activity-telemetry/{id}", s.requireAuth(s.handleChartActivityTelemetry))
	mux.Handle("GET /api/charts/overnight-recovery", s.requireAuth(s.handleChartOvernightRecovery))
	mux.Handle("GET /api/charts/weekly-rhythm", s.requireAuth(s.handleChartWeeklyRhythm))
	mux.Handle("GET /api/charts/sport-recovery", s.requireAuth(s.handleChartSportRecovery))
	mux.Handle("GET /api/charts/chronic-lag", s.requireAuth(s.handleChartChronicLag))
	mux.Handle("GET /api/activities/{id}/track", s.requireAuth(s.handleActivityTrack))

	csrf := http.NewCrossOriginProtection()
	s.handler = csrf.Handler(mux)
	return s, nil
}

// Handler returns the root http.Handler wrapped with CSRF protection.
func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) loadTemplates() error {
	var err error
	s.loginTpl, err = template.ParseFS(templateEmbed, "templates/login.html")
	if err != nil {
		return err
	}
	s.partials, err = template.ParseFS(templateEmbed, "templates/_corr_drilldown.html", "templates/_sync_status.html")
	if err != nil {
		return err
	}

	pageFiles := []string{
		"overview.html",
		"sleep.html",
		"sleep_night.html",
		"correlations.html",
		"activities.html",
		"activity_detail.html",
		"settings.html",
	}
	for _, pf := range pageFiles {
		tpl, err := template.ParseFS(
			templateEmbed,
			"templates/layout.html",
			"templates/"+pf,
			"templates/_corr_drilldown.html",
			"templates/_sync_status.html",
		)
		if err != nil {
			return err
		}
		s.pages[pf] = tpl
	}
	return nil
}

func (s *Server) requireAuth(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookieName)
		if err != nil || cookie.Value == "" || !s.store.ValidSession(r.Context(), crypto.HashSessionToken(cookie.Value)) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
				return
			}
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) isSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if s.cfg.TrustProxy && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return true
	}
	return false
}

func (s *Server) issueSessionCookie(w http.ResponseWriter, r *http.Request) error {
	raw, hash, err := crypto.NewSessionToken()
	if err != nil {
		return err
	}
	exp := time.Now().Add(sessionDuration)
	if err := s.store.CreateSession(r.Context(), hash, exp.Unix()); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    raw,
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.isSecureRequest(r),
	})
	return nil
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		_ = s.store.DeleteSession(r.Context(), crypto.HashSessionToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.isSecureRequest(r),
	})
}

func (s *Server) renderPage(w http.ResponseWriter, name string, data any) {
	tpl, ok := s.pages[name]
	if !ok {
		http.Error(w, "template not found", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		s.log.Error("render template", "name", name, "err", err)
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = buf.WriteTo(w)
}

func (s *Server) renderPartial(w http.ResponseWriter, name string, data any) {
	var buf bytes.Buffer
	if err := s.partials.ExecuteTemplate(&buf, name, data); err != nil {
		s.log.Error("render partial", "name", name, "err", err)
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = buf.WriteTo(w)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) getOvernightSummary(ctx context.Context, sleeps []db.DailySleep) analytics.OvernightSummary {
	ver, err := s.store.GetIntradayCacheVersion(ctx)

	s.overnightMu.Lock()
	if err == nil && ver != "" && ver == s.overnightVer && s.overnightCache.ByDate != nil {
		cached := s.overnightCache
		s.overnightMu.Unlock()
		return cached
	}
	s.overnightMu.Unlock()

	hrvRows, _ := s.store.ListIntradayHRV(ctx, "", "")
	hrRows, _ := s.store.ListIntradayHR(ctx, "", "")
	ov := analytics.BuildOvernightSummary(sleeps, hrvRows, hrRows)

	if err == nil && ver != "" {
		s.overnightMu.Lock()
		s.overnightVer = ver
		s.overnightCache = ov
		s.overnightMu.Unlock()
	}
	return ov
}
