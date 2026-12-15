# System page Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A read-only "System" page in the admin app showing each app's live build vs. main, recent commits, registration-service/Turso/feed health and registration counts.

**Architecture:** The registration service gains a build stamp and a token-protected `GET /status` (JSON) that reports on itself, its Turso store and its feed cache. The admin app gains a GitHub commits/compare reader, a small client for `/status`, and a `/system` page that runs all probes concurrently with per-probe timeouts.

**Tech Stack:** Go 1.23 stdlib (`net/http`, `html/template`, `crypto/subtle`), existing `internal/gh` and `internal/ghfake` in the admin app, the existing Turso pipeline client in the registration service.

**Spec:** `docs/superpowers/specs/2026-12-15-system-status-page-design.md` (read it before any task).

## Global Constraints

- Read-only: no route added here writes anything, sends mail, or triggers the weekly summary.
- Numbers only: `/status` and the System page never carry a name, address, email or registration ID.
- `/healthz` in both apps stays byte-for-byte as it is.
- New secret `STATUS_TOKEN` in both apps; never in `fly.toml` (public repo). Unset means: registration service has no `/status` route; admin page shows "not configured".
- `/status` answers **404** (same as an unknown path) without a valid `Authorization: Bearer <token>`; token compared with `crypto/subtle.ConstantTimeCompare`.
- Admin probes: each bounded by **3 s**; registration service's store query bounded by **2 s**.
- Comments explain why (house style, see `CLAUDE.md`); no em-dashes in user-visible copy.
- Gates: `make reg-check` and `make app-check` must pass after every task touching that app.

## Review Focus

1. Registration service down or slow: System page still renders within ~3 s, section shows "not reachable" with the error. (Task 7 test `TestSystemPageSurvivesDeadRegistrationService`, `...SlowRegistrationService`.)
2. `/status` on a Monday after 07:00 must not call `Summary.Kick()`. (Task 4 test `TestStatusDoesNotKickSummary`.)
3. Dev/dirty/unstamped build: "main ahead" shows "unknown", no GitHub compare call with an empty SHA. (Task 7 test `TestSystemPageUnknownBuild`.)
4. GitHub error (expired token, rate limit): commit lists show the error, rest of page renders. (Task 7 test `TestSystemPageGitHubError`.)
5. Turso down: `/status` still 200 with `store.ok=false` and build/feed filled. (Task 4 test `TestStatusStoreDown`.)

---

### Task 1: Registration service build stamp

**Files:**
- Create: `registration-app/internal/build/build.go`, `registration-app/internal/build/build_test.go`
- Modify: `registration-app/Dockerfile`, `.github/workflows/registration-app.yml` (deploy step), `Makefile` (`reg-deploy`)

**Interfaces:**
- Produces: `package build`; unexported `var commit, stamped string` set by ldflags; `type Info struct { Commit string; Dirty bool; Time time.Time }` (Commit full SHA without `-dirty`, empty for a dev build; Time zero if unparseable/empty); `func Current() Info`.

- [ ] **Step 1: Write failing tests** `TestCurrentDevBuild` (both vars empty: `Commit==""`, `Time.IsZero()`), `TestCurrentStamped` (set `commit="abc123-dirty"`, `stamped="2026-12-15T11:56:02Z"`: `Commit=="abc123"`, `Dirty`, `Time` equals that instant in UTC).
- [ ] **Step 2:** `go test ./internal/build` fails (package missing).
- [ ] **Step 3: Implement** `Current()`, mirroring `admin-app/internal/web/build.go` (copy its comment on why ldflags, not `debug.ReadBuildInfo`).
- [ ] **Step 4: Stamp it.** Dockerfile: `ARG GIT_SHA=""`, `ARG BUILD_TIME=""`, ldflags `-s -w -X arc42-registration/internal/build.commit=${GIT_SHA} -X arc42-registration/internal/build.stamped=${BUILD_TIME}`. Workflow deploy: `flyctl deploy --remote-only --build-arg GIT_SHA="$GITHUB_SHA" --build-arg BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)"`. Makefile `reg-deploy`: same build args, SHA from `git rev-parse HEAD` plus `-dirty` when `git status --porcelain -- $(REG_DIR)` is non-empty (as `fly-deploy` does).
- [ ] **Step 5:** `make reg-check` passes; `docker build --build-arg GIT_SHA=x registration-app` is not required.
- [ ] **Step 6: Commit** `registration: build stamp`.

### Task 2: Store counts and last summary

**Files:**
- Modify: `registration-app/internal/store/store.go` (interface + Memory), `registration-app/internal/store/turso.go`, `registration-app/internal/store/store_test.go`

