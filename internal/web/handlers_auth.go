package web

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/josephferrero/garmin-personal-go"
	"github.com/josephferrero/garmin-telemetry/internal/crypto"
	"github.com/josephferrero/garmin-telemetry/internal/db"
	"github.com/josephferrero/garmin-telemetry/internal/demo"
)

type loginView struct {
	Error           string
	Region          string
	HasExistingAuth bool
	HasRealAuth     bool
}

func (s *Server) buildLoginView(r *http.Request, errMsg string) loginView {
	st, err := s.store.GetAuthState(r.Context())
	hasAuth := err == nil
	return loginView{
		Error:           errMsg,
		Region:          st.Region,
		HasExistingAuth: hasAuth && !st.DemoMode,
		HasRealAuth:     hasAuth && !st.DemoMode,
	}
}

func (s *Server) handleLoginGet(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		// Redirect already-authenticated visitors straight to Overview.
		if s.store.ValidSession(r.Context(), crypto.HashSessionToken(c.Value)) {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
	}
	s.renderLogin(w, http.StatusOK, s.buildLoginView(r, ""))
}

func (s *Server) handleLoginPost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.renderLogin(w, http.StatusBadRequest, s.buildLoginView(r, "Invalid form submission"))
		return
	}
	apiKey := strings.TrimSpace(r.FormValue("api_key"))
	region := strings.TrimSpace(r.FormValue("region"))
	if region != "cn" {
		region = "global"
	}
	if apiKey == "" {
		s.renderLogin(w, http.StatusUnprocessableEntity, s.buildLoginView(r, "Personal API key is required"))
		return
	}

	existing, err := s.store.GetAuthState(r.Context())
	if err == nil && !existing.DemoMode {
		// Single-user lock: verify incoming key matches the registered owner.
		if !s.vault.VerifyKeyDigest(apiKey, existing.APIKeyHash) {
			s.renderLogin(w, http.StatusUnauthorized, s.buildLoginView(r, "API key does not match the registered account for this instance"))
			return
		}
		if err := s.issueSessionCookie(w, r); err != nil {
			s.renderLogin(w, http.StatusInternalServerError, s.buildLoginView(r, "Failed to create session"))
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	// First-time real key setup (or replacing demo mode): verify key against Garmin token endpoint.
	reg := garmin.RegionGlobal
	if region == "cn" {
		reg = garmin.RegionChina
	}
	memStore := garmin.NewMemoryTokenStore()
	client, err := garmin.NewClient(apiKey, garmin.WithRegion(reg), garmin.WithTokenStore(memStore))
	if err != nil {
		s.renderLogin(w, http.StatusUnprocessableEntity, s.buildLoginView(r, err.Error()))
		return
	}
	tok, err := client.ExchangeToken(r.Context())
	if err != nil {
		msg := "Garmin rejected the API key: " + err.Error()
		if errors.Is(err, garmin.ErrRateLimited) {
			msg = "Garmin token endpoint rate-limited the request; please wait before retrying."
		}
		s.renderLogin(w, http.StatusUnauthorized, s.buildLoginView(r, msg))
		return
	}

	// If demo mode was active previously, clear synthetic demo rows so live data starts clean.
	if existing.DemoMode {
		if err := s.store.ResetAllData(r.Context()); err != nil {
			s.renderLogin(w, http.StatusInternalServerError, s.buildLoginView(r, "Failed to clear demo data"))
			return
		}
	}

	keyEnc, err := s.vault.Encrypt([]byte(apiKey))
	if err != nil {
		s.renderLogin(w, http.StatusInternalServerError, s.buildLoginView(r, "Failed to encrypt API key"))
		return
	}
	tokEnc, err := s.vault.Encrypt([]byte(tok.AccessToken))
	if err != nil {
		s.renderLogin(w, http.StatusInternalServerError, s.buildLoginView(r, "Failed to encrypt access token"))
		return
	}

	var expUnix int64
	if !tok.ExpiresAt.IsZero() {
		expUnix = tok.ExpiresAt.Unix()
	}
	if err := s.store.UpsertAuthState(r.Context(), db.AuthState{
		Region:         region,
		APIKeyEnc:      keyEnc,
		APIKeyHash:     s.vault.KeyDigest(apiKey),
		AccessTokenEnc: tokEnc,
		AccessTokenExp: expUnix,
		DemoMode:       false,
	}); err != nil {
		s.renderLogin(w, http.StatusInternalServerError, s.buildLoginView(r, "Failed to save auth state"))
		return
	}

	// Kick off an initial 90-day backfill automatically on first key registration.
	_ = s.syncer.StartSync(90)

	if err := s.issueSessionCookie(w, r); err != nil {
		s.renderLogin(w, http.StatusInternalServerError, s.buildLoginView(r, "Failed to create session"))
		return
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

func (s *Server) handleDemoPost(w http.ResponseWriter, r *http.Request) {
	existing, err := s.store.GetAuthState(r.Context())
	if err == nil && !existing.DemoMode {
		s.renderLogin(w, http.StatusForbidden, s.buildLoginView(r, "Demo mode is disabled once a live Garmin key is registered"))
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		if err := demo.Seed(r.Context(), s.store, s.vault); err != nil {
			s.renderLogin(w, http.StatusInternalServerError, s.buildLoginView(r, "Failed to seed demo data: "+err.Error()))
			return
		}
	}
	if err := s.issueSessionCookie(w, r); err != nil {
		s.renderLogin(w, http.StatusInternalServerError, s.buildLoginView(r, "Failed to create session"))
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.clearSessionCookie(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) handlePurgeKey(w http.ResponseWriter, r *http.Request) {
	_ = s.store.PurgeKeyAndSessions(r.Context())
	s.clearSessionCookie(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) handleResetDB(w http.ResponseWriter, r *http.Request) {
	_ = s.store.ResetAllData(r.Context())
	s.clearSessionCookie(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) renderLogin(w http.ResponseWriter, status int, data loginView) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = s.loginTpl.Execute(w, data)
}
