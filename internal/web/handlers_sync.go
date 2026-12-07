package web

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/josephferrero/garmin-telemetry/internal/sync"
)

type syncStatusView struct {
	sync.Progress
	Pct int
}

func toSyncStatusView(p sync.Progress) syncStatusView {
	pct := 0
	if p.ChunksTotal > 0 {
		pct = min(100, (p.ChunksDone*100)/p.ChunksTotal)
	}
	return syncStatusView{Progress: p, Pct: pct}
}

func (s *Server) handleSyncStart(w http.ResponseWriter, r *http.Request) {
	s.startSyncJob(w, r, 7, s.syncer.StartSync)
}

func (s *Server) handleSyncAll(w http.ResponseWriter, r *http.Request) {
	s.startSyncJob(w, r, 365, s.syncer.StartSyncEverything)
}

func (s *Server) handleSyncAvgHR(w http.ResponseWriter, r *http.Request) {
	s.startSyncJob(w, r, 90, s.syncer.StartAvgHRSync)
}

func (s *Server) handleSyncRaw(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	days, _ := strconv.Atoi(r.FormValue("days"))
	if days < 0 {
		days = 0
	}
	if days > 730 {
		days = 730
	}
	if err := s.syncer.StartFullRawSync(days); err != nil {
		p := s.syncer.Progress()
		if !p.Running {
			p.LastError = err.Error()
		}
		s.renderPartial(w, "sync_status_fragment", toSyncStatusView(p))
		return
	}
	s.renderPartial(w, "sync_status_fragment", toSyncStatusView(s.syncer.Progress()))
}

func (s *Server) handleFetchNight(w http.ResponseWriter, r *http.Request) {
	dateStr := r.PathValue("date")
	if err := s.syncer.FetchNightIntraday(r.Context(), dateStr); err != nil {
		http.Redirect(w, r, fmt.Sprintf("/sleep/%s?err=%s", dateStr, err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/sleep/%s", dateStr), http.StatusSeeOther)
}

func (s *Server) startSyncJob(w http.ResponseWriter, r *http.Request, defaultDays int, startFn func(int) error) {
	_ = r.ParseForm()
	days, _ := strconv.Atoi(r.FormValue("days"))
	if days <= 0 {
		days = defaultDays
	}
	if days > 730 {
		days = 730
	}
	if err := startFn(days); err != nil {
		p := s.syncer.Progress()
		if !p.Running {
			p.LastError = err.Error()
		}
		s.renderPartial(w, "sync_status_fragment", toSyncStatusView(p))
		return
	}
	s.renderPartial(w, "sync_status_fragment", toSyncStatusView(s.syncer.Progress()))
}

func (s *Server) handleSyncStatus(w http.ResponseWriter, r *http.Request) {
	s.renderPartial(w, "sync_status_fragment", toSyncStatusView(s.syncer.Progress()))
}

func (s *Server) handleFetchFIT(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid activity id", http.StatusBadRequest)
		return
	}
	if _, err := s.syncer.FetchAndStoreActivityFIT(r.Context(), id); err != nil {
		http.Redirect(w, r, fmt.Sprintf("/activities/%d?err=%s", id, err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/activities/%d", id), http.StatusSeeOther)
}

func (s *Server) handleSaveBiometrics(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	maxHR, _ := strconv.Atoi(r.FormValue("max_hr"))
	restHR, _ := strconv.Atoi(r.FormValue("resting_hr"))
	bio, _ := s.store.GetBiometrics(r.Context())
	if maxHR >= 120 && maxHR <= 230 {
		bio.MaxHR = maxHR
	}
	if restHR >= 30 && restHR <= 110 {
		bio.RestingHRFallback = restHR
	}
	_ = s.store.UpsertBiometrics(r.Context(), bio)
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}
