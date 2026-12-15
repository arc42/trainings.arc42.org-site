package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"arc42-trainings-admin/internal/ghfake"
)

const (
	adminLiveSHA = "aaaaaaa1111111111111111111111111111111111"
	regLiveSHA   = "bbbbbbb2222222222222222222222222222222222"
)

// systemFake is a GitHub stand-in with commits for both app folders. Only
// files under registration-app/ changed since the live builds, so the
// registration service is the app with newer changes on main.
func systemFake(t *testing.T) *ghfake.Fake {
	t.Helper()
	day := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	return ghfake.New(ghfake.Options{
		Repo: "arc42/site", Login: "gernotstarke", CanPush: true,
		Commits: map[string][]ghfake.FakeCommit{
			"admin-app/": {{SHA: "c0ffee0" + strings.Repeat("0", 33), Message: "admin: footer build line\n\nbody",
				Date: day, URL: "https://github.com/arc42/site/commit/c0ffee0"}},
			"registration-app/": {{SHA: "d00d1e5" + strings.Repeat("0", 33), Message: "registration: attendee addresses",
				Date: day, URL: "https://github.com/arc42/site/commit/d00d1e5"}},
		},
		CompareFiles: []string{"registration-app/internal/web/status.go", "README.md"},
		OnUnexpected: func(method, path string) { t.Errorf("unexpected %s %s", method, path) },
	})
}

// statusJSON is a healthy /status answer for the given live commit.
func statusJSON(commit string) string {
	return `{"build":{"commit":"` + commit + `","dirty":false,"time":"2026-12-15T11:56:00Z"},
"machine":"3d8d1234","store":{"ok":true,"latency_ms":41,
"counts":{"pending":3,"confirmed_unreported":5,"dropped":12,"bounced":1,"sheet_pending":0},
"last_summary":{"sent_at":"2026-12-14T06:02:00Z","rows":7}},
"feed":{"read_at":"2026-12-15T11:00:00Z","bookable":23,"busy":false},
"sheet_id":"sheet-123"}`
}

// regServer is a stand-in registration service. hits counts requests, so a
// test can state that none were made.
func regServer(t *testing.T, body string, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/status" || r.Header.Get("Authorization") != "Bearer status-secret" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
}

// systemServer wires a Server to the two fakes, with the admin app's own build
// pinned to adminLiveSHA (tests otherwise run as a development build).
func systemServer(t *testing.T, ghURL, regURL string) *Server {
	t.Helper()
	oldCommit, oldTime := buildCommit, buildTime
	buildCommit, buildTime = adminLiveSHA, "2026-11-08T14:05:00Z"
	t.Cleanup(func() { buildCommit, buildTime = oldCommit, oldTime })
	s := testServer(t, ghURL)
	s.regURL = regURL
	s.statusToken = "status-secret"
	return s
}

func getSystem(t *testing.T, s *Server) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, signedIn(t, s, http.MethodGet, "/system", nil))
	return rec
}

func mustContain(t *testing.T, body string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(body, w) {
			t.Errorf("page lacks %q", w)
		}
	}
}

func TestSystemRequiresSignIn(t *testing.T) {
	fake := systemFake(t)
	gh := httptest.NewServer(fake.Handler())
	defer gh.Close()
	var hits atomic.Int32
	reg := regServer(t, statusJSON(regLiveSHA), &hits)
	defer reg.Close()
	s := systemServer(t, gh.URL, reg.URL)

	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/system", nil))
	if !strings.Contains(rec.Body.String(), "Sign in with GitHub") {
		t.Errorf("anonymous request did not get the sign-in page:\n%s", rec.Body.String())
	}
	if calls := fake.Calls(); len(calls) != 0 {
		t.Errorf("GitHub was asked before sign-in: %v", calls)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("registration service was asked %d times before sign-in", n)
	}
}

func TestSystemPage(t *testing.T) {
	fake := systemFake(t)
	gh := httptest.NewServer(fake.Handler())
	defer gh.Close()
	var hits atomic.Int32
	reg := regServer(t, statusJSON(regLiveSHA), &hits)
	defer reg.Close()
	s := systemServer(t, gh.URL, reg.URL)

	rec := getSystem(t, s)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	mustContain(t, body,
		`href="/system"`,
		"aaaaaaa", "bbbbbbb", // both live short SHAs
		"admin: footer build line", "registration: attendee addresses",
		"c0ffee0", "d00d1e5",
		"up to date", "newer changes on main",
		"https://github.com/arc42/site/compare/"+regLiveSHA+"...main",
		"arc42-registration", "arc42-trainings-admin",
		"https://fly.io/apps/arc42-registration",
		"https://github.com/arc42/site/actions/workflows/registration-app.yml",
		"https://github.com/arc42/site/actions/workflows/deploy-admin-app.yml",
		"https://app.turso.tech", "https://app.brevo.com",
		"https://docs.google.com/spreadsheets/d/sheet-123",
		"3 waiting for confirmation", "5 confirmed", "12 dropped", "1 bounced",
		"sheet rows pending: 0", "7 rows", "23 bookable",
		"41 ms",
		// Berlin time: 11:56 UTC is 12:56 in December.
		"15.12.2026 12:56",
		"checked ",
	)
	// The admin app's compare is a separate call from the registration one;
	// both live SHAs reach GitHub, neither is empty.
	var compares []string
	for _, c := range fake.Calls() {
		if strings.Contains(c, "/compare/") {
			compares = append(compares, c)
		}
	}
	if len(compares) != 2 {
		t.Errorf("want two compare calls, got %v", compares)
	}
}

