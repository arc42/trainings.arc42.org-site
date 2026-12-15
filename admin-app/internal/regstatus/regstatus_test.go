package regstatus

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const example = `{
 "build": {"commit": "abc1234", "dirty": false, "time": "2026-12-01T10:00:00Z"},
 "machine": "m1",
 "store": {"ok": true, "error": "", "latency_ms": 12,
   "counts": {"pending": 1, "confirmed_unreported": 2, "dropped": 3, "bounced": 4, "sheet_pending": 5},
   "last_summary": {"sent_at": "2026-12-14T07:00:00Z", "rows": 9}},
 "feed": {"read_at": "2026-12-15T08:00:00Z", "bookable": 7, "busy": true},
 "sheet_id": "sheet-1"
}`

func TestFetchDecodes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/status" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer secret" {
			t.Errorf("Authorization = %q", got)
		}
		time.Sleep(2 * time.Millisecond)
		_, _ = w.Write([]byte(example))
	}))
	defer srv.Close()

	rep, d, err := Fetch(context.Background(), srv.Client(), srv.URL+"/", "secret")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if d <= 0 {
		t.Errorf("duration = %v", d)
	}
	if rep.Build.Commit != "abc1234" || rep.Machine != "m1" || rep.SheetID != "sheet-1" {
		t.Errorf("report = %+v", rep)
	}
	if !rep.Store.OK || rep.Store.LatencyMS != 12 {
		t.Errorf("store = %+v", rep.Store)
	}
	if rep.Store.Counts == nil || rep.Store.Counts.Dropped != 3 ||
		rep.Store.Counts.SheetPending == nil || *rep.Store.Counts.SheetPending != 5 {
		t.Errorf("counts = %+v", rep.Store.Counts)
	}
	if rep.Store.LastSummary == nil || rep.Store.LastSummary.Rows != 9 {
		t.Errorf("summary = %+v", rep.Store.LastSummary)
	}
	if rep.Feed.Bookable != 7 || !rep.Feed.Busy {
		t.Errorf("feed = %+v", rep.Feed)
	}
}

func TestFetchNullsAndOmissions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"store":{"ok":false,"error":"boom","latency_ms":3,"counts":null,"last_summary":null}}`))
	}))
	defer srv.Close()
	rep, _, err := Fetch(context.Background(), srv.Client(), srv.URL, "t")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Store.Counts != nil || rep.Store.LastSummary != nil || rep.Store.Error != "boom" {
		t.Errorf("store = %+v", rep.Store)
	}
}

func TestFetch404(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	_, _, err := Fetch(context.Background(), srv.Client(), srv.URL, "x")
	if err == nil || !strings.Contains(err.Error(), "token") || !strings.Contains(err.Error(), "404") {
		t.Fatalf("err = %v, want 404 mentioning the token", err)
	}
}

func TestFetchOtherStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "x", http.StatusBadGateway)
	}))
	defer srv.Close()
	_, _, err := Fetch(context.Background(), srv.Client(), srv.URL, "x")
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("err = %v", err)
	}
}

func TestFetchHonoursContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := Fetch(ctx, srv.Client(), srv.URL, "x")
	if err == nil {
		t.Fatal("expected error")
	}
	if el := time.Since(start); el > 150*time.Millisecond {
		t.Errorf("took %v", el)
	}
}
