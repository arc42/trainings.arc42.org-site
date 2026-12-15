package feed

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const sample = `{"generated":"x","courses":[
 {"id":"msa","short_title":"MSA","title":"Mastering Software Architectures",
  "trainers":["Peter Hruschka","Gernot Starke"],"future_field":1,
  "dates":[
   {"id":"msa-dez-2026","code":"26-12 MSA","start":"2026-12-01","end":"2026-12-04","city":"München","format":"public","language":"de","status":"open","price":{"amount":2890,"currency":"EUR","early_bird":{"amount":2690,"until":"2026-11-02"}}},
   {"id":"msa-online-sep-2026","code":"26-09 MSA-EN","start":"2026-09-29","end":"2026-10-01","format":"online","language":"en","status":"open","trainers":["Wolfgang Reimesch"]},
   {"id":"msa-w","code":"27-03 MSA","start":"2027-03-02","end":"2027-03-05","format":"public","language":"de","status":"waitlist"},
   {"id":"msa-f","code":"27-06 MSA","start":"2027-06-08","end":"2027-06-11","format":"public","language":"de","status":"full"}
  ]}]}`

func server(t *testing.T, body *atomic.Value, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		b := body.Load().(string)
		if b == "" {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(b))
	}))
	t.Cleanup(s.Close)
	return s
}

func at(s string) func() time.Time {
	tm, _ := time.Parse(time.RFC3339, s)
	return func() time.Time { return tm }
}

func TestLookupClassifiesCodes(t *testing.T) {
	var body atomic.Value
	body.Store(sample)
	var hits atomic.Int32
	f := New(server(t, &body, &hits).URL, nil, at("2026-09-30T10:00:00Z"))
	ctx := context.Background()

	cases := map[string]Result{
		"26-12 MSA":    Bookable,
		"26-09 MSA-EN": Bookable, // ends 2026-10-01, today is 2026-09-30
		"27-03 MSA":    Bookable, // waitlist is registrable
		"27-06 MSA":    Closed,   // full
		"99-99 NOPE":   Unknown,
	}
	for code, want := range cases {
		if _, got := f.Lookup(ctx, code); got != want {
			t.Errorf("Lookup(%q) = %v, want %v", code, got, want)
		}
	}
	if hits.Load() != 1 {
		t.Errorf("feed fetched %d times, want 1 (cached)", hits.Load())
	}
}

// A client that hangs up during the first fetch of a cold machine used to
// cancel the fetch with it, and for the next RetryPause every code passed
// unchecked as "feed unavailable". The fetch belongs to the service, not to
// whichever request happened to trigger it.
func TestACancelledRequestDoesNotCancelTheFetch(t *testing.T) {
	var body atomic.Value
	var hits atomic.Int32
	body.Store(sample)
	f := New(server(t, &body, &hits).URL, nil, at("2026-09-30T10:00:00Z"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, res := f.Lookup(ctx, "26-12 MSA"); res != Bookable {
		t.Errorf("result %v after a cancelled request, want Bookable", res)
	}
}

func TestLookupResolvesTrainersAndIgnoresEarlyBird(t *testing.T) {
	var body atomic.Value
	body.Store(sample)
	var hits atomic.Int32
	f := New(server(t, &body, &hits).URL, nil, at("2026-09-30T10:00:00Z"))
	e, _ := f.Lookup(context.Background(), "26-12 MSA")
	if len(e.Trainers) != 2 || e.Trainers[0] != "Peter Hruschka" {
		t.Errorf("course-default trainers not applied: %v", e.Trainers)
	}
	if e.Price == nil || e.Price.Amount != 2890 {
		t.Errorf("price = %+v, want the regular 2890", e.Price)
	}
	e, _ = f.Lookup(context.Background(), "26-09 MSA-EN")
	if len(e.Trainers) != 1 || e.Trainers[0] != "Wolfgang Reimesch" {
		t.Errorf("date trainers must win: %v", e.Trainers)
	}
}

// "Today" is the German calendar day. 23:30 UTC on 1 October is already
// 2 October in Berlin, so a date that ended on 1 October is past.
func TestPastIsDecidedInBerlinTime(t *testing.T) {
	var body atomic.Value
	body.Store(sample)
	var hits atomic.Int32
	f := New(server(t, &body, &hits).URL, nil, at("2026-10-01T23:30:00Z"))
	if _, got := f.Lookup(context.Background(), "26-09 MSA-EN"); got != Closed {
		t.Errorf("got %v, want Closed", got)
	}
}

func TestOutageKeepsTheLastGoodCopy(t *testing.T) {
	var body atomic.Value
	body.Store(sample)
	var hits atomic.Int32
	now := time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC)
	f := New(server(t, &body, &hits).URL, nil, func() time.Time { return now })
	f.Lookup(context.Background(), "26-12 MSA")

	body.Store("")
	now = now.Add(TTL + time.Minute)
	if _, got := f.Lookup(context.Background(), "26-12 MSA"); got != Bookable {
		t.Errorf("after a failed refresh got %v, want Bookable from the cached copy", got)
	}
}

func TestNeverFetchedIsUnavailableAndRetriesAreSpaced(t *testing.T) {
	var body atomic.Value
	body.Store("")
	var hits atomic.Int32
	now := time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC)
	f := New(server(t, &body, &hits).URL, nil, func() time.Time { return now })
	if _, got := f.Lookup(context.Background(), "26-12 MSA"); got != Unavailable {
		t.Fatalf("got %v, want Unavailable", got)
	}
	f.Lookup(context.Background(), "26-12 MSA")
	if hits.Load() != 1 {
		t.Errorf("retried after %d requests within RetryPause, want 1", hits.Load())
	}
	now = now.Add(RetryPause + time.Second)
	body.Store(sample)
	if _, got := f.Lookup(context.Background(), "26-12 MSA"); got != Bookable {
		t.Errorf("after the pause got %v, want Bookable", got)
	}
}

