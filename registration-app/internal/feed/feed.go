// Package feed answers two questions from the site's public course feed
// (/api/trainings.json): is this booking code bookable right now, and what are
// its facts. It is a consumer of that feed like the other arc42 sites, bound by
// ADR-0004: it reads only fields that exist and tolerates new ones.
package feed

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
	_ "time/tzdata" // the production image is FROM scratch and has no zoneinfo
)

type Price struct {
	Amount    int        `json:"amount"`
	Currency  string     `json:"currency"`
	EarlyBird *EarlyBird `json:"early_bird"`
}

type EarlyBird struct {
	Amount int    `json:"amount"`
	Until  string `json:"until"` // YYYY-MM-DD, the last day it applies
}

// PriceOn is the price a registration made on day (YYYY-MM-DD, Berlin) pays
// before any alumni or special agreement, which the back office applies by
// hand: the early-bird amount up to and including its last day, else the
// list price. 0 when the date has no price. The feed already omits an
// expired early bird, but only from its last build, up to a week ago, so the
// date is compared here again.
func (d Date) PriceOn(day string) int {
	if d.Price == nil {
		return 0
	}
	if eb := d.Price.EarlyBird; eb != nil && eb.Amount > 0 && day <= eb.Until {
		return eb.Amount
	}
	return d.Price.Amount
}

// Day is t's calendar day in Berlin, in the form PriceOn compares.
func Day(t time.Time) string { return t.In(berlin).Format("2006-01-02") }

type Date struct {
	ID       string   `json:"id"`
	Code     string   `json:"code"`
	Start    string   `json:"start"`
	End      string   `json:"end"`
	City     string   `json:"city"`
	Format   string   `json:"format"`
	Language string   `json:"language"`
	Status   string   `json:"status"`
	Trainers []string `json:"trainers"`
	Price    *Price   `json:"price"`
}

type course struct {
	ID         string   `json:"id"`
	ShortTitle string   `json:"short_title"`
	Title      string   `json:"title"`
	Trainers   []string `json:"trainers"`
	Dates      []Date   `json:"dates"`
}

// Entry is one date with the course facts it needs. Trainers is already
// resolved: the date's own list, else the course default.
type Entry struct {
	CourseTitle      string
	CourseShortTitle string
	Date
}

type Result int

const (
	Bookable    Result = iota // open or waitlist, not past
	Closed                    // exists, but full, cancelled or past
	Unknown                   // not in the feed
	Unavailable               // the feed has never been fetched successfully
)

// How long a fetched feed is trusted, and how long to wait after a failed
// fetch before trying again, so an outage of the site does not turn every
// submission into a slow timeout.
const (
	TTL         = 5 * time.Minute
	RetryPause  = 30 * time.Second
	httpTimeout = 5 * time.Second
)

var berlin = mustBerlin()

func mustBerlin() *time.Location {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		panic(err)
	}
	return loc
}

type Feed struct {
	url    string
	client *http.Client
	now    func() time.Time

	mu        sync.Mutex
	entries   map[string]Entry // by booking code
	fetchedAt time.Time
	triedAt   time.Time
}

func New(url string, client *http.Client, now func() time.Time) *Feed {
	if client == nil {
		client = &http.Client{Timeout: httpTimeout}
	}
	return &Feed{url: url, client: client, now: now}
}

// Lookup refreshes the cache when it is stale, then classifies code. A failed
// refresh keeps the last good copy: a GitHub Pages outage must not reject
// real bookings.
func (f *Feed) Lookup(ctx context.Context, code string) (Entry, Result) {
	f.mu.Lock()
	defer f.mu.Unlock()

	now := f.now()
	if (f.entries == nil || now.Sub(f.fetchedAt) > TTL) && now.Sub(f.triedAt) > RetryPause {
		f.triedAt = now
		// Detached from the request: a client hanging up must not cancel the
		// service's own fetch and leave every code unchecked for RetryPause.
		// The http.Client timeout still bounds it.
		if entries, err := f.fetch(context.WithoutCancel(ctx)); err == nil {
			f.entries, f.fetchedAt = entries, now
		}
	}
	if f.entries == nil {
		return Entry{}, Unavailable
	}
	e, ok := f.entries[code]
	if !ok {
		return Entry{}, Unknown
	}
	return e, classify(e, now)
}

// classify is the one rule for "bookable": open or waitlist, and not past
// (compared as a Berlin calendar day). Lookup and State both use it, so the
// status page can never count a date that Lookup would refuse.
func classify(e Entry, now time.Time) Result {
	if (e.Status == "open" || e.Status == "waitlist") && e.End >= Day(now) {
		return Bookable
	}
	return Closed
}

func (f *Feed) fetch(ctx context.Context) (map[string]Entry, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("feed: %s", resp.Status)
	}
	var doc struct {
		Courses []course `json:"courses"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return nil, fmt.Errorf("feed: %w", err)
	}
	entries := map[string]Entry{}
	for _, c := range doc.Courses {
		for _, d := range c.Dates {
			if len(d.Trainers) == 0 {
				d.Trainers = c.Trainers
			}
			entries[d.Code] = Entry{CourseTitle: c.Title, CourseShortTitle: c.ShortTitle, Date: d}
		}
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("feed: no dates at all, refusing to treat every code as unknown")
	}
	return entries, nil
}

// State is a snapshot of the cache for the status endpoint.
type State struct {
	ReadAt   time.Time // when the feed was last read successfully; zero = not since start
	Bookable int       // dates Lookup would accept right now
	// Busy: a fetch holds the cache's lock, so nothing else is known. Lookup
	// keeps the lock for the whole fetch, up to httpTimeout, and the status
	// endpoint must answer at once rather than hang with the feed it reports.
	Busy bool
}

// State reports the cache as it is. It never fetches: a status check that
// triggered a fetch would mask the outage it is there to show.
func (f *Feed) State() State {
	if !f.mu.TryLock() {
		return State{Busy: true}
	}
	defer f.mu.Unlock()
	st := State{ReadAt: f.fetchedAt}
	now := f.now()
	for _, e := range f.entries {
		if classify(e, now) == Bookable {
			st.Bookable++
		}
	}
	return st
}
