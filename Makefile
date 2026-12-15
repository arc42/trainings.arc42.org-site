.DEFAULT_GOAL := help

.PHONY: help dev build stop site check-links check-cards check-consumers check-consumers-test clean install update shell logs \
        app-test app-check app-build training-app-demo training-app-stop app-preview check-go \
        check-flyctl fly-deploy fly-status fly-logs fly-secrets fly-releases \
        reg-test reg-check reg-run reg-demo reg-deploy reg-status reg-logs \
        check-turso show-registrations

# This site's fixed local dev port. Every arc42 site has its own so their dev
# servers can run side by side; see raw/port-assignment.md in meta.arc42.org.
# Changing it here is not enough: docker-compose.yml maps it and the Dockerfile
# CMD passes it to Jekyll so its startup banner names the real port.
SITE_PORT   := 4260
APP_DIR     := admin-app
REG_DIR     := registration-app
REG_APP     := arc42-registration
REG_DB      := arc42-registration
# Origins the demo service accepts: plain localhost plus the *.localhost
# names that local proxies such as localdock put in front of the container.
# An origin not listed here is dropped silently, which in a demo looks like
# "nothing happens"; the service logs "dropped (origin ...)".
REG_DEMO_ORIGINS := http://localhost:$(SITE_PORT),http://127.0.0.1:$(SITE_PORT),http://trainings-regdemo.localhost,https://trainings-regdemo.localhost,http://trainings-regdemo.localhost:$(SITE_PORT)
FLY_APP     := arc42-trainings-admin
PREVIEW_DIR := preview-out

help: ## Show this help
	@printf "\ntrainings.arc42.org — two halves, hosted in two places:\n"
	@printf "  the site      Jekyll, static, GitHub Pages   → targets below\n"
	@printf "  the admin app Go, container, fly.io          → app-*, training-app-* and fly-* targets\n\n"
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2}'
	@printf "\n  Both halves normally ship from CI on push to main. 'make fly-deploy' is the\n"
	@printf "  manual escape hatch for the admin app — see admin-app/README.md.\n\n"

dev: ## Start the local Jekyll dev server with live reload (http://localhost:4260)
	@echo "==> Open http://localhost:$(SITE_PORT)  (NOT http://0.0.0.0:$(SITE_PORT) — Firefox refuses to connect to 0.0.0.0)"
	@docker compose down --remove-orphans >/dev/null 2>&1 || true
	@holder=$$(docker ps --filter "publish=$(SITE_PORT)" --format '{{.Names}}'); \
	if [ -n "$$holder" ]; then \
		echo "==> Port $(SITE_PORT) is already in use by another container: $$holder"; \
		echo "==> That's likely a dev server from a sibling arc42 site repo. Stop it first, e.g.:"; \
		echo "==>   docker stop $$holder"; \
		exit 1; \
	fi
	docker compose up --build jekyll

build: ## Build the Docker dev image from the Gemfile-pinned gems
	docker compose build

stop: ## Stop and remove the Jekyll dev container (the demo is not a container — see training-app-stop)
	docker compose down

site: build ## Generate the static site into _site/
	docker compose run --rm jekyll bundle exec jekyll build

check-consumers-test: ## Offline test: the consumer check expects a course only where show_on says it is advertised
	bash scripts/test/verify_consumers_test.sh

check-links: site ## Validate internal links, images, and HTML in the built _site (html-proofer)
	docker compose run --rm jekyll bundle exec htmlproofer ./_site --disable-external --allow-hash-href

check-cards: site ## Check that every upcoming date has a card on both built home pages (host Ruby)
	ruby scripts/check_home_cards.rb

check-consumers: ## Check that every consumer site really serves the current feed (live HTTP, no Docker)
	@# Reads the published pages, not this repo: it answers "did the change reach
	@# the sites", which a green build here does not. CI runs it after every
	@# notify-consumers run; this is the same check on demand.
	scripts/verify_consumers.sh

clean: ## Remove generated _site, Docker volumes, the admin binary and demo/preview output
	rm -rf _site .sass-cache .jekyll-cache .jekyll-metadata
	rm -f $(APP_DIR)/admin
	rm -rf demo-out $(PREVIEW_DIR)
	-docker compose down -v --remove-orphans

install: build ## Install/refresh gems into the dev image after editing the Gemfile
	docker compose run --rm jekyll bundle install

update: build ## Update gems to their latest allowed versions (rewrites Gemfile.lock)
	docker compose run --rm jekyll bundle update

