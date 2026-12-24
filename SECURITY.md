# Security policy

## Reporting a vulnerability

Open a private report with GitHub's *Report a vulnerability* button on the
repository's Security tab. That is a draft security advisory: it reaches the
maintainer, stays private until a fix is out, and gives you a place to attach a
proof of concept. If that form is not available to you, open a normal issue whose
title is exactly `Security contact request` and whose body says nothing about the
technical details — a maintainer will open a private channel there.

Please do not open a public issue for anything that lets someone into a panel
without the password, or lets a client reach something over the tunnel that it
should not.

There is no response-time guarantee: this is a one-person project maintained
alongside a full-time job. Reports are read and answered in the order they
arrive, and the advisory is where the timetable lives.

## Supported versions

The image is published as `ghcr.io/noelbennettz/amneziawg-ui` with two tags:
`latest`, which is the newest commit on `main`, and the date the build was made,
e.g. `2026.11.11`. Only the newest date is supported — there are no release
branches, and a fix lands on `main` and in the next build. The commit a build
came from is in `/api/version` and in the image labels, so a running panel can
say which build it is.

## Threat model

The panel is assumed to be reachable from the internet. Port `54845` offers a
`/status` page and a login form to anyone who scans it, and the tunnel port
answers with an AmneziaWG handshake. An attacker is assumed to be able to:

* guess and stuff passwords at the login form and at `curl -u` — each attempt
  makes the server run an argon2id derivation, so the guesser pays in time and
  the panel pays in memory;
* send requests with any header, cookie or body they like;
* make a victim's browser send requests to the panel from another site;
* read every response the panel gives them, including the client configs and
  `vpn://` links, once they are logged in.

An attacker is **not** assumed to have root or docker access on the host, to be
able to read the container's environment or its log, or to be on the path
between the browser and the panel after TLS is terminated. If they have any of
those, the password's hash is readable in `docker inspect` and in
`/etc/amnezia/admin.hash`, the first-start token may still be in the log within
the hour it lives, and
`WEB_UI_PASSWORD` in the compose file is the least of the problems.

How the panel addresses that model:

* A built-in first administrator plus optional managed accounts. The built-in
  account's name is `WEB_UI_USER` when that is set and is otherwise chosen on
  the first-run page and stored in `admin.user`; its password is kept as an
  argon2id hash (19 MiB, `t=2`, `p=1`) — in `admin.hash` on the config volume,
  or in `WEB_UI_PASSWORD` — and compared in constant time. It is always a
  super administrator. The hash is never the password: with no variable and no
  file the panel has no password at all, stores a placeholder hash nobody holds
  the input to, and serves one page — `/setup` — until the token it printed at
  startup is exchanged for a password the operator chooses. That token is 256
  bits, stored only as a digest, single use, and expires an hour after it is
  printed.
* Managed accounts live in `/etc/amnezia/users.json` (mode `0600`), one argon2id
  hash per account, with a role, a permission list and an optional server
  scope. Only a super administrator can create or edit accounts. Every API
  route is checked against the allow list in `internal/httpapi/routes.go`
  (method, route pattern, permission and server scope; `authz.go` enforces it);
  list, traffic and diagnostics answers are trimmed to the account's servers,
  and a refused call is `403` and a `permission-denied` audit line when
  auditing is on. The panel hides controls an account cannot use, but the
  backend check is the enforcement. The MCP endpoint `POST /mcp` sits behind
  the same login and CSRF rule, and every tool call runs the matching REST
  route as the signed-in account through a one-process, HMAC-signed account
  link; the controller Bearer token and the push-mode link cannot reach it.
  Backup/restore, the audit log download, the config downloads, the
  own-password change and `/api/instance` are not MCP tools.
  `users.manage` cannot be granted to a custom account, nor can
  `backup.create` or `backup.restore` (a backup carries every key, the password
  hash and the account table; a restore replaces them), and an account cannot
  disable, delete or change the role of itself; the built-in account is
  read-only in the account API. Accounts are local password accounts only —
  there is no OIDC/LDAP, no per-account TOTP secret, no recovery codes, no
  per-account session list and no password-history policy. A viewer or custom
  account carrying `server_config.view` or `client_config.view` can read the
  private keys of its servers, exactly like an operator can.

  The base64 of a SHA-256 that earlier releases
  accepted is refused at startup — the format is fast to compute, and therefore
  fast to attack — and so is a hash that verifies `changeme`.
