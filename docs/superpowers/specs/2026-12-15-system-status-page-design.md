# System page in the admin app: design

Status: proposed, 15 Dec 2026. Asked for by Gernot the same day.

## Why

On 15 Dec 2026 the registration service was deployed by CI within two
minutes of merging PR #92, and Gernot still believed the old version was
live: the only build marker anywhere is the admin app's footer, and the
admin app had not been redeployed. The registration service answers
`/healthz` with a bare `ok`, so nothing showed which version it runs.

More generally there is no single place that answers "what is running, and
is it okay?" for the two apps and what they depend on. Today that takes the
fly dashboard, GitHub Actions, the Turso console and the logs.

## What

A read-only page **System** in the admin app, a menu item next to Dates and
Courses, visible to signed-in maintainers only. It shows, per app and per
dependency, what is live and whether it answers. The footer's "Status" link
(status.arc42.org) stays as it is; the menu item is named System so the two
are not confused.

Sketch (layout is the builder's, contents are the requirement):

```
System                                                checked 12:14:03

Admin app             live  0780c0d  deployed 2026-11-08 15:05 UTC
                      main  has newer changes for this app  (or: up to date)
                      • 0780c0d Comments: drop stale consumer counts...
                      • ... (last 5 commits touching admin-app/)
                      fly: arc42-trainings-admin   [dashboard]  [Actions]

Registration service  live  e0176b8  deployed 2026-12-15 11:56 UTC   up to date
                      /status answered in 84 ms (machine 3d8d...)
                      • 4214827 Back-office mail: attendee addresses, ...
                      • ...
                      fly: arc42-registration      [dashboard]  [Actions]

Turso (EU)            reachable, 41 ms (as seen by the registration service)
                      registrations: 3 waiting for confirmation, 5 confirmed
                      and not yet in a summary, 12 dropped, 1 bounced
                      sheet rows pending: 0
                      last weekly summary: sent 2026-12-14 07:02, 7 rows

Course feed           last read 4 min ago, 23 bookable codes
                      (or: not read since the machine started)

Links                 fly · Turso · Brevo · GitHub Actions · back-office sheet
```

## Goals

- See at a glance which commit each app runs, when it was deployed, and
  whether `main` has newer commits for that app that are not live.
- The last five commit messages per app, first line only.
- Health of the registration service and of Turso, with response times.
- Registration **numbers** from Turso: counts by status, pending sheet rows,
  bounces, the last weekly summary.
- Links to the dashboards a maintainer would open next.

## Non-goals

- No individual registrations, no names, addresses or IDs. Numbers only
  (Gernot, 15 Dec 2026). A list would bring personal data into the admin app.
- No actions: no redeploy, no resend, no "send summary now". Read-only.
- No history or graphs. The page shows now.
- Not a replacement for status.arc42.org or for alerting.

## Anti-goals

- The page must never break or slow down the admin app's real work. A
  dependency that is down shows as down on this page; it does not make the
  page fail, and a slow one does not hold the page beyond a few seconds.
- The admin app gets no Turso credentials and no knowledge of its schema.
- `/healthz` stays as it is: fly's health check and the Monday summary ping
  depend on it.
- No unauthenticated endpoint that tells strangers how many registrations
  there are.

## Approaches considered

1. **The registration service reports on itself, behind a token (chosen).**
   A new `GET /status` on the registration service returns JSON: its build,
   Turso reachability and latency, the counts, the feed state. It answers
   only with `Authorization: Bearer <STATUS_TOKEN>`; the token is a fly
   secret in both apps. The admin app calls it server side and adds what it
   knows itself (its own build, GitHub). Turso stays private to the service
   that owns it; the counts are computed where the data lives.
2. **The admin app reads Turso directly** with its own read-only token.
   Rejected: it couples the admin app to the registration schema, and puts a
   credential with read access to personal data into a second app.
3. **A public `/status` with build info and counts, no token.** Simplest, but
   registration volume is business information and an unauthenticated
   endpoint advertises it. Rejected. (Build info alone could be public; it is
   not worth a second endpoint.)

## Design

### Registration service

- **Build stamp.** Same mechanism as the admin app (`admin-app/internal/web/build.go`):
  `GIT_SHA` and `BUILD_TIME` build args in `registration-app/Dockerfile`,
  passed by `.github/workflows/registration-app.yml` and by `make reg-deploy`
  (with the `-dirty` suffix as `make fly-deploy` does), stamped with
  `-ldflags -X`. Empty in tests and `go run`, reported as a development build.
- **`GET /status` does not trigger the weekly summary.** `Routes` in
  `web/server.go` calls `Summary.Kick()` before routing on every request,
  `/healthz` included. `/status` is routed around that: opening a read-only
  page on a Monday morning must not send the summary and delete the rows it
  reported (builder's check, settled as the designer's call).
- **`GET /status`**, registered only when the fly secret `STATUS_TOKEN` is
  set. Without the header, or with a wrong token, it answers 404 like any
  unknown path, so it does not advertise itself. Token comparison in
  constant time. JSON, additive-only like the feed (ADR-0004 spirit), roughly:

  ```json
  {
    "build": {"commit": "e0176b8...", "time": "2026-12-15T11:56:02Z"},
    "store": {"ok": true, "latency_ms": 41,
              "counts": {"pending": 3, "confirmed_unreported": 5,
                         "dropped": 12, "bounced": 1, "sheet_pending": 0},
              "last_summary": {"sent_at": "...", "rows": 7}},
    "feed":  {"ok": true, "read_at": "...", "codes": 23},
    "sheet_id": "..."
  }
  ```

  The JSON also carries the answering fly machine (`FLY_MACHINE_ID`): the
  build and the feed cache are per machine, and during a rolling deploy two
  machines can run different commits. The page shows it in small print.

  `store.ok: false` with an error string when Turso does not answer within
  its timeout; the other parts are still filled. Counts come from one
  aggregate query (`SELECT status, count(*) ... GROUP BY status` plus the
  sheet and bounce columns), never by loading records: the Memory store
  needs the same method for tests and `make reg-run`. Definitions:
  - `sheet_pending` counts **registrations**, not rows, with the rule the
    summary already uses (`summary.go`): confirmed and `sheet_at` empty, and
    only when the sheet is configured; otherwise the field is absent and the
    page says "sheet not configured".
  - `latency_ms` is timed inside the service around that query. The first
    statement after a process start also runs the schema setup
    (`turso.go`, `ensure`), so right after a resume it reads high; the page
    does not try to hide that.
  - `last_summary` needs a new store method returning `sent_at` and `rows`
    of the latest sent week. Turso has both columns; `LastSummary` today
    returns only `to_at`, and `Memory.SummarySent` discards `rows`, so the
    Memory store starts keeping it.
- **Feed state is the cache, never a fetch.** The feed is read lazily on a
  submit and cached per process for 5 minutes (`internal/feed`). `/status`
  reports the cache through a new accessor (time of the last successful
  read, number of bookable codes) and does not fetch: a fetch could take up
  to the feed's 5 s timeout and would add a side effect. "Not read since the
  machine started" is a normal state, common right after a deploy.
- `/healthz` is unchanged.

### Admin app

- **Route `GET /system`**, behind the existing maintainer wrapper; menu item
  "System" in `layout.gohtml` after Courses.
- Probes run concurrently, each with its own timeout (about 3 s); the page
  renders when all have returned or timed out. A failed probe renders as
  "not reachable" with the error, never as an error page.
- **Registration service:** `GET https://register.arc42.org/status` with the
  token from the admin app's fly secret `STATUS_TOKEN`; the admin app
  measures the round trip itself. Without the secret the section says
  "not configured".
- **GitHub**, with the signed-in maintainer's OAuth token through the
  existing `internal/gh` client:
  - last five commits touching each app's folder:
    `GET /repos/{owner}/{repo}/commits?sha=main&path=<folder>&per_page=5`,
    first line of the message, short SHA, date, link.
  - "is main ahead of live" per app, a **yes/no**, not a count:
    `GET /compare/{live}...main` and check whether any file in the range's
    `files` list is under the app's folder **or is the app's deploy
    workflow** (`deploy-admin-app.yml`, `registration-app.yml`): both
    workflows also redeploy on changes to themselves. The compare API lists
    files for the whole range only, so counting would cost one call per
    commit. Comparing SHAs directly does not work: CI deploys the merge
    commit, while the path-filtered history lists the branch commit. A dev
    or dirty build, or a registration service built before the build stamp
    exists, shows "unknown".
- **Admin app build:** the existing `currentBuild()`.
- **Links** (static, plus the sheet id from `/status`): fly dashboards for
  `arc42-trainings-admin` and `arc42-registration`, GitHub Actions for both
  workflows, Turso and Brevo dashboards, the back-office sheet.
- The page shows the time it was checked; it does not refresh itself.

### Secrets and docs

- New fly secret `STATUS_TOKEN`, the same random value in both apps
  (`openssl rand -hex 32`). Both READMEs list it in their secrets tables;
  never in `fly.toml` (the repository is public).
- `registration-app/README.md` endpoint table gains `GET /status`;
  `admin-app/README.md` gains the route.

## Testing

- Registration service: `/status` answers 404 without or with a wrong token
  and when `STATUS_TOKEN` is unset; with the token the JSON has the counts
  from a Memory store with known records; a store that errors gives
  `store.ok: false` and still a 200 with the other parts.
- Admin app: the page against fakes for the registration service and GitHub
  (the app already fakes GitHub in tests), including one that times out and
  one that is down: the page still renders, with the failure shown.
- `make app-check` and `make reg-check`.

## Calls made after the builder check

The builder check (15 Dec 2026) raised no question that only Gernot could
answer. These were settled by the designer and are open to correction:
`/status` bypasses the summary trigger; the feed line reports the cache
only; "main is ahead" is yes/no and counts deploy-workflow changes; the
machine id is shown; `sheet_pending` counts registrations with the
summary's rule.

## Left to the builder

- Exact layout and wording of the page within the house style of the admin
  app's templates.
- Whether to cache GitHub answers for a short time (rate limits are not a
  concern at one maintainer's page views; skip unless needed).
- Names of the JSON fields beyond the ones above.
