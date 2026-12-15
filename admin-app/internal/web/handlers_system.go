package web

import (
	"context"
	"errors"
	"net/http"
	"path"
	"sync"
	"time"
	// The production image is FROM scratch and has no zoneinfo, so without
	// the embedded copy Europe/Berlin would not load there and every time on
	// the System page would silently fall back to UTC.
	_ "time/tzdata"

	"arc42-trainings-admin/internal/gh"
	"arc42-trainings-admin/internal/regstatus"
)

// deployedApp is one of the two programs the System page reports on. Folder
// and Workflow are both prefixes for "is main ahead of live": each deploy
// workflow also redeploys when it changes itself.
type deployedApp struct {
	Name     string
	Folder   string
	Workflow string
	FlyApp   string
}

// WorkflowFile is the name GitHub's Actions URLs use for the workflow.
func (a deployedApp) WorkflowFile() string { return path.Base(a.Workflow) }

var (
	adminApp = deployedApp{
		Name: "Admin app", Folder: "admin-app/",
		Workflow: ".github/workflows/deploy-admin-app.yml", FlyApp: "arc42-trainings-admin",
	}
	registrationApp = deployedApp{
		Name: "Registration service", Folder: "registration-app/",
		Workflow: ".github/workflows/registration-app.yml", FlyApp: "arc42-registration",
	}
)

// probeTimeout bounds every outside call the page makes. The page is a
// convenience: a slow dependency shows as not reachable rather than holding a
// maintainer's browser, and never delays the app's real work.
const probeTimeout = 3 * time.Second

const recentCommits = 5

var berlin = mustLoadBerlin()

func mustLoadBerlin() *time.Location {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		panic(err) // cannot happen: time/tzdata is linked in
	}
	return loc
}

// berlinTime renders t the way the maintainers read times; zero is empty.
func berlinTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(berlin).Format("02.01.2006 15:04")
}

// berlinRFC3339 is berlinTime for the RFC 3339 strings the build stamp and
// /status carry. An unparseable value is shown as it came rather than hidden.
func berlinRFC3339(s string) string {
	if s == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return berlinTime(t)
}

// Values of appView.Ahead, shown verbatim.
const (
	aheadNo      = "up to date"
	aheadYes     = "newer changes on main"
	aheadUnknown = "unknown"
)

type commitView struct {
	Short, Subject, Date, URL string
}

// appView is one app's section: what runs, and what main has since.
type appView struct {
	App        deployedApp
	Live       string // full SHA; empty when not known
	LiveShort  string
	LiveDirty  bool
	Deployed   string // Berlin time
	Ahead      string
	AheadError string
	CompareURL string
	Commits    []commitView
	CommitsErr string
}

// regView is what the registration service said about itself.
type regView struct {
	Configured bool
	Error      string // non-empty: not reachable, with why
	TookMS     int64  // round trip as the admin app measured it
	Report     regstatus.Report
	SummaryAt  string
	FeedReadAt string
}

// liveCommit splits a build stamp into the SHA to compare against main. A
// dirty build or a missing stamp gives "", which means "unknown": there is no
// commit on main that describes what runs.
func liveCommit(commit string, dirty bool) string {
	if dirty {
		return ""
	}
	return commit
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request, sess Session, client *gh.Client) {
	b := currentBuild()
	admin := appView{App: adminApp, Live: b.Commit, LiveShort: b.Short, LiveDirty: b.Dirty,
		Deployed: berlinRFC3339(buildTime)}
	reg := appView{App: registrationApp}
	status := regView{Configured: s.statusToken != ""}

	// One goroutine per probe, each under its own deadline. They write to
	// disjoint fields, so the WaitGroup is the only synchronisation needed.
	var wg sync.WaitGroup
	probe := func(f func(ctx context.Context)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(r.Context(), probeTimeout)
			defer cancel()
			f(ctx)
		}()
	}
	probe(func(ctx context.Context) { s.fillCommits(ctx, client, &admin) })
	probe(func(ctx context.Context) { s.fillAhead(ctx, client, &admin, liveCommit(b.Commit, b.Dirty)) })
	probe(func(ctx context.Context) { s.fillCommits(ctx, client, &reg) })
	probe(func(ctx context.Context) {
		if !status.Configured {
			// Fetch would send "Bearer " with nothing after it; the service
			// would refuse it, and asking at all is pointless.
			reg.Ahead = aheadUnknown
			return
		}
		rep, took, err := regstatus.Fetch(ctx, s.statusClient, s.regURL, s.statusToken)
		if err != nil {
			status.Error = probeError(err)
			reg.Ahead = aheadUnknown
			return
		}
		status.Report = rep
		status.TookMS = took.Milliseconds()
		if rep.Store.LastSummary != nil {
			status.SummaryAt = berlinRFC3339(rep.Store.LastSummary.SentAt)
		}
		status.FeedReadAt = berlinRFC3339(rep.Feed.ReadAt)
		reg.Live, reg.LiveShort, reg.LiveDirty = rep.Build.Commit, short(rep.Build.Commit), rep.Build.Dirty
		reg.Deployed = berlinRFC3339(rep.Build.Time)
		// The compare needs the live SHA, so it runs here, after /status, on
		// what is left of the same deadline.
		s.fillAhead(ctx, client, &reg, liveCommit(rep.Build.Commit, rep.Build.Dirty))
	})
	wg.Wait()

	data := map[string]any{
		"Title": "System", "Login": sess.Login, "Wide": true,
		"Checked": berlinTime(s.now()),
		"Apps":    []appView{admin, reg},
		"Status":  status,
	}
	// The draft bar stays visible if there is unpublished work, but this page
	// does not load the dates just to show it.
	if d, ok := s.drafts.Get(sess.ID); ok {
		data["Draft"] = d
	}
	s.render(w, "system.gohtml", data)
}

// probeError is how a failed probe reads on the page. A timeout gets the same
// wording whichever probe hit it, rather than a transport error that names the
// request and buries the reason.
func probeError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "no answer within " + probeTimeout.String()
	}
	return err.Error()
}

func (s *Server) fillCommits(ctx context.Context, client *gh.Client, v *appView) {
	list, err := client.RecentCommits(ctx, v.App.Folder, recentCommits)
	if err != nil {
		v.CommitsErr = probeError(err)
		return
	}
	for _, c := range list {
		v.Commits = append(v.Commits, commitView{Short: c.Short, Subject: c.Subject,
			Date: berlinTime(c.Date), URL: c.URL})
	}
}

// fillAhead answers "has main changed this app since what runs?" as yes or no.
// It never asks GitHub with an empty base: /compare/...main is not a question
// GitHub answers meaningfully.
func (s *Server) fillAhead(ctx context.Context, client *gh.Client, v *appView, live string) {
	if live == "" {
		v.Ahead = aheadUnknown
		return
	}
	yes, err := client.Touches(ctx, live, "main", []string{v.App.Folder, v.App.Workflow})
	switch {
	case err != nil:
		v.Ahead, v.AheadError = aheadUnknown, probeError(err)
	case yes:
		v.Ahead = aheadYes
		v.CompareURL = "https://github.com/" + s.cfg.GitHubRepo + "/compare/" + live + "...main"
	default:
		v.Ahead = aheadNo
	}
}