func TestAnEmptyFeedIsNotTrusted(t *testing.T) {
	var body atomic.Value
	body.Store(`{"courses":[]}`)
	var hits atomic.Int32
	f := New(server(t, &body, &hits).URL, nil, at("2026-09-30T10:00:00Z"))
	if _, got := f.Lookup(context.Background(), "26-12 MSA"); got != Unavailable {
		t.Errorf("got %v, want Unavailable: an empty feed would silently drop every real booking", got)
	}
}

func TestPriceOn(t *testing.T) {
	d := Date{Price: &Price{Amount: 2890, EarlyBird: &EarlyBird{Amount: 2690, Until: "2026-11-02"}}}
	for day, want := range map[string]int{"2026-11-01": 2690, "2026-11-02": 2690, "2026-11-03": 2890} {
		if got := d.PriceOn(day); got != want {
			t.Errorf("PriceOn(%s) = %d, want %d", day, got, want)
		}
	}
	if got := (Date{Price: &Price{Amount: 2200}}).PriceOn("2026-11-01"); got != 2200 {
		t.Errorf("no early bird: %d", got)
	}
	if got := (Date{}).PriceOn("2026-11-01"); got != 0 {
		t.Errorf("no price: %d", got)
	}
	// 23:30 UTC on 2 Nov is already 3 Nov in Berlin.
	if got := Day(time.Date(2026, 11, 2, 23, 30, 0, 0, time.UTC)); got != "2026-11-03" {
		t.Errorf("Day = %s", got)
	}
}

// The status page reads the cache without ever causing a fetch: a status
// check that fetched would hide exactly the outage it is meant to show.
func TestStateBeforeFirstRead(t *testing.T) {
	var body atomic.Value
	body.Store(sample)
	var hits atomic.Int32
	f := New(server(t, &body, &hits).URL, nil, at("2026-09-30T10:00:00Z"))
	st := f.State()
	if !st.ReadAt.IsZero() || st.Bookable != 0 {
		t.Errorf("State() = %+v, want zero ReadAt and 0 bookable", st)
	}
	if hits.Load() != 0 {
		t.Errorf("State() fetched the feed %d times, want 0", hits.Load())
	}
}

func TestStateAfterLookup(t *testing.T) {
	var body atomic.Value
	body.Store(`{"courses":[{"id":"msa","title":"MSA","dates":[
	 {"id":"a","code":"A","start":"2026-12-01","end":"2026-12-04","status":"open"},
	 {"id":"b","code":"B","start":"2026-08-01","end":"2026-08-04","status":"open"},
	 {"id":"c","code":"C","start":"2026-12-01","end":"2026-12-04","status":"cancelled"}
	]}]}`)
	var hits atomic.Int32
	now := at("2026-09-30T10:00:00Z")
	f := New(server(t, &body, &hits).URL, nil, now)
	f.Lookup(context.Background(), "A")
	st := f.State()
	if !st.ReadAt.Equal(now()) {
		t.Errorf("ReadAt = %v, want %v", st.ReadAt, now())
	}
	if st.Bookable != 1 {
		t.Errorf("Bookable = %d, want 1", st.Bookable)
	}
	if hits.Load() != 1 {
		t.Errorf("fetched %d times, want 1", hits.Load())
	}
}

// While Lookup holds the lock for a fetch (up to the HTTP timeout), State must
// answer at once and say so, or the status page would hang with the feed.
func TestStateDoesNotWaitForAFetch(t *testing.T) {
	f := New("http://unused.invalid", nil, at("2026-09-30T10:00:00Z"))
	f.mu.Lock()
	done := make(chan State, 1)
	go func() { done <- f.State() }()
	select {
	case st := <-done:
		if !st.Busy {
			t.Errorf("State() = %+v while locked, want Busy", st)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("State() blocked while Lookup holds the lock")
	}
	f.mu.Unlock()
	if st := f.State(); st.Busy {
		t.Errorf("State() = %+v when idle, want not Busy", st)
	}
}
