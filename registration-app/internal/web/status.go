package web

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"arc42-registration/internal/build"
)

// statusTimeout bounds the store calls, so a slow Turso shows up as an error
// in the report instead of a hanging request.
const statusTimeout = 2 * time.Second

type statusReport struct {
	Build   statusBuild `json:"build"`
	Machine string      `json:"machine"`
	Store   statusStore `json:"store"`
	Feed    statusFeed  `json:"feed"`
	SheetID string      `json:"sheet_id"`
}

type statusBuild struct {
	Commit string `json:"commit"`
	Dirty  bool   `json:"dirty"`
	Time   string `json:"time"`
}

type statusStore struct {
	OK          bool           `json:"ok"`
	Error       string         `json:"error"`
	LatencyMS   int64          `json:"latency_ms"`
	Counts      *statusCounts  `json:"counts"`
	LastSummary *statusSummary `json:"last_summary"`
}

// statusCounts are numbers only; no registration is loaded for this page.
type statusCounts struct {
	Pending             int  `json:"pending"`
	ConfirmedUnreported int  `json:"confirmed_unreported"`
	Dropped             int  `json:"dropped"`
	Bounced             int  `json:"bounced"`
	SheetPending        *int `json:"sheet_pending,omitempty"` // nil: no sheet configured
}

type statusSummary struct {
	SentAt string `json:"sent_at"`
	Rows   int    `json:"rows"`
}

type statusFeed struct {
	ReadAt   string `json:"read_at"`
	Bookable int    `json:"bookable"`
	Busy     bool   `json:"busy"`
}

// statusAuthorized is true when a token is configured and the request carries
// it as a bearer token. The comparison is constant-time.
func (s *Server) statusAuthorized(r *http.Request) bool {
	want := s.d.Cfg.StatusToken
	if want == "" {
		return false
	}
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// handleStatus is read-only. A store failure is part of the report, not an
// error response: the page exists to show it.
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	b := build.Current()
	rep := statusReport{
		Build:   statusBuild{Commit: b.Commit, Dirty: b.Dirty, Time: rfc3339(b.Time)},
		Machine: s.d.Cfg.MachineID,
		SheetID: s.d.Cfg.SheetID,
	}
	if s.d.FeedState != nil {
		st := s.d.FeedState.State()
		rep.Feed = statusFeed{ReadAt: rfc3339(st.ReadAt), Bookable: st.Bookable, Busy: st.Busy}
	}
	rep.Store = s.storeStatus(r.Context())

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(rep)
}

func (s *Server) storeStatus(parent context.Context) statusStore {
	if s.d.Store == nil {
		return statusStore{Error: "no store configured"}
	}
	ctx, cancel := context.WithTimeout(parent, statusTimeout)
	defer cancel()

	start := time.Now()
	c, err := s.d.Store.Counts(ctx)
	out := statusStore{LatencyMS: time.Since(start).Milliseconds()}
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.OK = true
	out.Counts = &statusCounts{Pending: c.Pending, ConfirmedUnreported: c.ConfirmedUnreported,
		Dropped: c.Dropped, Bounced: c.Bounced}
	if s.d.Sheet != nil {
		n := c.SheetPending
		out.Counts.SheetPending = &n
	}
	// A failing LastSent leaves the summary out; the counts above already
	// say the store answers.
	if last, ok, err := s.d.Store.LastSent(ctx); err == nil && ok {
		out.LastSummary = &statusSummary{SentAt: rfc3339(last.SentAt), Rows: last.Rows}
	}
	return out
}
