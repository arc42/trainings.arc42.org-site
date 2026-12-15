package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
)

// TestDumpPreview is a developer aid, not a check: it writes the rendered forms
// to disk so they can be opened in a browser. Skipped unless PREVIEW_DIR is set.
func TestDumpPreview(t *testing.T) {
	dir := os.Getenv("PREVIEW_DIR")
	if dir == "" {
		t.Skip("set PREVIEW_DIR to dump rendered pages")
	}
	gh, _ := fakeGitHub(t)
	defer gh.Close()
	s := testServer(t, gh.URL)

	for name, target := range map[string]string{
		"date-new.html":    "/dates/new",
		"date-edit.html":   "/dates/msa-a",
		"course-new.html":  "/courses/new",
		"course-edit.html": "/courses/msa",
		"courses.html":     "/courses",
		"confirm.html":     "/dates/msa-a/delete",
		"list.html":        "/",
		"system.html":      "/system",
	} {
		rec := httptest.NewRecorder()
		s.Routes().ServeHTTP(rec, signedIn(t, s, http.MethodGet, target, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s -> %d: %s", target, rec.Code, rec.Body.String())
		}
		if err := os.WriteFile(dir+"/"+name, rec.Body.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The sign-in page: same route, no session.
	rec0 := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec0, httptest.NewRequest(http.MethodGet, "/", nil))
	if err := os.WriteFile(dir+"/login.html", rec0.Body.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	// The denied page has no route of its own — it is rendered from the OAuth
	// callback — so drive the handler directly.
	rec := httptest.NewRecorder()
	s.renderDenied(rec, "curious-visitor")
	if err := os.WriteFile(dir+"/denied.html", rec.Body.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	// Review & propose needs something to review, so it gets its own server
	// with one edit already made — the "few seats left" case the change report
	// was built for.
	s2 := testServer(t, gh.URL)
	s2.Routes().ServeHTTP(httptest.NewRecorder(),
		signedIn(t, s2, http.MethodPost, "/dates/msa-a", url.Values{
			"course_id": {"msa"}, "id": {"msa-a"}, "code": {"26-01 MSA"},
			"start": {"2026-01-01"}, "end": {"2026-01-02"}, "city": {"München"},
			"country": {"DE"}, "language": {"de"}, "format": {"public"},
			"availability": {"few seats"}, "confirm_warnings": {"1"},
		}))
	recP := httptest.NewRecorder()
	s2.Routes().ServeHTTP(recP, signedIn(t, s2, http.MethodGet, "/propose", nil))
	if err := os.WriteFile(dir+"/propose.html", recP.Body.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	// A course added in this draft: its id is still editable and it can be
	// removed again. Then the same course with a date, where the id is fixed.
	s3 := testServer(t, gh.URL)
	s3.Routes().ServeHTTP(httptest.NewRecorder(),
		signedIn(t, s3, http.MethodPost, "/courses/new", courseForm("maispec")))
	dumpPage(t, s3, dir, "course-draft.html", "/courses/maispec")
	dumpPage(t, s3, dir, "course-remove.html", "/courses/maispec/delete")
	s3.Routes().ServeHTTP(httptest.NewRecorder(),
		signedIn(t, s3, http.MethodPost, "/dates/new", dateFormFor("maispec")))
	dumpPage(t, s3, dir, "course-draft-dates.html", "/courses/maispec")

	css, err := assets.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/static/app.css", css, 0o644); err != nil {
		t.Fatal(err)
	}
}

func dumpPage(t *testing.T, s *Server, dir, name, target string) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, signedIn(t, s, http.MethodGet, target, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("%s -> %d: %s", target, rec.Code, rec.Body.String())
	}
	if err := os.WriteFile(dir+"/"+name, rec.Body.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}