**Interfaces:**
- Produces on `store.Store`:
  - `type Counts struct { Pending, ConfirmedUnreported, Dropped, Bounced, SheetPending int }`
  - `Counts(ctx context.Context) (Counts, error)`: Pending = status pending; ConfirmedUnreported = confirmed and `ReportedAt` zero; Dropped = status dropped; Bounced = `BouncedAt` non-zero; SheetPending = confirmed and `SheetAt` zero.
  - `type SentSummary struct { SentAt time.Time; Rows int }`
  - `LastSent(ctx context.Context) (SentSummary, bool, error)`: the summaries row with the latest non-null `sent_at`.
- Memory store starts keeping `rows` in `SummarySent` (today discarded as `_ int`).
- Any other type implementing `store.Store` in the module (grep `store.Store` in tests/fakes) gains the two methods.

- [ ] **Step 1: Failing tests** in the shared `contract(t, s, id)` path or a new `TestMemoryCounts`: save one pending, one confirmed (SheetAt zero, ReportedAt zero), one confirmed with SheetAt and ReportedAt set, one dropped, mark one bounced; assert `Counts == {Pending:1, ConfirmedUnreported:1, Dropped:1, Bounced:1, SheetPending:1}`. After `SummarySent(ctx, week, at, from, to, 7)`, `LastSent` returns `SentAt==at`, `Rows==7`, ok. Empty store: `LastSent` ok=false. Add a pipeline-protocol test (pattern of `TestTursoSpeaksThePipelineProtocol`) asserting Counts issues one `SELECT` with no record columns (no `last_name`, `email`) and parses a one-row result.
- [ ] **Step 2:** tests fail (methods missing).
- [ ] **Step 3: Implement.** Turso Counts: one aggregate statement, e.g. `SELECT sum(status='pending'), sum(status='confirmed' AND reported_at IS NULL), sum(status='dropped'), sum(bounced_at IS NOT NULL), sum(status='confirmed' AND sheet_at IS NULL) FROM registrations` (NULL sums read as 0). LastSent: `SELECT sent_at, rows FROM summaries WHERE sent_at IS NOT NULL ORDER BY sent_at DESC LIMIT 1`.
- [ ] **Step 4:** `make reg-check` passes.
- [ ] **Step 5: Commit** `registration: store counts and last sent summary`.

### Task 3: Feed cache state

**Files:**
- Modify: `registration-app/internal/feed/feed.go`, `registration-app/internal/feed/feed_test.go`

**Interfaces:**
- Produces: `type State struct { ReadAt time.Time; Bookable int }` and `func (f *Feed) State() State`. Reads the cache under `f.mu`, never fetches. `ReadAt` = `fetchedAt` (zero = not read since start). `Bookable` = entries whose classification at `f.now()` is `Bookable` (reuse the classifier `Lookup` uses; do not duplicate the rule).

- [ ] **Step 1: Failing tests** `TestStateBeforeFirstRead` (new Feed: zero ReadAt, Bookable 0, and the fake HTTP server records **no** request), `TestStateAfterLookup` (feed with one open future date, one past date, one cancelled: after a `Lookup`, ReadAt == the clock, Bookable == 1).
- [ ] **Step 2:** fail. **Step 3:** implement. **Step 4:** `make reg-check`. **Step 5: Commit** `registration: feed cache state`.

### Task 4: `GET /status` on the registration service

**Files:**
- Create: `registration-app/internal/web/status.go`, `registration-app/internal/web/status_test.go`
- Modify: `registration-app/internal/web/server.go` (Deps, Routes), `registration-app/internal/config/config.go` (+test), `registration-app/main.go` (wire feed, machine id), `registration-app/README.md` (endpoint table, secrets table)

**Interfaces:**
- Consumes: `build.Current()` (Task 1), `store.Store.Counts/LastSent` (Task 2), `(*feed.Feed).State()` (Task 3).
- Produces (the JSON contract the admin app reads in Task 6; additive-only from here on):

```json
{"build":{"commit":"<sha or empty>","dirty":false,"time":"<RFC3339 or empty>"},
 "machine":"<FLY_MACHINE_ID or empty>",
 "store":{"ok":true,"error":"","latency_ms":41,
          "counts":{"pending":0,"confirmed_unreported":0,"dropped":0,"bounced":0,"sheet_pending":0},
          "last_summary":{"sent_at":"<RFC3339>","rows":7}},
 "feed":{"read_at":"<RFC3339 or empty>","bookable":23},
 "sheet_id":"<SHEET_ID or empty>"}
```
  `sheet_pending` omitted (`*int` nil) when no sheet is configured; `last_summary` null when none sent; `store.counts` null when `ok` is false.
