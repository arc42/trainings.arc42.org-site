// Package web is the HTTP surface: POST /submit takes the form, GET /confirm
// shows a page with a button, POST /confirm confirms. Nothing here keeps
// state between requests.
package web

import (
	"context"
	"embed"
	"html/template"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"arc42-registration/internal/config"
	"arc42-registration/internal/feed"
	"arc42-registration/internal/intake"
	"arc42-registration/internal/send"
	"arc42-registration/internal/store"
	"arc42-registration/internal/token"
)

// chromeText is the wording of the frame around every page (pages/_frame.html):
// masthead link, progress bar. The footer is English on the site in both
// languages, so it is here too.
var chromeText = map[string]map[string]string{
	"de": {"Home": "/de/", "DatesPath": "/de/#training-dates", "Dates": "Termine",
		"Progress": "Fortschritt der Anmeldung", "Step1": "Formular", "Step2": "E-Mail bestätigen", "Step3": "Angemeldet", "Done": "erledigt"},
	"en": {"Home": "/", "DatesPath": "/#training-dates", "Dates": "Training dates",
		"Progress": "Registration progress", "Step1": "Form", "Step2": "Confirm e-mail", "Step3": "Registered", "Done": "done"},
}

// frame adds what pages/_frame.html needs to a page's own data.
func (s *Server) frame(lang, title string, data map[string]any) map[string]any {
	if _, ok := chromeText[lang]; !ok {
		lang = "de"
	}
	data["Lang"], data["Title"], data["Site"], data["C"] = lang, title, s.d.Cfg.SiteURL, chromeText[lang]
	return data
}

//go:embed pages/*.html
var pageFiles embed.FS

var pages = template.Must(template.ParseFS(pageFiles, "pages/*.html"))

type Deps struct {
	Cfg     config.Config
	Checker *intake.Checker
	Feed    intake.Lookuper
	Sealer  *token.Sealer
	Sender  send.Sender
	NewID   func() string
	Log     *log.Logger
	// RecipientLimiter caps confirmation mails per registrant address, so a
	// script rotating IPs cannot make the service mail one inbox without
	// end. nil means no cap. The back office still gets every submission.
	RecipientLimiter *intake.Limiter
	// CorrectionLimiter counts corrections per registration id. The token on
	// the page is stateless and can be replayed; this is what holds a
	// registration to maxCorrections. In memory: a restart forgets, and the
	// correction window bounds what that can cost.
	CorrectionLimiter *intake.Limiter
	// Store keeps the registrations until they are reported, and which are
	// confirmed, and wrong codes (package store). nil behaves like a store
	// that is down: submits fail, links still confirm, codes are refused.
	Store store.Store
	// Summary is asked on every request whether the weekly summary is due
	// (package summary). nil: no summaries, as in most handler tests.
	Summary interface{ Kick() }
	// FeedState reports the feed cache for /status (feed.Feed). nil: the
	// feed section is empty. Separate from Feed, which answers lookups.
	FeedState interface{ State() feed.State }
	// Sheet takes a confirmed registration's rows (package sheet). nil: no
	// sheet, as in test deployments and most handler tests.
	Sheet Sheet
	// Deliveries takes Brevo's delivery failures as rows of the sheet's
	// Zustellung tab (events.go). nil: no sheet.
	Deliveries Deliveries
	Now        func() time.Time
}

type Sheet interface {
	Append(ctx context.Context, rec store.Record) error
}

type Server struct {
	d  Deps
	bg sync.WaitGroup // sheet appends still running
}

// Wait blocks until background work has finished. For tests and shutdown.
func (s *Server) Wait() { s.bg.Wait() }

func New(d Deps) *Server {
	if d.NewID == nil {
		d.NewID = intake.NewID
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Server{d: d}
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("arc42 registration service. The form is on https://trainings.arc42.org/anmeldung/.\n"))
	})
	mux.HandleFunc("POST /submit", s.handleSubmit)
	mux.HandleFunc("GET /confirm", s.handleConfirmPage)
	mux.HandleFunc("POST /confirm", s.handleConfirm)
	mux.HandleFunc("POST /correct", s.handleCorrect)
	mux.HandleFunc("POST /code", s.handleCode)
	// Only with a token: a deployment without the webhook has no open
	// endpoint that writes to the store (spec 2026-10-30).
	if s.d.Cfg.WebhookToken != "" {
		mux.HandleFunc("POST /brevo/events", s.handleBrevoEvents)
	}
	// Every request, /healthz included, is the summary's clock: there is no
	// scheduler, and the Monday ping from cron-job.org is a plain GET
	// /healthz (spec 2026-10-25, 7.1). Kick returns at once.
	//
	// /status is the exception and is answered before Kick: a status read
	// that started the weekly summary would change what it reports (spec
	// 2026-12-15). It is not in the mux, so a refused request, or no token
	// configured, gets the mux's own 404 and the route's existence stays
	// hidden.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/status" {
			if s.statusAuthorized(r) {
				s.handleStatus(w, r)
				return
			}
		} else if s.d.Summary != nil {
			s.d.Summary.Kick()
		}
		mux.ServeHTTP(w, r)
	})
}

// sendTimeout bounds one mail send including its retry, so a mail provider outage
// turns into the fail page within seconds rather than a hanging browser.
const sendTimeout = 15 * time.Second

func (s *Server) send(ctx context.Context, m send.Message) error {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	return s.d.Sender.Send(ctx, m)
}

// Pages on the site the service redirects to, per language.
var sitePages = map[string]map[string]string{
	"success":   {"de": "/anmeldung-erfolg/", "en": "/registration-success/"},
	"fail":      {"de": "/anmeldung-fail/", "en": "/registration-fail/"},
	"confirmed": {"de": "/anmeldung-bestaetigt/", "en": "/registration-confirmed/"},
}

func (s *Server) redirect(w http.ResponseWriter, r *http.Request, page, lang string) {
	if lang != "en" {
		lang = "de"
	}
	http.Redirect(w, r, s.d.Cfg.SiteURL+sitePages[page][lang], http.StatusSeeOther)
}

// clientIP prefers Fly-Client-IP, which fly's proxy sets to the real client
// address. It is only trustworthy behind fly; locally RemoteAddr is used.
func clientIP(r *http.Request) string {
	if ip := r.Header.Get("Fly-Client-IP"); ip != "" {
		return ip
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// noStore keeps the confirm pages out of caches and, via no-referrer, keeps
// the token in their URL from leaking to any page they link to.
func noStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
}
