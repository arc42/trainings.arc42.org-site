package gh

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"arc42-trainings-admin/internal/ghfake"
)

func fakeClient(t *testing.T, o ghfake.Options) (*Client, *http.Request) {
	t.Helper()
	var last http.Request
	o.OnUnexpected = func(m, p string) { t.Errorf("unexpected call %s %s", m, p) }
	h := ghfake.New(o).Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last = *r.Clone(r.Context())
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "arc42", "trainings.arc42.org-site", "tok"), &last
}

func TestRecentCommits(t *testing.T) {
	when := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	c, last := fakeClient(t, ghfake.Options{Commits: map[string][]ghfake.FakeCommit{
		"admin-app/": {
			{SHA: "abcdef0123456789", Message: "admin: first\n\nlong body", Date: when, URL: "https://example.test/c/1"},
			{SHA: "1234567890abcdef", Message: "admin: second\nmore", Date: when.Add(-time.Hour)},
		},
	}})
	got, err := c.RecentCommits(context.Background(), "admin-app/", 5)
	if err != nil {
		t.Fatalf("RecentCommits: %v", err)
	}
	q := last.URL.Query()
	if q.Get("path") != "admin-app/" || q.Get("per_page") != "5" || q.Get("sha") != "main" {
		t.Errorf("query = %v", q)
	}
	if len(got) != 2 {
		t.Fatalf("got %d commits", len(got))
	}
	if got[0].Subject != "admin: first" || got[1].Subject != "admin: second" {
		t.Errorf("subjects = %q, %q", got[0].Subject, got[1].Subject)
	}
	if got[0].Short != "abcdef0" || len(got[1].Short) != 7 {
		t.Errorf("short = %q, %q", got[0].Short, got[1].Short)
	}
	if got[0].SHA != "abcdef0123456789" || !got[0].Date.Equal(when) || got[0].URL != "https://example.test/c/1" {
		t.Errorf("commit = %+v", got[0])
	}
}

func TestTouches(t *testing.T) {
	c, _ := fakeClient(t, ghfake.Options{CompareFiles: []string{
		"registration-app/x.go", ".github/workflows/deploy-admin-app.yml",
	}})
	ctx := context.Background()
	for _, tc := range []struct {
		prefixes []string
		want     bool
	}{
		{[]string{"admin-app/"}, false},
		{[]string{"registration-app/"}, true},
		{[]string{"admin-app/", ".github/workflows/deploy-admin-app.yml"}, true},
		{nil, false},
	} {
		got, err := c.Touches(ctx, "aaa", "bbb", tc.prefixes)
		if err != nil {
			t.Fatalf("Touches(%v): %v", tc.prefixes, err)
		}
		if got != tc.want {
			t.Errorf("Touches(%v) = %v, want %v", tc.prefixes, got, tc.want)
		}
	}
}

func TestTouchesError(t *testing.T) {
	// A fake for another repository answers 404, as GitHub does.
	srv := httptest.NewServer(ghfake.New(ghfake.Options{Repo: "someone/else"}).Handler())
	defer srv.Close()
	c := New(srv.URL, "arc42", "trainings.arc42.org-site", "tok")
	if _, err := c.Touches(context.Background(), "a", "b", []string{"admin-app/"}); err == nil {
		t.Error("Touches on a 404 returned no error")
	}
}

func TestTouchesEscapesRefs(t *testing.T) {
	c, last := fakeClient(t, ghfake.Options{CompareFiles: []string{"admin-app/x.go"}})
	got, err := c.Touches(context.Background(), "feature/a b", "x?y#z%", []string{"admin-app/"})
	if err != nil || !got {
		t.Fatalf("Touches = %v, %v", got, err)
	}
	want := "/repos/arc42/trainings.arc42.org-site/compare/feature%2Fa%20b...x%3Fy%23z%25"
	if p := last.URL.EscapedPath(); p != want {
		t.Errorf("request path = %q, want %q", p, want)
	}
	if last.URL.RawQuery != "" || last.URL.Fragment != "" {
		t.Errorf("ref leaked into query/fragment: %q", last.URL.String())
	}
}