* Verifying a password is expensive by design, so it is bounded: no more than
  two derivations run at a time, and a Basic credential that verified is cached
  in memory for five minutes — an HMAC of the pair under a random per-process
  key, never the password, and never on disk. A password change empties that
  cache, because every entry carries the generation it was written under.
  A blocked address is refused before any derivation runs, so guessing cannot
  spend the server's CPU once the limiter has blocked it.
* A signed session cookie (`HttpOnly`, `SameSite=Strict`, 12 hours) whose HMAC
  key mixes a random installation secret (`/etc/amnezia/session.key`, not part
  of backups), the built-in password hash and, when one is configured, the TOTP
  secret; a managed account's cookie also carries its `session_version`. A
  restart keeps sessions, changing the built-in password or replacing
  `WEB_UI_TOTP_SECRET` ends every session, a backup restore rotates the secret,
  and editing or disabling a managed account ends that account's cookies from
  the next request. `Secure` follows `WEB_UI_SECURE_COOKIE`, the request, or
  `X-Forwarded-Proto`. A backup archive therefore cannot be turned into a
  forged administrator cookie from `admin.hash` alone.
* A double-submit token on every state-changing request. A request that carries
  an `Authorization` header is exempt — that is not an ambient credential, and
  it is what keeps `curl -u` working.
* A CSP that allows the panel's own origin and the one inline block the document
  carries, by nonce; `frame-ancestors`/`X-Frame-Options: DENY`, `nosniff`,
  `no-referrer`, and `Strict-Transport-Security` on any response that arrived
  over TLS.
* TLS is either the panel's own (`WEB_UI_TLS_MODE=cert` with a certificate and
  key it reloads, or `acme` for Let's Encrypt over TLS-ALPN-01, with the
  certificate cache on the config volume) or a proxy's. The first is off by
  default so that the zero-configuration deployment stays a plain listener; in
  that mode the panel is exactly as protected as the network it sits in.
* Request bodies are never logged. The API's own log line carries the method,
  the route, the status and the address; the URIs and private keys travel in
  response bodies only, and a list, a status answer or the result of an edit
  blanks the private-key fields — the only JSON carrying one is the config
  endpoint that exists to hand a config out.
* A suspended peer block is only ever written back into a `.conf` after its
  public key has been compared with the client it is being restored for. The
  `suspended/` directory is shared by every server and keyed by the client ID
  — six hex characters — so a block that is not that client's is refused, not
  relabelled onto its name and address; its preshared key and `AllowedIPs` are
  taken from the config, never from the file.
* Deleting a server deletes its clients' parked blocks with it, so a key that
  belongs to nothing does not stay on the volume.

## What is not there yet

Written down rather than left to be discovered:

* **Rate limiting is per address, and on by default.** Five failed logins block
  the address for 15 minutes, doubling on each further block up to a day.
  `WEB_UI_LOGIN_RATE_LIMIT=false` turns it off, which is the right setting behind
  a proxy that does not forward the client address — every request there looks
  like the proxy's address, and the limiter would lock the operator out along
  with whoever is guessing. `WEB_UI_TRUST_PROXY=true` is the other way out: the
  client address is then read from `X-Forwarded-For` only when it carries a
  single IP entry (configure the proxy to overwrite the header); a multi-entry
  header is ignored and falls back to the proxy's address, so a client cannot
  prepend a fake address and walk past the limiter.
  It is per-address only: five guesses from five addresses are not slowed down
  at all.
* **The second factor is optional and time-based.** `WEB_UI_TOTP_SECRET` turns on
  a six-digit TOTP (RFC 6238, HMAC-SHA1, 30-second step, code accepted one step
  either side) in the login form and in an `X-TOTP-Code` header for Basic
  credentials. A code is single use: the last accepted step is remembered and a
  code from that step or an earlier one is refused, so a replayed code — the
  same digits sent twice, or one observed in transit — does not get in. That
  makes a code per request the cost of Basic auth with a second factor; a
  session cookie is the alternative for a long-running client. The counter is
  in memory, so a restart forgets it and the first code afterwards is accepted
  whatever step it falls in. There is no WebAuthn and no recovery codes, and the
  secret is installation-wide: every account (built-in and managed) needs the
  same authenticator code, so the secret in the environment (or in the compose
  file) is the whole of the second factor's storage.
* **The setup token is readable in the container log until it expires.** The
  first start prints `/setup?token=…` once, on stdout, and serves nothing else
  until a password is chosen there. The token is single use and expires an hour
  after it is printed; a restart prints a new one and the old one stops working,
  so a log that is kept around holds an expired link rather than a credential
  that is still live. Anyone who reads the log inside that hour is the operator,
  or somebody with the same access the container's stdout already gives. The
  digest and the expiry sit in `/etc/amnezia/setup-pending` (mode `0600`); the
  token itself is not written anywhere. `api reset-password` replaces the
  password afterwards and ends every session, which is the right answer if the
  volume or the log has been copied.