- Config: `StatusToken string` from `STATUS_TOKEN`; `MachineID string` from `FLY_MACHINE_ID`.
- Deps: `Feed interface{ State() feed.State }` (nil-safe: feed section zero).

- [ ] **Step 1: Failing tests** (`status_test.go`):
  - `TestStatusNotRoutedWithoutToken`: `Cfg.StatusToken==""`, GET `/status` with any header → 404.
  - `TestStatusRefusesWrongToken`: no header → 404; `Bearer wrong` → 404; body equals the mux's normal 404 body.
  - `TestStatusReports`: Memory store with known records, feed stub `State{ReadAt:t, Bookable:23}`, `SheetID:"sid"`, sheet configured → 200, `Content-Type: application/json`, decoded counts match, `feed.bookable==23`, `sheet_id=="sid"`, `store.ok`.
  - `TestStatusStoreDown`: store whose Counts returns an error → 200, `store.ok==false`, `store.error` non-empty, `build` and `feed` still present.
  - `TestStatusDoesNotKickSummary`: `Deps.Summary` is a counter; GET `/status` (valid token) leaves it at 0, GET `/healthz` increments it.
  - `TestStatusCarriesNoPersonalData`: records with distinctive name/email/ID; response body contains none of them.
- [ ] **Step 2:** fail.
- [ ] **Step 3: Implement.** In `Routes`, build the Kick wrapper so `/status` is served by its own handler *before* the Kick call (e.g. outer handler: `if r.URL.Path == "/status" { statusHandler.ServeHTTP; return }`), with a comment pointing to the spec. Store calls under a 2 s context. `latency_ms` times the Counts call.
- [ ] **Step 4:** `make reg-check`.
- [ ] **Step 5:** README: endpoint row `GET /status` (token, 404 otherwise, read-only, does not kick the summary) and `STATUS_TOKEN` in the secrets table.
- [ ] **Step 6: Commit** `registration: token-protected /status`.

### Task 5: GitHub commits and compare in the admin app

**Files:**
- Create: `admin-app/internal/gh/commits.go`, `admin-app/internal/gh/commits_test.go`
- Modify: `admin-app/internal/ghfake/ghfake.go` (+ its options)

**Interfaces:**
- Produces in `package gh`:
  - `type Commit struct { SHA, Short, Subject string; Date time.Time; URL string }` (Subject = first line of the message; Short = 7 chars).
  - `func (c *Client) RecentCommits(ctx context.Context, path string, n int) ([]Commit, error)` → `GET /repos/{o}/{r}/commits?sha=main&path=<path>&per_page=<n>`.
  - `func (c *Client) Touches(ctx context.Context, base, head string, prefixes []string) (bool, error)` → `GET /repos/{o}/{r}/compare/{base}...{head}`; true when any `files[].filename` has one of the prefixes (prefixes may be a directory `admin-app/` or a file path `.github/workflows/deploy-admin-app.yml`).
- ghfake: `Options.Commits map[string][]FakeCommit` (keyed by path) and `Options.CompareFiles []string`; serves both routes; anything else stays "unexpected".

- [ ] **Step 1: Failing tests:** `TestRecentCommits` (fake returns 2 commits with multi-line messages → Subjects are first lines, Short is 7 chars, request had `path=admin-app/`, `per_page=5`, `sha=main`); `TestTouches` (files `["registration-app/x.go"]` → prefixes `admin-app/` false, `registration-app/` true, workflow file path true when listed); `TestTouchesError` (fake 404 → error).
- [ ] **Step 2:** fail. **Step 3:** implement via `c.do`. **Step 4:** `make app-check`. **Step 5: Commit** `admin: read recent commits and compare from GitHub`.

### Task 6: Client for the registration service's `/status`

**Files:**
- Create: `admin-app/internal/regstatus/regstatus.go`, `admin-app/internal/regstatus/regstatus_test.go`
- Modify: `admin-app/internal/config/config.go` (+test): `StatusToken` from `STATUS_TOKEN` (optional), `RegistrationURL` from `REGISTRATION_URL` default `https://register.arc42.org`.

**Interfaces:**
- Produces: `type Report` mirroring Task 4's JSON (fields: `Build{Commit string; Dirty bool; Time string}`, `Machine string`, `Store{OK bool; Error string; LatencyMS int; Counts *Counts; LastSummary *Summary}`, `Feed{ReadAt string; Bookable int}`, `SheetID string`; `Counts.SheetPending *int`). `func Fetch(ctx context.Context, client *http.Client, baseURL, token string) (Report, time.Duration, error)`: GET `<baseURL>/status` with bearer token; returns round-trip duration; non-200 → error naming the status (404 → "token rejected or /status not enabled").