func TestSystemPageSurvivesDeadRegistrationService(t *testing.T) {
	fake := systemFake(t)
	gh := httptest.NewServer(fake.Handler())
	defer gh.Close()
	var hits atomic.Int32
	reg := regServer(t, statusJSON(regLiveSHA), &hits)
	reg.Close()
	s := systemServer(t, gh.URL, reg.URL)

	rec := getSystem(t, s)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body.String())
	}
	mustContain(t, rec.Body.String(), "not reachable",
		"admin: footer build line", "registration: attendee addresses", "aaaaaaa")
}

func TestSystemPageSlowRegistrationService(t *testing.T) {
	fake := systemFake(t)
	gh := httptest.NewServer(fake.Handler())
	defer gh.Close()
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(5 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer reg.Close()
	s := systemServer(t, gh.URL, reg.URL)

	start := time.Now()
	rec := getSystem(t, s)
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("page took %s with a hanging registration service", took)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	mustContain(t, rec.Body.String(), "not reachable")
}

func TestSystemPageUnknownBuild(t *testing.T) {
	fake := systemFake(t)
	gh := httptest.NewServer(fake.Handler())
	defer gh.Close()
	var hits atomic.Int32
	reg := regServer(t, statusJSON(""), &hits)
	defer reg.Close()
	s := systemServer(t, gh.URL, reg.URL)

	rec := getSystem(t, s)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	mustContain(t, rec.Body.String(), "unknown")
	for _, c := range fake.Calls() {
		if strings.Contains(c, "/compare/...") {
			t.Errorf("compare called with an empty base: %s", c)
		}
		if strings.Contains(c, "/compare/") && !strings.Contains(c, adminLiveSHA) {
			t.Errorf("compare called for something other than the admin build: %s", c)
		}
	}
}

func TestSystemPageGitHubError(t *testing.T) {
	fake := systemFake(t)
	// The fake has no switch for a failing endpoint, so the commits listing is
	// intercepted in front of it.
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/commits") {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "boom from github"})
			return
		}
		fake.Handler().ServeHTTP(w, r)
	}))
	defer gh.Close()
	var hits atomic.Int32
	reg := regServer(t, statusJSON(regLiveSHA), &hits)
	defer reg.Close()
	s := systemServer(t, gh.URL, reg.URL)

	rec := getSystem(t, s)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	mustContain(t, rec.Body.String(), "boom from github", "3 waiting for confirmation", "bbbbbbb")
}

func TestSystemPageNotConfigured(t *testing.T) {
	fake := systemFake(t)
	gh := httptest.NewServer(fake.Handler())
	defer gh.Close()
	var hits atomic.Int32
	reg := regServer(t, statusJSON(regLiveSHA), &hits)
	defer reg.Close()
	s := systemServer(t, gh.URL, reg.URL)
	s.statusToken = ""

	rec := getSystem(t, s)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	mustContain(t, rec.Body.String(), "not configured", "admin: footer build line")
	if n := hits.Load(); n != 0 {
		t.Errorf("registration service was asked %d times without a token", n)
	}
}

func TestSystemPageStoreDown(t *testing.T) {
	fake := systemFake(t)
	gh := httptest.NewServer(fake.Handler())
	defer gh.Close()
	var hits atomic.Int32
	// What the service sends when Turso fails: no counts, no last_summary.
	reg := regServer(t, `{"build":{"commit":"`+regLiveSHA+`","time":"2026-12-15T11:56:00Z"},
"store":{"ok":false,"error":"turso: connection refused","latency_ms":0},
"feed":{"read_at":"","bookable":0,"busy":false}}`, &hits)
	defer reg.Close()
	s := systemServer(t, gh.URL, reg.URL)

	rec := getSystem(t, s)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	body := rec.Body.String()
	mustContain(t, body, "not reachable", "turso: connection refused")
	for _, bad := range []string{"Weekly summary", "none sent yet", "no summary on record"} {
		if strings.Contains(body, bad) {
			t.Errorf("store is down, yet the page says %q", bad)
		}
	}
}

func TestSystemPageGitHubTimeout(t *testing.T) {
	fake := systemFake(t)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/commits") {
			select {
			case <-time.After(5 * time.Second):
			case <-r.Context().Done():
			}
			return
		}
		fake.Handler().ServeHTTP(w, r)
	}))
	defer gh.Close()
	var hits atomic.Int32
	reg := regServer(t, statusJSON(regLiveSHA), &hits)
	defer reg.Close()
	s := systemServer(t, gh.URL, reg.URL)

	rec := getSystem(t, s)
	mustContain(t, rec.Body.String(), "GitHub did not answer: no answer within 3s")
}
