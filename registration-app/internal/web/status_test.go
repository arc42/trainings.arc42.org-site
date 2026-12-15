package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"arc42-registration/internal/feed"
	"arc42-registration/internal/store"
)

const statusToken = "status-token-0123456789abcdef0123"

type stubState feed.State

func (s stubState) State() feed.State { return feed.State(s) }

type countingKick struct{ n atomic.Int32 }

func (c *countingKick) Kick() { c.n.Add(1) }

// failingCounts is a store whose aggregate query fails, as Turso does when it
// is down.
type failingCounts struct{ store.Store }

func (failingCounts) Counts(context.Context) (store.Counts, error) {
	return store.Counts{}, errors.New("turso: 503")
}

type statusBody struct {
	Build struct {
		Commit string `json:"commit"`
		Dirty  bool   `json:"dirty"`
		Time   string `json:"time"`
	} `json:"build"`
	Machine string `json:"machine"`
	Store   struct {
		OK        bool   `json:"ok"`
		Error     string `json:"error"`
		LatencyMS int64  `json:"latency_ms"`
		Counts    *struct {
			Pending             int  `json:"pending"`
			ConfirmedUnreported int  `json:"confirmed_unreported"`
			Dropped             int  `json:"dropped"`
			Bounced             int  `json:"bounced"`
			SheetPending        *int `json:"sheet_pending"`
		} `json:"counts"`
		LastSummary *struct {
			SentAt string `json:"sent_at"`
			Rows   int    `json:"rows"`
		} `json:"last_summary"`
	} `json:"store"`
	Feed struct {
		ReadAt   string `json:"read_at"`
		Bookable int    `json:"bookable"`
		Busy     bool   `json:"busy"`
	} `json:"feed"`
	SheetID string `json:"sheet_id"`
}

func (e *env) status(auth string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	return rec
}

func statusEnv(t *testing.T, tweak func(*Deps)) *env {
	t.Helper()
	e := newEnv(t)
	e.rebuildWith(func(d *Deps) {
		d.Cfg.StatusToken = statusToken
		d.Cfg.MachineID = "m-1234"
		d.Cfg.SheetID = "sid"
		d.Sheet = emptySheet{}
		d.FeedState = stubState{ReadAt: time.Date(2026, 9, 30, 9, 55, 0, 0, time.UTC), Bookable: 23}
		if tweak != nil {
			tweak(d)
		}
	})
	return e
}

type emptySheet struct{}

func (emptySheet) Append(context.Context, store.Record) error { return nil }

func TestStatusNotRoutedWithoutToken(t *testing.T) {
	e := newEnv(t)
	if rec := e.status("Bearer anything"); rec.Code != http.StatusNotFound {
		t.Errorf("status without a configured token = %d, want 404", rec.Code)
	}
}

func TestStatusRefusesWrongToken(t *testing.T) {
	e := statusEnv(t, nil)
	want := e.get("/no-such-path").Body.String()
	for name, auth := range map[string]string{"none": "", "wrong": "Bearer wrong", "no scheme": statusToken} {
		rec := e.status(auth)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", name, rec.Code)
		}
		if rec.Body.String() != want {
			t.Errorf("%s: body %q differs from the mux's 404 %q", name, rec.Body.String(), want)
		}
	}
}

