## Backend
- Go, at the version `go.mod` names
- go-fiber 3

Backend packages live under `internal`, one responsibility each, with a
one-way dependency graph `httpapi → manager → {store, awg, wgconf,
amnezialink, publicip, config, sysinfo}` (plus `manager` validating a
backup's `users.json` through `accounts.Validate`, and `auth`/`httpapi` reading
the same `accounts` store):

- `httpapi` — REST handlers; starts no process, everything goes through the
  exported `manager` API and errors map to status codes in `fail`. Every list,
  status and edit response blanks the private-key fields (`redact.go`); only
  the config endpoints hand a key out. `routes.go` is the one route table:
  registration, account access rule (permission, all-servers, scope),
  controller-token scope and the MCP tool attached to the route; `authz.go`
  enforces the rule and covers `/mcp` too. `mcp.go`/`mcp_dispatch.go` serve
  `POST /mcp` as a thin JSON-RPC adapter that dispatches each tool call back
  through the same Fiber app with a signed per-process account link; no
  handler logic is duplicated there. `users.go` is the account API
  (`/api/me`, `/api/users`); `scope.go` trims lists, traffic, diagnostics and
  status counts to the account's servers. `instance.go` answers the
  controller's instance document (see "Controller mode" below)
- `auth` — the way into the panel: the credential check against the built-in
  login name (`WEB_UI_USER`, or the one chosen on the first-run page) and its
  password, or against a managed account in `internal/accounts` (both constant
  time), the signed `awg_session` cookie (a managed account's carries its
  session version), the double-submit token, the login page embedded from
  `internal/auth/login.html` with its strings in `i18n.go` (picked per request
  from `Accept-Language`), the first-run page that shares that document and
  its strings from `setup.go`, and the middleware that guards every route but
  `/status`, `/login`, `/logout` and `/setup` and attaches the account
  principal for `httpapi.Authorize`
- `accounts` — the additional accounts beside the built-in administrator:
  roles (`super_admin`, `feature`, `server_admin`, `server_config`, `viewer`),
  the permission catalogue and prerequisite normalisation, server scope, the
  `users.json` store (0600, atomic writes, parsed on load) and each account's
  session version. `adminpw` still owns the built-in first administrator and
  `users.manage` is never grantable to a custom account
- `security` — the response headers and the CSP nonce, which is generated once
  per process and carried by the two inline blocks of the panel document
- `audit` — logins, logouts, rejected writes and API changes, as JSON lines in
  `/etc/amnezia/audit.log`; off unless `WEB_UI_AUDIT_LOG` is set
- `manager` — the state and the operations on it; the only package that
  takes the config lock. One file per subject (`servers.go`, `clients.go`,
  `quota.go`, `suspend.go`, `reconcile.go`, …). Reads that leave the lock are
  detached copies (`snapshot.go`), except the traffic pass, which takes a
  projection of the two fields it reads (`trafficServer`): it runs every few
  seconds and a full copy clones every client's I-settings map for nothing
- `awg` — the only package that shells out, behind the `Runner` interface;
  tests use `awg/awgtest` instead of the host. The peer counters - the one read
  that runs on a timer - come from a single `awg show all dump` when there is
  more than one interface to ask about (`ShowPeersAll`), and from one call per
  interface otherwise, including on an `awg` that refuses the batch form (the
  refusal is remembered for the life of the process)
- `dnsproxy` — the per-server DNS proxy bound to the tunnel addresses; it caches
  answers for the TTLs the answer itself carries (`cache.go`), coalesces
  identical questions that are in flight, and drops - never queues - a query
  past its concurrency ceiling
- `sysinfo` — CPU/RAM/disk readings of the host via `gopsutil`, carried in
  `/api/traffic` as instantaneous, cumulative figures; the dashboard keeps the
  history and computes rates, the backend stores nothing between polls
- `wgconf` — `.conf` text: rendering, peer markers, suspended blocks
- `events` — the panel's memory of what happened (a ring of the last 50) and the
  one bus that publishes it; `notify` — the webhook that carries those events
  out, with its queue, cooldown and delivery log