shell: build ## Open a shell inside the dev container for debugging
	docker compose run --rm jekyll bash

logs: ## Tail logs from the running dev container
	docker compose logs -f jekyll

# ------------------------------------------------------- trainings admin app (Go)
#
# The admin app in $(APP_DIR) is a separate program with a separate lifecycle:
# Go, not Ruby; a container on fly.io, not GitHub Pages. It has no local mode
# (it needs real GitHub OAuth credentials to do anything), so the loop is
# "change, `make app-check`, ship". See admin-app/README.md for how it works.

app-test: check-go ## Run the admin app's Go test suite
	cd $(APP_DIR) && go test ./...

app-check: check-go ## Run exactly what CI runs before it deploys: tests, vet, gofmt
	cd $(APP_DIR) && go test ./...
	cd $(APP_DIR) && go vet ./...
	@unformatted=$$(cd $(APP_DIR) && gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		printf "==> gofmt would rewrite:\n%s\n" "$$unformatted"; exit 1; \
	fi
	@printf "==> tests, vet and gofmt are clean — this is what CI checks\n"

training-app-demo: check-go ## Run the admin app offline on :8080 against a fake GitHub (nothing is published)
	@printf "==> The demo reads _data/trainings.yml and never writes it.\n"
	@printf "==> Publishing writes the proposed file to demo-out/ and opens nothing.\n"
	cd $(APP_DIR) && go run ./cmd/demo -repo ..

# `make stop` is docker compose down, and the demo is not a container: it is a
# plain Go process. Ctrl-C ends it in the foreground, which is the normal case.
# This target is for the other one — started in the background, or the `go run`
# wrapper killed on its own, which leaves the compiled child still holding :8080.
#
# Matching on "-repo", not on the path: `go run` execs the binary it built from a
# directory it names itself, sometimes the build cache and sometimes a temp dir,
# so the only stable part of that child's command line is the name it was given
# and the flag it was passed. The "[o]" keeps the pattern from matching the shell
# running this recipe, whose command line contains it too — BSD pgrep skips the
# caller's ancestors, GNU pgrep does not, and this way it does not matter which
# one is installed.
training-app-stop: ## Stop a demo left running in the background (Ctrl-C is enough in the foreground)
	@pids=$$(pgrep -f '/dem[o] -repo' 2>/dev/null || true); \
	if [ -z "$$pids" ]; then printf "==> No demo is running.\n"; exit 0; fi; \
	kill $$pids 2>/dev/null || true; \
	printf "==> stopped the demo (pid%s)\n" "$$(echo $$pids | sed 's/^/ /')"

app-preview: check-go ## Render every page to preview-out/ as HTML files, without a server
	@mkdir -p $(PREVIEW_DIR)/static
	cd $(APP_DIR) && PREVIEW_DIR=$$(cd .. && pwd)/$(PREVIEW_DIR) go test ./internal/web -run TestDumpPreview -count=1
	@printf "==> open %s/list.html\n" "$(PREVIEW_DIR)"

app-build: check-go ## Compile the admin app to admin-app/admin (a local build check only)
	@# fly builds its own image from admin-app/Dockerfile; this binary is never
	@# deployed, it just fails fast on a compile error without a Docker round trip.
	cd $(APP_DIR) && go build -o admin .

check-go:
	@command -v go >/dev/null 2>&1 || { \
		printf "\n  Go is not installed (the admin app needs Go 1.23+).\n"; \
		printf "  https://go.dev/dl/  — or: brew install go\n\n"; exit 1; }

# --------------------------------------------------------- fly.io (the admin app)
#
# The normal way the app reaches production is a push to main touching
# admin-app/**: .github/workflows/deploy-admin-app.yml runs the tests and then
# `flyctl deploy`. These targets are for the cases CI cannot cover — GitHub
# Actions is down, or you want to try a branch on the real thing, which is the
# only way to exercise GitHub OAuth and a real pull request.
#
# There is no fly-ssh target: the production image is FROM scratch and contains
# one static binary, so there is no shell on the machine to open.

fly-deploy: check-flyctl app-check ## Deploy the admin app in the CURRENT working tree to fly.io
	@branch=$$(git rev-parse --abbrev-ref HEAD); \
	sha=$$(git rev-parse --short HEAD); \
	dirty=$$(git status --porcelain -- $(APP_DIR) | wc -l | tr -d ' '); \
	printf "\n==> Deploying $(APP_DIR)/ to fly app %s (https://trainings-admin.arc42.org)\n" "$(FLY_APP)"; \
	printf "==> from branch %s at %s" "$$branch" "$$sha"; \
	if [ "$$dirty" != "0" ]; then printf ", plus %s uncommitted change(s) in $(APP_DIR)/" "$$dirty"; fi; \
	printf "\n"; \
	if [ "$$branch" != "main" ] || [ "$$dirty" != "0" ]; then \
		printf "==> NOTE: fly builds from your working tree, not from main. What ships here\n"; \
		printf "==>       has not been through review, and the next push to main replaces it.\n"; \
	fi; \
	if [ "$(YES)" != "1" ]; then \
		printf "==> Type 'deploy' to continue (or YES=1 make fly-deploy to skip this): "; \
		read -r answer; \
		[ "$$answer" = "deploy" ] || { printf "==> aborted, nothing was deployed\n"; exit 1; }; \
	fi
	@# The same build args CI passes, so the footer names what shipped. "-dirty"
	@# marks a deploy that includes uncommitted changes the SHA does not contain.
	cd $(APP_DIR) && flyctl deploy --remote-only \
		--build-arg GIT_SHA="$$(git rev-parse HEAD)$$(git status --porcelain -- . | grep -q . && echo -dirty)" \
		--build-arg BUILD_TIME="$$(date -u +%Y-%m-%dT%H:%M:%SZ)"

fly-status: check-flyctl ## Show the fly app, its machines and their health checks
	@# "stopped" machines are the normal resting state: min_machines_running = 0,
	@# so fly stops them when idle and cold-starts one on the next request.
	cd $(APP_DIR) && flyctl status

fly-logs: check-flyctl ## Tail the admin app's production logs (Ctrl-C to stop)
	cd $(APP_DIR) && flyctl logs

fly-releases: check-flyctl ## List what has been deployed, newest first
	cd $(APP_DIR) && flyctl releases

fly-secrets: check-flyctl ## List the NAMES of the fly secrets (values are never readable)
	@# Set one with: flyctl secrets set NAME=value -a $(FLY_APP)
	@# Setting a secret restarts the machine, which discards every open draft.
	cd $(APP_DIR) && flyctl secrets list

check-flyctl:
	@command -v flyctl >/dev/null 2>&1 || { \
		printf "\n  flyctl is not installed.\n"; \
		printf "  https://fly.io/docs/flyctl/install/  — or: brew install flyctl\n\n"; exit 1; }
	@flyctl auth whoami >/dev/null 2>&1 || { \
		printf "\n  flyctl is installed but not signed in — run: flyctl auth login\n"; \
		printf "  You also need access to the '$(FLY_APP)' fly app.\n\n"; exit 1; }

# ---------------------------------------------- registration service (Go)
#
# A third program: receives the registration form, mails via Brevo, confirms the
# registrant's address once (code or link; state in Turso). Own fly app. See registration-app/README.md
# and docs/superpowers/specs/2026-09-25-registration-service-design.md.

reg-test: check-go ## Run the registration service's Go tests
	cd $(REG_DIR) && go test ./...

reg-check: check-go ## Tests, vet and gofmt for the registration service (what CI gates on)
	cd $(REG_DIR) && go test ./...
	cd $(REG_DIR) && go vet ./...
	@unformatted=$$(cd $(REG_DIR) && gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		printf "==> gofmt would rewrite:\n%s\n" "$$unformatted"; exit 1; \
	fi
	@printf "==> registration service: tests, vet and gofmt are clean\n"

reg-run: check-go ## Run the registration service on :8099; mails are printed, not sent
	@# A fresh TOKEN_KEY per run: links from an earlier run stop working, which
	@# is fine for a local loop. The live course feed is used.
	cd $(REG_DIR) && MAILER=log PORT=8099 PUBLIC_URL=http://localhost:8099 \
		BACKOFFICE_TO=office@example.invalid ALLOWED_ORIGINS=http://localhost:4260 \
		TOKEN_KEY=$$(openssl rand -base64 32) go run .

reg-demo: check-go ## Try the whole registration flow locally: test form on :4260, mails printed here
	@# The site runs detached in Docker with _config.regdemo.yml, so its test
	@# pages post to the service on :8099; the service runs in the foreground,
	@# printing every mail. Redirects go to the local site, so the success and
	@# confirmed pages are the ones in this checkout. Nothing is sent anywhere.
	@docker compose down --remove-orphans >/dev/null 2>&1 || true
	@docker rm -f trainings-regdemo >/dev/null 2>&1 || true
	docker compose run -d --name trainings-regdemo --service-ports jekyll \
		bundle exec jekyll serve --host 0.0.0.0 --port $(SITE_PORT) --force_polling --config _config.yml,_config.regdemo.yml
	@printf "\n==> Form (DE): http://localhost:$(SITE_PORT)/anmeldung/\n"
	@printf "==> Form (EN): http://localhost:$(SITE_PORT)/registration/\n"
	@printf "==> The site needs ~20 s to build. Mails appear below; open the confirm link from there.\n"
	@printf "==> Ctrl-C stops the service; 'docker rm -f trainings-regdemo' stops the site.\n\n"
	@# FEED_URL is the local site's feed, so the courses the service accepts are
	@# exactly the ones this checkout's form offers (the live feed may differ).
	cd $(REG_DIR) && MAILER=log PORT=8099 PUBLIC_URL=http://localhost:8099 \
		SITE_URL=http://localhost:$(SITE_PORT) FEED_URL=http://localhost:$(SITE_PORT)/api/trainings.json \
		BACKOFFICE_TO=office@example.invalid \
		ALLOWED_ORIGINS=$(REG_DEMO_ORIGINS) TOKEN_KEY=$$(openssl rand -base64 32) go run .

reg-deploy: check-flyctl reg-check ## Deploy the registration service in the CURRENT working tree to fly.io
	@printf "==> Deploying $(REG_DIR)/ to fly app $(REG_APP)\n"
	@if [ "$(YES)" != "1" ]; then \
		printf "==> Type 'deploy' to continue (or YES=1 make reg-deploy): "; \
		read -r answer; [ "$$answer" = "deploy" ] || { printf "==> aborted\n"; exit 1; }; \
	fi
	@# Same build args CI passes; "-dirty" marks uncommitted changes in $(REG_DIR)/.
	cd $(REG_DIR) && flyctl deploy --remote-only -a $(REG_APP) \
		--build-arg GIT_SHA="$$(git rev-parse HEAD)$$(git status --porcelain -- . | grep -q . && echo -dirty)" \
		--build-arg BUILD_TIME="$$(date -u +%Y-%m-%dT%H:%M:%SZ)"

reg-status: check-flyctl ## Show the registration service's machines and health checks
	cd $(REG_DIR) && flyctl status -a $(REG_APP)

reg-logs: check-flyctl ## Tail the registration service's logs (drops, rejects, sends)
	cd $(REG_DIR) && flyctl logs -a $(REG_APP)

# Read-only: one fixed SELECT, nothing from the command line reaches the SQL.
# Access is whoever `turso auth login` signed in; the database lives in that
# Turso account, not in fly. Times are UTC because SQLite on Turso has no
# Berlin zone. Rows exist only until the weekly summary deletes them, so this
# shows the week since last Monday plus registrations still pending.
REG_SHOW_SQL := SELECT strftime('%d.%m. %H:%M', created_at, 'unixepoch') AS received_utc, \
	status, code, first_name || ' ' || last_name AS name, email, \
	CASE WHEN coalesce(p_email, '') <> '' THEN p_first || ' ' || p_last || ' <' || p_email || '>' ELSE '' END AS participant, \
	substr(replace(replace(coalesce(comments, ''), char(13), ' '), char(10), ' '), 1, 60) AS comment, \
	CASE WHEN bounced_at IS NOT NULL THEN 'NICHT ZUGESTELLT' ELSE '' END AS delivery \
	FROM registrations WHERE status IN ('pending', 'confirmed') ORDER BY created_at DESC

check-turso:
	@command -v turso >/dev/null 2>&1 || { \
		printf "\n  The Turso CLI is not installed.\n"; \
		printf "  https://docs.turso.tech/cli/installation  — or: brew install tursodatabase/tap/turso\n\n"; exit 1; }
	@turso auth whoami >/dev/null 2>&1 || { \
		printf "\n  turso is installed but not signed in — run: turso auth login\n"; \
		printf "  You also need access to the '$(REG_DB)' database.\n\n"; exit 1; }

show-registrations: check-turso ## Registrations since the last weekly summary, read-only (personal data: do not paste the output anywhere)
	@turso db shell $(REG_DB) "$(REG_SHOW_SQL)"
