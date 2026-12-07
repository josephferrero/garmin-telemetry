package web_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/josephferrero/garmin-telemetry/internal/config"
	"github.com/josephferrero/garmin-telemetry/internal/crypto"
	"github.com/josephferrero/garmin-telemetry/internal/db"
	"github.com/josephferrero/garmin-telemetry/internal/sync"
	"github.com/josephferrero/garmin-telemetry/internal/web"
)

func newTestServer(t *testing.T) (*web.Server, *db.Store) {
	t.Helper()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	vault, err := crypto.NewVault(bytes.Repeat([]byte{0x7a}, 32))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		DataDir:     dir,
		SecretKey:   bytes.Repeat([]byte{0x7a}, 32),
		TrustProxy:  true,
		MapStyleURL: "https://tiles.openfreemap.org/styles/positron",
	}
	syncer := sync.NewSyncer(store, vault)
	srv, err := web.NewServer(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), store, vault, syncer)
	if err != nil {
		t.Fatal(err)
	}
	return srv, store
}

func TestAuthGuardCookiesCSRFAndDemoFlow(t *testing.T) {
	srv, store := newTestServer(t)
	h := srv.Handler()

	// 1. Unauthenticated browser request redirects to /login.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("expected redirect to /login, got %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// 2. Unauthenticated API call returns 401 JSON.
	req = httptest.NewRequest(http.MethodGet, "/api/charts/autonomic", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("API unauth = %d, want 401", rec.Code)
	}

	// 3. Cross-origin POST is rejected by CrossOriginProtection.
	req = httptest.NewRequest(http.MethodPost, "/demo", nil)
	req.Host = "example.com"
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST = %d, want 403", rec.Code)
	}

	// 4. Same-origin POST /demo behind HTTPS proxy sets Secure, HttpOnly, SameSite=Lax cookie.
	req = httptest.NewRequest(http.MethodPost, "/demo", nil)
	req.Host = "example.com"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /demo = %d, want 303 (%s)", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie")
	}
	c := cookies[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected cookie flags: HttpOnly=%v Secure=%v SameSite=%v", c.HttpOnly, c.Secure, c.SameSite)
	}

	// 5. Verify .mjs serves as JavaScript.
	req = httptest.NewRequest(http.MethodGet, "/static/vendor/maplibre-gl.mjs", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
		t.Fatalf(".mjs response = %d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// 6. Verify all authenticated pages return 200.
	acts, err := store.ListActivities(t.Context(), "", "", "hiking")
	if err != nil || len(acts) == 0 {
		t.Fatalf("expected demo hike activities, got %d err=%v", len(acts), err)
	}
	hikeID := acts[0].ActivityID

	sleeps, err := store.ListDailySleep(t.Context(), "", "")
	if err != nil || len(sleeps) == 0 {
		t.Fatalf("expected demo sleep rows")
	}
	nightDate := sleeps[len(sleeps)-1].CalendarDate

	pages := []string{
		"/",
		"/sleep",
		"/sleep/" + nightDate,
		"/correlations",
		"/correlations/drilldown?driver=trimp&outcome=hrv_z&lag=1",
		"/activities",
		fmt.Sprintf("/activities/%d", hikeID),
		"/settings",
	}
	for _, path := range pages {
		req = httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(c)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, rec.Code)
		}
		body := rec.Body.String()
		switch path {
		case "/":
			for _, want := range []string{"Daily Recovery Brief", "brief-card", "What Your Data Is Telling You", "insight-card", "/api/charts/weekly-rhythm"} {
				if !strings.Contains(body, want) {
					t.Fatalf("GET / missing %q", want)
				}
			}
		case "/sleep":
			if !strings.Contains(body, "/api/charts/overnight-recovery") {
				t.Fatalf("GET /sleep missing /api/charts/overnight-recovery")
			}
		case "/correlations":
			if !strings.Contains(body, "/api/charts/chronic-lag") {
				t.Fatalf("GET /correlations missing /api/charts/chronic-lag")
			}
		case "/activities":
			if !strings.Contains(body, "/api/charts/sport-recovery") {
				t.Fatalf("GET /activities missing /api/charts/sport-recovery")
			}
		}
	}

	// 7. Verify all chart JSON endpoints & GPS track return valid JSON and expected _chartType.
	charts := []struct {
		path      string
		chartType string
	}{
		{"/api/charts/autonomic?range=90", "autonomic"},
		{"/api/charts/heart-rate?range=90", "heart-rate"},
		{"/api/charts/quadrant", "quadrant"},
		{"/api/charts/sleep-ribbon?range=90", "sleep-ribbon"},
		{"/api/charts/sleep-stages?range=90", "sleep-stages"},
		{"/api/charts/sleep-scatter?range=90", "sleep-scatter"},
		{"/api/charts/overnight-recovery?range=90", "overnight-recovery"},
		{"/api/charts/weekly-rhythm", "weekly-rhythm"},
		{"/api/charts/sport-recovery", "sport-recovery"},
		{"/api/charts/chronic-lag", "chronic-lag"},
		{"/api/charts/night/" + nightDate, "night"},
		{"/api/charts/corr-heatmap?outcome=hrv_z", "corr-heatmap"},
		{"/api/charts/corr-scatter?driver=trimp&outcome=hrv_z&lag=1", "corr-scatter"},
		{"/api/charts/activity-calendar?sport=all", "activity-calendar"},
		{"/api/charts/weekly-zones?sport=all", "weekly-zones"},
		{fmt.Sprintf("/api/charts/activity-telemetry/%d", hikeID), "activity-telemetry"},
		{fmt.Sprintf("/api/activities/%d/track", hikeID), ""},
	}
	for _, tc := range charts {
		req = httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.AddCookie(c)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", tc.path, rec.Code)
		}
		var js map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &js); err != nil {
			t.Fatalf("GET %s invalid JSON: %v", tc.path, err)
		}
		if tc.chartType != "" {
			if got, _ := js["_chartType"].(string); got != tc.chartType {
				t.Fatalf("GET %s _chartType = %q, want %q", tc.path, got, tc.chartType)
			}
		}
		switch tc.chartType {
		case "overnight-recovery":
			meta, _ := js["_meta"].(map[string]any)
			if meta == nil || meta["nadirBPM"] == nil {
				t.Fatalf("GET %s missing _meta.nadirBPM", tc.path)
			}
		case "corr-heatmap":
			meta, _ := js["_meta"].(map[string]any)
			if meta == nil || meta["outcomeLabel"] == "" {
				t.Fatalf("GET %s missing _meta.outcomeLabel", tc.path)
			}
		case "corr-scatter":
			meta, _ := js["_meta"].(map[string]any)
			if meta == nil || meta["driverLabel"] == "" || meta["outcomeLabel"] == "" {
				t.Fatalf("GET %s missing _meta driverLabel/outcomeLabel", tc.path)
			}
		}
	}

	// Hit overnight-recovery a second time to exercise the cached OvernightSummary path.
	req = httptest.NewRequest(http.MethodGet, "/api/charts/overnight-recovery?range=30", nil)
	req.AddCookie(c)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/charts/overnight-recovery?range=30 = %d", rec.Code)
	}

	// 8. Verify selected time range persists in cookie across refreshes and page switches.
	req = httptest.NewRequest(http.MethodGet, "/?range=365", nil)
	req.AddCookie(c)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /?range=365 = %d", rec.Code)
	}
	var rangeCookie *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == "garmin_telemetry_range" {
			rangeCookie = ck
			break
		}
	}
	if rangeCookie == nil || rangeCookie.Value != "365" {
		t.Fatalf("expected garmin_telemetry_range=365 cookie, got %+v", rangeCookie)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(c)
	req.AddCookie(rangeCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "/api/charts/autonomic?range=365") {
		t.Fatalf("expected persisted range=365 on refresh of /")
	}

	req = httptest.NewRequest(http.MethodGet, "/sleep", nil)
	req.AddCookie(c)
	req.AddCookie(rangeCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "/api/charts/sleep-ribbon?range=365") {
		t.Fatalf("expected persisted range=365 on navigation to /sleep")
	}
}