* **No CSRF token on `GET /logout`.** It is a state change, it is reachable
  from another site, and `SameSite=Strict` is what keeps that from mattering.
* **The audit log is opt-in.** `WEB_UI_AUDIT_LOG=true` appends to
  `/etc/amnezia/audit.log`; entries are kept for `WEB_UI_AUDIT_RETENTION_HOURS`
  (24 hours by default, 30 days at most). The file is swept on startup and then
  hourly, so an entry can outlive the window by up to an hour, and the panel
  holds no lock on it — an operator who deletes the file just loses the record.
* **Central management is a second credential with a fixed scope, in one of two
  directions, each with its own switch.** `WEB_UI_CONTROLLER=true` publishes
  `GET /api/instance` and makes `WEB_UI_CONTROLLER_TOKEN` acceptable as
  `Authorization: Bearer …` — the pull mode, where a panel with the address and
  the token calls in. The token reaches the instance, server, client, traffic and
  diagnostics routes — not `/api/settings`, not the audit log, not
  backup/restore — and it is an allow list, so a route added later starts out of
  scope. It is one shared string per installation with no expiry and no
  per-controller identity: rotating it is changing the variable and restarting. A
  wrong token is refused like any failed credential but never feeds the login
  limiter, so a typo in a panel cannot lock the operator out.
* **Push mode publishes nothing, and still executes work.**
  `WEB_UI_CONTROLLER_PUSH=true` with the panel's URL and the join key it issued
  makes this installation enrol with that panel, report every interval, and run
  the requests the reply carries. No route takes the credential and
  `/api/instance` answers `403`: the commands are not accepted over the network
  either. They arrive on a request this installation made, are executed by an
  in-process executor that presents a per-process secret, and are checked
  against the same route table and scope a controller token is - settings, the
  audit log and backup stay out of reach, and each executed command is in the
  audit log as a controller call. The risk is worth naming: a panel that holds a
  token can now change a box behind NAT without that box publishing anything, so
  the panel's own credentials are as sensitive as the admin passwords were. The
  mitigations are the ones already listed: one controller credential per
  installation (separate from every panel account), revoke by deleting it,
  commands expire, and every command and result is logged.
* **Enrolment puts a credential on the config volume, and a join key in the
  environment.** The value in `WEB_UI_CONTROLLER_TOKEN` is a join key: the
  panel exchanges it for a credential on the first beat, and that credential is
  written to `controller_state.json` next to `admin.hash` and the servers'
  private keys. That volume was already the trust boundary, so this adds no new
  one - but the file is a credential, it is `0600`, and it is worth knowing that
  copying the volume copies the installation's identity at the panel. The join
  key stays in the compose file after it has been used; it is dead there, since
  a key with no uses left opens nothing. What an installation will not do is go
  back to the join key by itself after a `401`: silent re-enrolment would undo a
  revocation within a minute, so recovery is an operator changing the value in
  the environment. That is the mode for a batch behind NAT — no port
  forwarded, so no new inbound surface to defend. The beat carries an inventory
  of the servers and their clients, deliberately without a private key, a
  preshared key or a config, so a panel never becomes a second copy of the
  credentials. The same token serves both directions when both switches are on;
  in push mode alone it can only post, which is the point. Egress goes only to
  the panel the operator named, and a failed beat is only a log line. The token
  sits in the container's environment, visible to `docker inspect` exactly as
  `WEB_UI_PASSWORD` is; both switches are off by default, so nothing of this
  exists on a panel nobody opted in. The reporting interval is its own setting:
  the switch posts one beat at startup to register, and the interval decides how
  often more follow - `0` leaves the panel knowing the installation exists and
  hearing nothing after that.

## The tunnel

The container runs the userspace implementation (amneziawg-go) and needs
`NET_ADMIN` alone — no `SYS_MODULE`, no host network by default. A client that
is connected to a server can reach that server's subnet and, through NAT, the
internet. It cannot reach another server's subnet unless you route it there.

When a server answers DNS for its clients, the panel also listens on UDP and TCP
port 53 **on that server's tunnel addresses only**. The listener is not bound to
the host's uplink and is not published by compose; only peers of that tunnel can
reach it. Its upstream is the resolver in the container's `/etc/resolv.conf`.