- [ ] **Step 1: Failing tests:** `TestFetchDecodes` (httptest server checks the Authorization header, returns the Task 4 example JSON → fields decoded, duration > 0); `TestFetch404` (error mentions token); `TestFetchHonoursContext` (server sleeps 200 ms, ctx timeout 50 ms → error, returns in < 150 ms).
- [ ] **Step 2:** fail. **Step 3:** implement. **Step 4:** `make app-check`. **Step 5: Commit** `admin: client for the registration service status`.

### Task 7: `/system` page

**Files:**
- Create: `admin-app/internal/web/handlers_system.go`, `admin-app/internal/web/handlers_system_test.go`, `admin-app/internal/web/templates/system.gohtml`
- Modify: `admin-app/internal/web/server.go` (route `GET /system` via `s.authed`, `pages` list, Server fields `statusClient *http.Client`, `regURL`, `statusToken` from cfg), `admin-app/internal/web/templates/layout.gohtml` (nav: `<a href="/system">System</a>` after Courses), `admin-app/static/app.css` if needed, `admin-app/README.md` (route table, `STATUS_TOKEN`, `REGISTRATION_URL`).

**Interfaces:**
- Consumes: `gh.Client.RecentCommits/Touches` (Task 5), `regstatus.Fetch` (Task 6), `currentBuild()` (existing).
- Handler signature as the others: `func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request, sess Session, client *gh.Client)`.
- App table (constant in `handlers_system.go`): admin = folder `admin-app/`, workflow `.github/workflows/deploy-admin-app.yml`, fly app `arc42-trainings-admin`; registration = `registration-app/`, `.github/workflows/registration-app.yml`, `arc42-registration`.
- Probes run in parallel (one goroutine each: admin commits, admin touches, reg commits, reg touches after its live SHA is known, reg status), each under `context.WithTimeout(r.Context(), 3*time.Second)`. The reg "touches" probe needs the live SHA from `/status`; run it after Fetch returns within the same budget.
- "Main ahead" values: `up to date`, `newer changes on main` (link to `https://github.com/<repo>/compare/<live>...main`), `unknown` (empty or dirty live commit, or probe failed; never call Touches with an empty base).
- Links: `https://fly.io/apps/<app>`, `https://github.com/<repo>/actions/workflows/<workflow file>`, `https://app.turso.tech`, `https://app.brevo.com`, sheet `https://docs.google.com/spreadsheets/d/<sheet_id>` only when `sheet_id` non-empty.
- Times shown in Europe/Berlin, `02.01.2006 15:04`; page shows "checked <time>".

- [ ] **Step 1: Failing tests** (use `testServer`, `signedIn`, `fakeGitHubWith`/ghfake with Commits and CompareFiles, an httptest registration service):
  - `TestSystemRequiresSignIn`: unsigned GET `/system` shows the login page, no probe hits the fakes.
  - `TestSystemPage`: both fakes healthy → 200; body contains both short SHAs, a commit subject of each app, `newer changes on main` for the app whose folder is in CompareFiles and `up to date` for the other, the counts, `arc42-registration`, nav link `/system`.
  - `TestSystemPageSurvivesDeadRegistrationService`: reg server closed → 200, `not reachable`, GitHub sections still filled.
  - `TestSystemPageSlowRegistrationService`: reg server sleeps 5 s → handler returns in < 4 s with `not reachable`.
  - `TestSystemPageUnknownBuild`: reg build commit empty → `unknown`, ghfake records no compare call with an empty base.
  - `TestSystemPageGitHubError`: ghfake answers commits with 500 → page 200, error shown in the commits area, reg section still filled.
  - `TestSystemPageNotConfigured`: empty `StatusToken` → `not configured`, no request to the reg server.
- [ ] **Step 2:** fail.
- [ ] **Step 3: Implement** handler, template (house style of `courselist.gohtml`), nav, CSS.
- [ ] **Step 4:** `make app-check`; also run the demo (`cmd/demo`) once if it renders the nav, and make sure it does not break (ghfake answers the new routes).
- [ ] **Step 5:** README updates.
- [ ] **Step 6: Commit** `admin: read-only System page`.

### Task 8: Rollout notes

**Files:**
- Modify: `registration-app/README.md` and `admin-app/README.md` (a short "Enabling the System page" block: generate one token with `openssl rand -hex 32`, `flyctl secrets set STATUS_TOKEN=... -a arc42-registration` and `-a arc42-trainings-admin`, deploy order registration first).

- [ ] **Step 1:** write the block. **Step 2:** `make reg-check app-check`. **Step 3: Commit** `docs: enabling the System page`.