func TestStatusReports(t *testing.T) {
	e := statusEnv(t, nil)
	e.post("/submit", form("de")) // one pending registration
	if err := e.store.SummarySent(context.Background(), "2026-W40", time.Date(2026, 9, 28, 7, 5, 0, 0, time.UTC),
		time.Date(2026, 9, 21, 7, 0, 0, 0, time.UTC), time.Date(2026, 9, 28, 7, 0, 0, 0, time.UTC), 7); err != nil {
		t.Fatal(err)
	}
	rec := e.status("Bearer " + statusToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
	var b statusBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	if !b.Store.OK || b.Store.Counts == nil || b.Store.Counts.Pending != 1 {
		t.Errorf("store = %+v, want ok with one pending", b.Store)
	}
	if b.Store.Counts.SheetPending == nil {
		t.Error("sheet_pending missing although a sheet is configured")
	}
	if b.Store.LastSummary == nil || b.Store.LastSummary.Rows != 7 || b.Store.LastSummary.SentAt != "2026-09-28T07:05:00Z" {
		t.Errorf("last_summary = %+v", b.Store.LastSummary)
	}
	if b.Feed.Bookable != 23 || b.Feed.ReadAt != "2026-09-30T09:55:00Z" || b.Feed.Busy {
		t.Errorf("feed = %+v", b.Feed)
	}
	if b.SheetID != "sid" || b.Machine != "m-1234" {
		t.Errorf("sheet_id %q machine %q", b.SheetID, b.Machine)
	}
}

func TestStatusOmitsSheetPendingWithoutSheet(t *testing.T) {
	e := statusEnv(t, func(d *Deps) { d.Sheet = nil; d.Cfg.SheetID = "" })
	rec := e.status("Bearer " + statusToken)
	if strings.Contains(rec.Body.String(), "sheet_pending") {
		t.Errorf("sheet_pending present without a sheet: %s", rec.Body)
	}
}

func TestStatusWithoutFeedOrSummaryIsNilSafe(t *testing.T) {
	e := statusEnv(t, func(d *Deps) { d.FeedState = nil })
	var b statusBody
	rec := e.status("Bearer " + statusToken)
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || rec.Code != 200 {
		t.Fatalf("code %d err %v", rec.Code, err)
	}
	if b.Feed.Bookable != 0 || b.Feed.ReadAt != "" || b.Store.LastSummary != nil {
		t.Errorf("feed %+v, last_summary %+v, want zero", b.Feed, b.Store.LastSummary)
	}
}

func TestStatusStoreDown(t *testing.T) {
	e := statusEnv(t, func(d *Deps) { d.Store = failingCounts{store.NewMemory()} })
	rec := e.status("Bearer " + statusToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 even with the store down", rec.Code)
	}
	var b statusBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	if b.Store.OK || b.Store.Error == "" || b.Store.Counts != nil {
		t.Errorf("store = %+v, want not ok, an error, no counts", b.Store)
	}
	if b.Feed.Bookable != 23 {
		t.Errorf("feed missing while the store is down: %+v", b.Feed)
	}
}

func TestStatusReportsABusyFeed(t *testing.T) {
	e := statusEnv(t, func(d *Deps) { d.FeedState = stubState{Busy: true} })
	var b statusBody
	_ = json.Unmarshal(e.status("Bearer "+statusToken).Body.Bytes(), &b)
	if !b.Feed.Busy {
		t.Error("feed.busy = false, want true")
	}
}

func TestStatusDoesNotKickSummary(t *testing.T) {
	k := &countingKick{}
	e := statusEnv(t, func(d *Deps) { d.Summary = k })
	e.status("Bearer " + statusToken)
	if n := k.n.Load(); n != 0 {
		t.Errorf("/status kicked the summary %d times, want 0", n)
	}
	e.get("/healthz")
	if n := k.n.Load(); n != 1 {
		t.Errorf("/healthz kicked %d times, want 1", n)
	}
}

func TestStatusCarriesNoPersonalData(t *testing.T) {
	e := statusEnv(t, nil)
	v := form("de")
	v.Set("Email", "zacharias.unique@example.org")
	v.Set("Nachname", "Quuxenberger")
	v.Set("Rechnungsadresse", "Zornstrasse 99, Hinterdupfingen")
	if rec := e.post("/submit", v); rec.Code >= 400 {
		t.Fatalf("setup: submit = %d", rec.Code)
	}
	if c, err := e.store.Counts(context.Background()); err != nil || c.Pending != 1 {
		t.Fatalf("setup: store counts = %+v, err %v; want the submitted registration pending", c, err)
	}
	rec := e.status("Bearer " + statusToken)
	for _, secret := range []string{"zacharias", "Quuxenberger", "Zornstrasse", "Hinterdupfingen", "R-TEST1"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("status body contains %q: %s", secret, rec.Body)
		}
	}
}