- `amnezialink` — `vpn://` export; `store` — `web_config.json` (servers and the
  panel's own settings) and schema migrations; `config` — env → `Settings`

## The DOM panel

The panel is an ordinary document: a real DOM with
selectable text, form controls a browser already knows, a URL per view, and the
browser's own find, translate and clipboard. It talks to the same REST API, so
nothing about the backend changed with it. The layout is the one an operator
already knows from Headplane and the rest of their tooling: a fixed sidebar, a
sticky top bar, a page head, cards and data tables, in a dark theme and a light
one.

- `internal/panel` is the page. `panel.go` renders it (`page.html`), serves the
  renderer beside it, and exposes the QR renderer used by
  `GET /api/servers/:id/clients/:clientId/qr.png` (behind
  `client_config.view`; the client's private key never travels in a URL query).
  Everything under `GET /panel` - including the view
  paths - answers with the same document, which is what makes a view a link.
  Every asset is read and hashed once at startup, so a response sends those
  bytes instead of copying the file again.
- The page is rendered once per language and kept: the dictionary, the nonce and
  the three asset versions are fixed when the process starts, so a request
  chooses a language and answers with the document built for it. The whole
  dictionary goes into an `<script type="application/json">` block, and the
  renderer reads sentences out of it. `internal/i18n` does the
  language negotiation (`BestTag`, moved out of `auth` so there is one
  implementation), reads `internal/i18n/translation/*.json` embedded in the
  binary, and fills in `{{.Field}}` placeholders. The renderer's `t()` mirrors
  it, plurals included. The chart, the theme and the sidebar labels are
  translated too, and the six dictionaries are complete: only protocol tokens
  (`DNS`, `Endpoint`, `Allowed IPs`, `HeaderProtectionKey`) and the words a
  language spells the same way (`Archive` in French) read alike in two files.
- The renderer is hand-written ES modules with no build step and no framework.
  The shell is `router.js` (the route table, the permission-filtered sidebar,
  the theme switch, the phone's slide-over) over `app.js` (the account and its
  permissions from `/api/me`, the data, the two polls, the notice); the
  views are `view-overview.js`, `view-servers.js`, `view-server.js`,
  `view-clients.js`, `view-users.js` (the account table and dialogs) and
  `view-settings.js` (notifications, downloads, backup, diagnostics, about,
  the forbidden and not-found pages). `app.can(permission)` hides a control the
  backend would refuse; it is presentation only, while `httpapi.Authorize`
  remains the enforcement. Data shared between views lives
  in `columns.js`; `tables.js` is the one table component (filter, sortable
  headings, row menu); `traffic.js` is the chart; `newserver.js` is the create
  and import dialog; `actions.js` is every call behind a control and every
  dialog; `page.js` is the page head, empty state and section; `fields.js` is
  the labelled field, the switch and the clipboard; `dom.js` is the element
  builder, icons, dialog, menu and snackbar; `api.js` is REST with the CSRF
  header; `zip.js` is the download bundle (store-only). A syntax check is
  `node --check` on each file; there is nothing to bundle.
- The traffic poll is five seconds and the server list thirty, and neither runs
  while the tab is hidden. A poll patches the figures in place; the views that
  print a handshake redraw their rows instead.
- It is the panel: `GET /` answers with it, and `/panel`, `/panel/servers/<id>`
  and the rest answer with the same document. The browser tests walk it by
  selector; `e2e/90_panel_shot_test.go` additionally writes `shots/90-…` to
  `97-…`.

What is not done yet: the client editor leaves the I1-I5 grammar to the backend
rather than checking it in the page.

## Translations

The panel is in English, Russian, French, Spanish and Chinese (Simplified and
Traditional). The dictionaries are `internal/i18n/translation/*.json`, embedded
into the binary, and `internal/i18n` does the rest: it negotiates a language out
of `Accept-Language`, merges the chosen file over English, and fills the
`{{.Field}}` placeholders. The renderer's `t()` mirrors that, plurals included.

- **A key is the exact English sentence the code passes to `t()`.** A key the
  dictionary does not carry comes back as itself, so a sentence that was reworded
  without the file stays English everywhere and says nothing about it. When a
  string moves, grep for it:

  ```sh
  python3 - <<'PY'
  import json, re, glob
  keys = set(json.load(open('internal/i18n/translation/en.json')))
  for path in glob.glob('internal/panel/assets/*.js'):
      for m in re.finditer(r"\bt\(\s*"((?:[^"\\]|\\.)*)"", open(path).read()):
          if m.group(1) not in keys:
              print(path, m.group(1))
  PY
  ```

- **All six files carry the same keys.** `TestTranslationsShareTheirKeys` in
  `internal/i18n` compares them, so a key added to English fails the build until
  the other five have it too. English text in a non-English file is where a
  translation has not been written yet - it is allowed, and it is what the
  merge would have produced anyway.
- **A counted entry carries `one` and `other`**, the two forms `PluralForm` and
  the renderer's `t()` pick from (French counts zero as `one`). A file may list
  more - some Russian entries also carry `few` and `many` - but nothing reads
  them today. A form the language needs and the file lacks falls back to English
  with its template unexpanded.
- **`zh-TW` and `zh-Hans` are the two Chinese files, by tag**, because
  `bestTag` keeps the region and drops the script; `zh-Hant`, `zh-HK` and
  `zh-TW` all land on `zh-TW`, and bare `zh` on `zh-Hans`.
- The login page and the setup page carry their own strings in
  `internal/auth` (`i18n.go` and `setup.go`) in the same six languages as the
  dictionaries; `TestAuthStringsCoverEveryLanguage` checks that every language
  has every field, and the two lists stay in step with `internal/i18n`.

### The login page

`internal/auth/login.html` is a server-rendered form in the panel's shell - the
same top bar, centred card, tokens and controls as `amneziawg-controller`'s
sign-in page (and the panel after login). Its own strings live in
`internal/auth/i18n.go` and are translated from the request's
`Accept-Language` header (highest q wins, English the fallback, `zh-*` split
into the two scripts). The page also declares `<html lang>`. Keep the two lists
(`internal/auth/i18n.go` and `internal/i18n/translation/`) in step: they are the
same six languages.

The only scripts are two inline blocks for the theme switch. They carry the CSP
nonce `main.go` passes through `auth.WithNonce`, read and write the panel's
`localStorage` `theme` key, and are left out when there is no nonce; the form
works without them. The switch ships `hidden` and the script reveals it, so
there is no dead control when scripting is off.

## API and MCP

There is one REST API under `/api/*`, and `/mcp` is a transport over it - not a
second API for AI clients. Do not add `/api/ai/*` routes or implement an
operation only in the MCP layer.

- Add or change a route in `internal/httpapi/routes.go`: its handler, its
  `Access` rule (permission, all-servers, scope, query scope), its
  `ControllerScope` when a controller token may call it, and its `Tool` when it
  should appear on `/mcp`. That table also registers the route, feeds
  `Authorize`, and generates `ControllerScopes()`. `mcp_tools.go` holds the
  JSON Schema for each tool; path/query arguments are mapped in the tool spec
  and the remaining arguments become the JSON body. Tool `required` entries are
  enforced before dispatch.
- `/mcp` is stateless Streamable HTTP: `POST /mcp` with JSON-RPC 2.0
  (`initialize`, `notifications/initialized`, `ping`, `tools/list`,
  `tools/call`; batches accepted); `GET`/`DELETE /mcp` answer `405`. It sits
  behind the same guard and CSRF as `/api/*`, and `auth.Authorize` lets any
  signed-in account in; each tool call re-enters REST and is authorized there.
  The controller Bearer token and push link cannot reach it.
- `tools/call` maps arguments onto the route pattern/query/body and calls
  `Handlers.dispatchAs`. That signs the outer principal with a per-process
  secret (`auth.WithAccountLink`, `auth.SignAccountLink`,
  `auth.AccountLinkHeader`) and sends the request through the same Fiber app,
  so the guard, CSRF exemption, `Authorize`, audit middleware, handler,
  redaction and scope trimming all run exactly as for a direct REST call. The
  outer `/mcp` request sets `audit.SkipLocalKey` so the wrapper is not logged
  as a change; the inner REST route is logged normally.
- Deliberately REST-only (no `Tool`): backup/restore, `GET
  /api/system/audit-log`, the config file downloads, `POST /api/me/password`
  and `GET /api/instance`. Keep it that way unless the exposure is a deliberate
  decision recorded in DOCS.md.
- Existing paths and response shapes are what the panel and the tests call;
  refactor the table, not the contract silently. `go test ./internal/httpapi`
  includes `mcp_test.go`, which checks the table is well formed (unique tool
  names, path/query mappings match schema properties, required fields exist),
  the MCP protocol envelope, permission/scope refusals, mutation + audit lines
  and the account-link signature.

## Controller mode

The panel is built to be read by, and to report to, a central control panel. The
target is a small team's fleet: one shared token per installation and one
receiver, not roles, tenants or a registration protocol.

Which of the two directions is used is set by two switches, not inferred from
which variables happen to be filled in — `config.Controller` has `Pull`, `Push`,
and the predicates over them: `Publishes()` (the pull switch), `Pushes()` (the
push switch), `HeartbeatEnabled()` (push plus an address plus a non-zero
interval) and `Mode()` (`pull`, `push`, `both`, or empty). Everything else asks
those instead of poking at the fields, which is what keeps "the feature is on"
and "reports go out" separate settings.

- `GET /api/instance` (`internal/httpapi/instance.go`) is the instance document:
  the stable `instance_id`, the build, the counts, `capabilities`, and
  `controller {enabled, mode, token_auth, heartbeat, scopes}`. `InstanceDocument`
  is the one place it is composed - `InstanceBeat` is the same composer with
  `withInventory`, so the API answer and the heartbeat cannot drift.
- `WEB_UI_CONTROLLER` publishes it: the pull switch. Off by default; off answers
  `403` naming the variable and the alternative, which is the answer an operator
  needs and the one that keeps fleet tooling from enrolling an installation by
  accident.
- `WEB_UI_CONTROLLER_TOKEN` (32 characters at least) is a second credential,
  accepted as `Authorization: Bearer …` in `internal/auth/token.go` **only when
  pull mode is on** - `main.controllerToken` leaves the guard without it
  otherwise, so a push-mode installation cannot be called with the string it
  sends out. The guard checks the secret; `httpapi.ControllerAllowed` decides the
  scope from the `ControllerScope` column of `routes.go`, which is an **allow
  list**: a route added tomorrow is closed to the token until somebody gives
  its entry a scope deliberately. The
  scopes are `instance`, `servers`, `clients`, `traffic`, `diagnostics`;
  settings, the audit log and backup/restore are outside all of them on purpose. A
  wrong token is `401` and never feeds the login limiter; the right token out of
  scope is `403` naming the call, recorded in the audit log as the user
  `controller`.
- `WEB_UI_CONTROLLER_PUSH` with `WEB_UI_CONTROLLER_URL` and the token: push
  mode, and `internal/controllerlink` registers at startup, reports, and runs
  what comes back. The switch is the registration: the link is built whenever
  push mode is on and a URL is set, so the first POST goes out even with the
  interval at 0, and the interval only decides whether more follow. The panel
  keys on `instance_id`.
- The beat is a long poll: the body carries the document, `inventory`
  (`api.InventoryServer` / `api.InventoryClient`, a projection with no field for
  a private key, a preshared key or a config), `wait_seconds` and the `results`
  of the last round; the reply carries a `token` (enrolment only), `commands`
  (`api.ControllerCommand`: an id, a method, a path, a base64 body and an
  expiry) and an optional `retry_after_seconds`. `api_version` is 4 since
  enrolment.
- Enrolment: `WEB_UI_CONTROLLER_TOKEN` is a join key, and the reply to the
  first beat carries the credential that replaces it. That credential lives in
  `controller_state.json` (`state.token`, `enrolled_at`, `env_fingerprint`) and
  outranks the environment while the environment value is unchanged - so a spent
  join key can stay in the compose file, and *changing* it is how an installation
  enrols again. There is no fallback to the join key after a `401`: silent
  re-enrolment would undo a revocation, so recovery is an operator action. The
  log says so once per failure kind per `failureRepeat` (five minutes), because
  a refused installation fails every beat.
- Commands run through `httpapi.ExecuteCommand`, which hands the request to the
  node's own fiber app with `auth.LinkHeader` and a per-process secret
  (`controllerlink.NewSecret`, generated at startup, written nowhere). The
  guard's `linkGranted` checks `httpapi.ControllerAllowed` - the same table the
  token uses - and the hidden routes stay hidden, which is why there is no
  second command vocabulary to keep in step with the API.
- An id runs once: `internal/controllerlink/state.go` keeps the recent ids, the
  undelivered results and the credential in `controller_state.json` on the
  config volume, so a
  re-delivery answers from the first run and a restart neither loses a
  confirmation nor repeats a command. The loop re-polls at once when it handed
  work over, held the request, or has results to deliver, and otherwise keeps to
  the interval so a receiver that is not a long poll is not hammered. Failures
  are logged and swallowed - a panel that is down must not take an installation
  down.

The settings are five environment variables, read once (`config.Controller`,
`internal/config/controller.go`) and validated in `main` before the listener
opens: push on with no URL or no token, a URL with no push switch, a token that
neither direction uses, a short token, or a URL that is not `http(s)` stops the
start. A session cannot change any of them, which is the point.

The ID is generated by the schema-8 migration into `web_config.json`
(`store.ensureInstanceID`) and kept from then on, so it survives a restart, a
rename, a new address and, through a backup, a restore. `GET /api/system/status`
carries it too and the About page shows it, because that is where an operator
copies it from.

How the receiving half uses all this - the three shapes, what a panel must check
and hand back, and which calls are safe to retry - is in DOCS.md, "Central
control panel" -> "Connecting a controller". The command contract itself is
under "The reply: commands".

## Running the project, and checking the Docker build

From the project root, run:

```sh
  make run
```

## Linting the project (after changing backend code)

From the project root, run:

```sh
  make vet
```

`make vet` is `go vet` over both Go modules (the server and `e2e`). Three things
it does not catch, and all are worth a run before a change is called finished:

```sh
  # unreachable functions in the shipped binary. Anything that only a test
  # calls shows up here, which is the shape dead code takes in this repository:
  # delete it, or delete the accessor and check the behaviour instead.
  go run golang.org/x/tools/cmd/deadcode@latest ./...

  # unused fields, constants and functions, plus the usual simplifications
  go run honnef.co/go/tools/cmd/staticcheck@latest ./...

  # the renderer is ES modules with no build step: a parse check is the linter
  for f in internal/panel/assets/*.js; do node --check "$f"; done
```

A function whose only caller is its own test is what that first command finds.
It should list exactly seven lines today, and they are all deliberate:
`internal/awg/awgtest` (the fake `Runner` the manager tests drive — a test
helper is unreachable by definition) and `totp.Key.Code`, which the auth tests
use to compute the code the server then verifies. Anything else on that list is
something to delete: `totp.Key.Verify` was `Match` with the verdict thrown away,
`Manager.ServerStatus` was a wrapper around `serverStatus` that only the panel's
tests called, `adminpw.Store.FromEnv` / `Store.Err` were accessors nothing but
their own tests read, and `api.ParseByteSize` parsed a size for a form that no
longer exists. All five are gone; do not add their successors back.

## Building the project

From the project root, run:

```sh
  make build
```

## Browser tests

The panel is an ordinary document, so the browser tests in `e2e` say what they
mean - a selector, a click, an expectation - and assert against the REST API
where a request is the point. They are Go tests on
[playwright-go](https://github.com/mxschmitt/playwright-go) in their own
module (`e2e/go.mod`). They expect an instance with no servers configured and
build on each other's state, so `make e2e` provisions one itself: it recreates
the `awgui-test` container from an empty volume on port 51836 first (see
`e2e/README.md`). That instance is deliberately separate from the stack
`make run` leaves behind — the reset must never discard the servers you are
working on. `make e2e-down` removes it.

```sh
  make e2e
```

For manual testing, you can use `playwright-cli`.

## CI

Five workflows: `docker.yml` (the unit tests, image build and push to
GHCR, cosign signing, SBOM), `e2e.yml` (the browser suite against a built
image), `licences.yml`, `lint.yml` (actionlint) and `dco.yml`. Every workflow
prunes its own history: `prune-runs-before` at the top of `jobs:` and
`prune-runs-after` after the main jobs (`if: always()`) both run
`scripts/prune-runs.sh 3`, which keeps only that workflow's three newest runs.
The jobs authenticate with `github.token` and a job-level `permissions:
actions: write` + `contents: read`; do not introduce a PAT, a repository secret
or a cache key for them — a fork PR gets a read-only token, and the script is
written to warn and exit successfully in that case. Pruning is per workflow:
`prune-runs.sh` resolves the called workflow from `GITHUB_WORKFLOW_REF`, so it
never touches another workflow's runs.

## Authentication

`internal/auth` guards the panel; `internal/adminpw` owns the built-in first
administrator's credential (password hash and login name), and
`internal/accounts` owns the additional accounts, their roles, permissions,
server scope and `users.json`. The first administrator is always a super
administrator; every managed account is stored as an argon2id hash in
`/etc/amnezia/users.json` (0600, part of backups).

The login name is resolved in this order: `WEB_UI_USER` when it is set; then
`/etc/amnezia/admin.user` (`0600`), written by the first-run page; then `admin`,
which nothing writes - a deployment that set no name is asked for one on
`/setup`, and `reset-password` writes the default to that file so closing the
page cannot leave a panel that has a password and no name. A name is 1-64
characters without whitespace, a colon or control characters; the store under
`internal/adminpw/user.go` re-reads the file at most once a second, keyed on the
name itself rather than on the modification time (a coarse filesystem clock
gives two writes in the same tick the same timestamp).

The password is resolved at startup in this order: `WEB_UI_PASSWORD`, which
holds a hash — **argon2id**
(`$argon2id$v=19$m=19456,t=2,p=1$…`, what `api hash-password` prints); the
base64-of-SHA-256 format releases before it used is refused at startup; then
`/etc/amnezia/admin.hash` on the config volume (`0600`); and with neither, a
first run with no password at all: a placeholder hash nobody knows the input to,
plus `setup-pending` holding the digest and expiry of a token printed once in the
log, and the `/setup` page as the only way in until it is finished. That
credential belongs to the built-in administrator only; managed accounts live in
`/etc/amnezia/users.json` (see `accounts` above and the next paragraph). A hash
that verifies `changeme` is refused at startup.

Two things bound what verifying costs, because argon2id allocates 19 MiB per
attempt and a script re-sends its header with every request: at most two
verifications run at once (a semaphore), and a verified Basic credential is
cached in memory for five minutes, keyed by an HMAC under a random per-process
key. Both live in `internal/auth`. The cache and the sessions are tied to the
password: the session key mixes the random `/etc/amnezia/session.key` secret
with the hash in force (and the TOTP tag), so a rewritten
`admin.hash` — which the store re-reads at most once a second, so
`reset-password` needs no restart — ends every session and empties the cache.

Four paths are public: `/status` (the docker health check), `/login` (GET renders
the page, POST checks the form), `/logout` (GET or POST, drops the cookie and
redirects to `/login`), and `/setup` (the first run: GET renders it with the
token, POST stores the login name when none is configured and the password; it
redirects to `/login` once `setup-pending` is gone). Everything else — the panel and `/debug/pprof`
included — needs either the `awg_session` cookie or an `Authorization: Basic`
header. The cookie is `HttpOnly`, `SameSite=Strict`, `Secure` according to
`WEB_UI_SECURE_COOKIE` (unset: the request and `X-Forwarded-Proto`), lives 12
hours, and is signed with an HMAC keyed from the random
`/etc/amnezia/session.key` secret, the built-in password hash and the optional
TOTP secret: a restart keeps sessions, changing the built-in password or the
secret ends every session, a backup restore rotates `session.key`, and a
managed account's payload also carries its account ID and session version so
any account edit (password, role, permissions, scope, disable) ends that
account's cookies and a deleted name recreated later cannot reuse them. A
managed account's password is never part of the cookie key; it is verified
against its own hash with the same semaphore and credential cache as the
built-in account.

Authorization for account requests lives in `httpapi.Authorize(auditLog)`,
registered in `main` after the guard and CSRF middleware and before the audit
middleware. It is an allow list keyed by method + route pattern; a missing
entry is `403`. Server-scoped routes (`/api/servers/:id/...`,
`?server_id=...`) check the principal's `server_ids` there, and the list,
traffic, diagnostics and status handlers trim their answers via `scope.go`.
`users.manage` (account management) and `backup.create`/`backup.restore` are
reserved to super administrators; `POST /api/servers`,
`/api/servers/import`, `/api/system/refresh-ip`, `/api/settings`,
`/api/system/audit-log`, `/api/backup` and `/api/backup/restore` require an
unrestricted account; `/debug` requires `users.manage`. Controller-token and
link requests carry no account principal and remain governed only by the
controller route table in `routes.go`.

Two optional pieces of hardening sit in front of that. The per-address limiter
(`internal/auth/limiter.go`) is on by default and `WEB_UI_LOGIN_RATE_LIMIT=false`
turns it off — five failures in fifteen minutes block an address, doubling per
block up to a day. `WEB_UI_TOTP_SECRET` adds a second factor: a base32 secret,
six digits from `internal/totp` (RFC 6238, HMAC-SHA1, ±1 step) in the login
form's `totp` field, or in `X-TOTP-Code` for a Basic credential. With it set, a
password alone is not a login. A code is single use — `Auth.secondFactorValid`
consumes the step it matched under a mutex and refuses anything at or before it —
so a Basic client needs a fresh code per request (or a session cookie instead),
and the counter is in memory, forgotten on restart.

Every `POST`, `PUT` and `DELETE` also has to carry the CSRF token: the `awg_csrf`
cookie (not `HttpOnly` — the page has to read it) echoed in `X-CSRF-Token`, or
the hidden `csrf` field on the login form, which the server rotates when the
session starts. A request that authenticates with an `Authorization` header is
exempt, because no browser attaches one by itself. Two more things the panel
answers with, both in `internal/security`: a `Content-Security-Policy` that
allows the panel's own origin and its inline blocks by nonce (the panel's
pre-paint theme and dictionary, the login page's theme blocks), and
`X-Frame-Options: DENY`, `nosniff`, `no-referrer`.

`internal/audit` writes what an operator needs after the fact — login, logout,
a rejected write, a permission or scope refusal (`permission-denied`), a change
through the API — to `/etc/amnezia/audit.log` as one JSON object per line: time,
address, user, method, route, status. It is off unless `WEB_UI_AUDIT_LOG` is
set, keeps `WEB_UI_AUDIT_RETENTION_HOURS` (24 by default, 720 at most), and
never records a body or a query string.

A request carrying neither proof is answered according to what it asked for:
anything under `/api` or `/debug`, or any request with `Accept:
application/json`, gets `401` and `{"error":"authentication required"}`; every
other request is a navigation and is redirected (`303`) to
`/login?next=<escaped original path>`.

### In a browser

Log in once per browser context through the form; from then on the cookie is
sent with the page, its assets and every `fetch` from the UI, since all of them
are same-origin. The renderer has no auth code of its own.

```sh
make run
```

Then open `http://localhost:54845/`, type `admin` and the password the panel is
run with (`WEB_UI_PASSWORD`, or the one chosen on `/setup` the first time; a
fresh volume prints the setup link on stdout) into the form and submit. Every
page after that is an ordinary document, so a `playwright-cli` session is
`goto /login`, fill `#username` and `#password`, press the button, and continue
with `goto /`; the context keeps the cookie.
Credentials in the URL (`http://admin:<password>@host/`) are **not** a substitute
any more: Chrome refuses `fetch()` on a URL that carries them, and no
`WWW-Authenticate` header is sent, so there is no prompt and no realm to reuse.

### From a script, and in `e2e`

`curl -u admin:<password>` still works: an `Authorization: Basic` header is
accepted on every route, which is why existing automation and the profile
targets in the `Makefile` needed no change. The e2e suite shows both halves —
`startApp` logs a fresh context in through the form (`submitLogin` in
`e2e/main_test.go`), and the raw HTTP helpers in the same file keep
`req.SetBasicAuth(user, password)`.

The sidebar foot shows the signed-in account's username above *Sign out*; the
entry follows `/logout` in the browser rather than calling the API, so the login
page is what renders next.

Anything that reaches the backend says so while it runs: the control that
started it goes out of reach and the answer arrives as a snackbar (`app.notify`
and `app.fail`), after which `app.reload()` redraws the view from the new state.

A dialog's form submits on Enter because it is a form; Escape closes the top
dialog even while a field has focus (`dom.js` listens on the document in the
capture phase). Tab stays inside an open dialog — `trapFocus` — because a modal
that lets the focus wander to the page behind it is a modal with a hole in it.
