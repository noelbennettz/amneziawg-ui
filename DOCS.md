# AmneziaWG Web UI documentation

> This tree documents the current `main`, which is what `latest` and the dated
> image tags point at. There are no numbered releases, so there is no
> per-version documentation; each image records the commit it was built from
> ([docs/versions/README.md](docs/versions/README.md)).

A self-hosted web panel for **AmneziaWG**, the obfuscated, DPI-resistant fork
of WireGuard. It is a single Go/Fiber binary: create several AmneziaWG servers,
manage their clients and watch traffic from one web interface. It speaks
**AmneziaWG 3.1**, the current generation of the protocol: the full obfuscation
parameter set, header protection and both packet-shaping switches included, is
built in and on for every server. The upstream build behind it is pinned in the
`Dockerfile`.

All server configuration happens through the web interface or the REST API.
The environment variables mostly set *defaults*: a create request can carry its
own port, subnet, MTU, DNS and obfuscation parameters, and the panel's form
starts from the same defaults. `WEB_UI_PORT` is the exception — it is fixed when
the panel starts.

<p align="center">
  <img src="screenshot.png" alt="AmneziaWG Web UI in the dark theme: a sidebar with Overview, Servers, Clients, the Users page and the settings pages, and an overview with four figures - servers running, clients, how many need attention and the public address - over a traffic chart"/>
</p>

## Contents

- [AmneziaWG 3.1 — the essentials](#amneziawg-31--the-essentials)
- [Features](#features)
- [IPv6 and NAT6](#ipv6-and-nat6)
- [DNS](#dns)
- [Architecture](#architecture)
- [Building and running locally](#building-and-running-locally)
- [API endpoints](#api-endpoints)
- [Profiling](#profiling)
- [Deploying in Docker](#deploying-in-docker)
- [Obfuscation parameters](#obfuscation-parameters)
- [Logs and monitoring](#logs-and-monitoring)
- [Notifications](#notifications)
- [Diagnostics](#diagnostics)
- [Backup and restore](#backup-and-restore)
- [Removing it](#removing-it)
- [Debugging commands](#debugging-commands)
- [Security](#security)
- [The login page](#the-login-page)
- [The session cookie](#the-session-cookie)
- [The CSRF token](#the-csrf-token)
- [Security headers](#security-headers)
- [What a request without credentials gets](#what-a-request-without-credentials-gets)
- [The admin password and login name](#the-admin-password-and-login-name)
- [Additional accounts and permissions](#additional-accounts-and-permissions)
- [Basic auth for scripts](#basic-auth-for-scripts)
- [FAQ](#faq)
- [Support](#support)

## AmneziaWG 3.1 — the essentials

**Every server created here uses the full AmneziaWG 3.1 parameter set** — the
current generation of the protocol, header protection and both packet-shaping
switches included. The upstream build that speaks it is pinned by
`AWG_GO_VERSION` and `AWG_TOOLS_VERSION` in the `Dockerfile`. There is no
reduced-obfuscation mode to select instead, no switch that turns the
header-protection parameters on, and no way to create a server without them.

AmneziaWG 3.0 adds **header protection** on top of the junk-packet and padding
obfuscation of the earlier AmneziaWG generations: the 16-byte WireGuard packet
header (message type, receiver index, counter) — the part that stayed in the
clear even with 1.0/1.5/2.0 obfuscation — is encrypted with ChaCha20 under a
key (`HeaderProtectionKey`) shared by the server and the client. That removes
one of the last low-entropy, DPI-friendly signatures that WireGuard-based
protocols leave on the wire.

What the application does for you automatically:

*   Generates a fresh random 32-byte `HeaderProtectionKey` for every new server
    (unless you supply your own).
*   Honours the one hard requirement of the protocol: the padding values
    `S1`-`S4` must be **≥ 12 bytes**, because the 12-byte nonce of the header
    protection cipher comes from the start of that padding. The application
    checks this on the server side and refuses to create a server that breaks
    it.
*   Keeps the `HeaderProtectionKey` and every obfuscation parameter in sync
    between the server and each generated client config — nothing to copy by
    hand.
*   Turns on both packet-shaping switches, `RandomTrailers` and `DisableCookies`,
    for every new server and writes them into the matching client configs (see
    below — these two must agree on both sides).
*   Exposes the new optional AmneziaWG 3.0 "client-side" timing parameters
    (`ContentPaddingAddition`, `RekeyAfterTime`, `RekeyTimeout`,
    `RejectAfterTime`, `KeepaliveTimeout`, `MaxHandshakeAttempts`,
    `PersistentKeepalive`), so jitter can be added to the handshake and
    keepalive timings and to the content padding — otherwise those are
    WireGuard's constant, predictable timers. The full reference, the engine
    defaults and the recommended ranges are in the
    [Obfuscation parameters](#obfuscation-parameters) section.

### Header protection, random trailers, cookies

The two switches below arrived in a follow-up to header protection. They sit in
the `[Interface]` section like the rest; the earlier parameters are unchanged:

*   **`RandomTrailers`** — appends a random number of bytes to every packet,
    guided by the peer's "UDP window", which the engine derives from traffic
    that already passed. On a handshake packet the trailer is random data after
    the message; on a transport packet it is zeroes inside the encrypted
    payload. `ContentPaddingAddition`, when set, takes priority for transport
    packets, so the trailer is then added to handshake packets only. Handshake
    messages carry no constant size on the wire; in 3.0 their length was fixed,
    and therefore fingerprintable.
*   **`DisableCookies`** — the interface never answers with a cookie reply and
    skips the whole under-load branch on the receiving side: the MAC2 check, the
    cookie replies and the handshake rate limiting. The cookie exchange
    disappears as a signature (and as a surface for reflection attacks); the
    trade-off is that nothing rate-limits handshake floods while the flag is on.

**`RandomTrailers` is the one obfuscation setting that must match on both
sides.** The receiver accepts an oversized handshake only when the flag is on
for it as well, so a mismatch makes every handshake fail — silently, because
the packet simply fits no known shape and is dropped without a log line.
`DisableCookies`, although it sits next to it, is purely local: the engine
reads it in exactly one place — the "under load" branch on the receiving side —
so it can be turned on at the server without touching the clients.

The application writes both flags from the same stored values into the server
config, into every client `.conf` and into the `vpn://` link, so they stay
consistent — but a client built against an AmneziaWG older than these two
switches does not know the keys at all. Clear both checkboxes in the create-server
form for such clients; a missing key means "off".

## Features

*   **Servers and clients**: create, edit, start and stop AmneziaWG servers on
    one host, add clients, and hand out a `.conf` file, a QR code or a
    `vpn://` link.
*   **AmneziaWG 3.1, on by default**: header protection, random trailers,
    disabled cookies, junk packets, padding and header values are generated
    for every server and copied into each client config —
    [the essentials](#amneziawg-31--the-essentials).
*   **Per-client limits**: an expiry, a traffic allowance, or both; the panel
    suspends the client when either runs out — [limits](#expiry-and-traffic-allowance).
*   **Multiple administrators**: the built-in first administrator can create
    more accounts with roles and server scopes — super administrator, selected
    functions, server administrator, selected server configurations, and view
    only — from the **Users** page; every API call is checked against the
    account's permissions and scope — [Additional accounts and
    permissions](#additional-accounts-and-permissions).
*   **Your own values**: MTU, subnet, port, DNS and endpoint are set per
    server, with the environment supplying the defaults.
*   **Import an existing server**: paste its `.conf` and its keys, addresses,
    parameters and peers are kept as they are — [import](#import-a-server).
*   **Live traffic**: interface and peer counters, the last handshake and
    every client's endpoint, refreshed while the page is open.
*   **DNS through the server**: a new server answers its clients' queries on
    its own tunnel address — [DNS](#dns).
*   **IPv4 and IPv6**: the panel listens on both stacks and every server gets
    a ULA `/64` with NAT6 — [IPv6 and NAT6](#ipv6-and-nat6).
*   **Notifications**: one webhook for expired clients, used-up allowances,
    servers that stop and blocked logins, signed so the receiver can verify it
    — [Notifications](#notifications).
*   **Diagnostics**: a page that checks the tunnel device, the tools, the
    firewall, the public address, the DNS listener, the last handshake and the
    proxy setting — [Diagnostics](#diagnostics).
*   **Backup and restore**: the whole panel in one encrypted file; a restore
    refuses to run under a live tunnel — [Backup and
    restore](#backup-and-restore).
*   **Download bundle**: every client's `.conf`, `vpn://` link, QR image and a
    CSV of the clients in one `.zip`.
*   **REST API**: every action the UI takes is an endpoint behind the same
    login — [API endpoints](#api-endpoints).
*   **Ready for a central control panel**: an instance document with a stable
    ID and a capability list, a scoped token so the panel needs no admin
    password, and a heartbeat posted to the team's own receiver — [Central
    control panel](#central-control-panel).
*   **Six UI languages**: English, Spanish, French, Russian, Simplified and
    Traditional Chinese, from the browser's language list.
*   **Auto-start**: servers come back up with the container, and the firewall
    rules are written and removed with them.

## IPv6 and NAT6

AmneziaWG (like WireGuard) is a dual-stack protocol, and a client's default
`AllowedIPs` is `0.0.0.0/0, ::/0`. A tunnel that carries only an IPv4 address
accepts `::/0` but has nowhere to send that traffic, so IPv6 on the internet
does not work over it. Every server and every client therefore gets an IPv6
address automatically.

*   **Subnet**: an RFC 4193 ULA block, a `/64` per server, by default
    `fd42:<server ID>::/64` — the address says which server it belongs to. A
    taken block moves on to the next one, so two servers on one host never
    overlap. Only ULA blocks (`fc00::/7`) are accepted: the panel does not
    touch the host's public prefix.
*   **Addresses**: the server takes the first address of the subnet
    (`fd42:ab12::1`), clients the ones after it (`::2`, `::3`, …). A deleted
    client's address returns to the pool.
*   **`.conf`**: the `Address` line carries both addresses —
    `Address = 10.0.0.1/24, fd42:ab12::1/64` on the server and
    `Address = 10.0.0.2/32, fd42:ab12::2/128` on the client; in the server
    config the peer gets `AllowedIPs = 10.0.0.2/32, fd42:ab12::2/128`.
*   **NAT6**: when a server starts, `scripts/setup_iptables.sh` writes the same
    rule set into `ip6tables`, including
    `ip6tables -t nat -A POSTROUTING -s <subnet> -o <uplink> -j MASQUERADE`,
    where `<uplink>` is the interface the IPv6 default route names. The same
    lookup, in reverse, removes the rule set.
*   **The firewall follows the uplink, family by family**: both scripts read the
    interface from `ip route show default` and `ip -6 route show default` and
    print what is missing when there is no default route at all; a rule scoped
    with `-o eth+` — the container's bridge interface — matches nothing on a
    host network, or on any host whose uplink has another name. The tunnel
    rules (`INPUT`, `FORWARD`, `OUTPUT` for the `awg` interface) are written for
    every family the kernel has. The forwarding and masquerade rules are written
    only for a family with a default route **and** an address on that route: a
    masquerade pointing at an interface without one drops every packet without
    a counter. An IPv4-only host therefore gets no IPv6 NAT rules and keeps
    working on IPv4, and an IPv6-only host the other way round.
*   **`GET /api/system/iptables-test?server_id=…`** answers both questions: the
    rules that are there (`iptables_check`, keyed by the command that looked,
    read with `iptables -S` — the plain `-L` listing does not print the
    interface a rule is scoped to) and what the script decided about each
    family (`nat4`/`nat6`, with `state`, `uplink` and `source`). `state` is
    `ok` when the family has a route and a routable source; `ula-only` when
    IPv6 has only a unique local address — a Docker bridge hands out exactly
    that, so the rule is written and cannot reach the internet; `no-route` and
    `no-address` when there is nothing to masquerade onto, so no forwarding or
    NAT rule was written; `unavailable` when `ip6tables` is missing; `failed`
    when the NAT66 masquerade rule was rejected (a missing `ip6table_nat`
    module, for instance); and `unknown` when the script could not be asked.
    The same verdict is logged when the server starts.
*   **What the host needs**: forwarding on — `net.ipv6.conf.all.disable_ipv6=0`,
    `net.ipv6.conf.all.forwarding=1`, `net.ipv6.conf.default.forwarding=1`
    (already in `docker-compose.yml`) — plus the `ip6table_nat` module for
    NAT66. Docker refuses `sysctls` in the host network namespace, so with
    `network_mode: host` those switches belong on the host;
    `docker-compose.host.yml` drops them from the service and the container
    warns at startup when forwarding is off in its namespace. A namespace with
    IPv6 switched off altogether cannot host an `awg` interface at all —
    `awg-quick` fails to add the server's IPv6 address — which is why the
    compose file turns it back on for the container.
*   **What the container needs for IPv6 egress**: a global IPv6 address and a
    default route of its own. By default a container on a bridge network gets a
    unique local address at best (`fd00:…`/`fddd:…`), and Docker does not
    masquerade that onto the host's uplink, so clients' `::/0` traffic dies at
    the masquerade — `nat6.state` says `ula-only`. Publishing the port still
    makes the tunnel *reachable* over IPv6 (Docker proxies the host's IPv6 port
    to the container's IPv4 one). Two ways to get real egress:

    *   **A global prefix on the compose network** — a prefix your provider
        actually routes to this host, not a ULA:

        ```yaml
        networks:
          default:
            enable_ipv6: true
            ipam:
              config:
                - subnet: 2001:db8:1::/64
        ```

        The daemon has to allow it (`"ipv6": true` and `"ip6tables": true` in
        `/etc/docker/daemon.json`), and the host has to route that prefix to the
        bridge. `docker-compose.example.yml` carries the same block, commented.
    *   **A separate IPv6-enabled network** — same prefix requirement, but the
        service joins its own network instead of the default one. Compose
        creates it on the first `up` (as `<project>_awg6`) and removes it with
        `docker compose down`:

        ```yaml
        services:
          app:
            networks: [awg6]

        networks:
          awg6:
            enable_ipv6: true
            ipam:
              config:
                - subnet: 2001:db8:1::/64
        ```

        If you would rather create the network yourself, do it with the daemon
        and mark it external — compose then neither creates nor removes it:

        ```bash
        docker network create --ipv6 --subnet=2001:db8:1::/64 awg6
        ```

        ```yaml
        services:
          app:
            networks: [awg6]

        networks:
          awg6:
            external: true
        ```

    *   **Host networking** —
        `docker compose -f docker-compose.yml -f docker-compose.host.yml up -d`,
        where `WEB_UI_PORT`/`DEFAULT_PORT` are the host's ports and the
        forwarding switches are the host's.
*   **Reaching the panel over IPv6**: the listener is dual-stack (`tcp`), so
    `http://[2001:db8::1]:54845` answers exactly like the IPv4 address does.
*   **Reaching the tunnel over IPv6**: the engine is dual-stack by itself —
    `amneziawg-go` opens a `udp4` and a `udp6` socket on the server's port — so
    the same `[Interface]` answers on whichever family the client reaches it
    by. What has to exist is the path to the container: with the default port
    mapping Docker proxies the host's IPv6 port to the container's IPv4
    address, which works, and with `network_mode: host` the host's own
    addresses are used directly.
*   **Endpoint**: a client config's `Endpoint` accepts a host name, an IPv4
    address, or an IPv6 literal — with or without the brackets a `.conf` file
    writes it in; the panel stores the address canonically and brackets it when
    it writes the line. A host name with both an `A` and an `AAAA` record is the
    way to let each client pick its own family. A value carrying a port is
    refused: the port is the server's own and is appended by the panel. When the
    field is left empty the panel uses the detected public address, IPv4 first
    and IPv6 for a host that has no IPv4 at all.
*   **DNS on either stack**: `dns` (and `DEFAULT_DNS`) takes IPv4 and IPv6
    resolvers, comma separated; a name is refused, since it could not be
    resolved before the tunnel is up. A client on an IPv6-only network needs a
    v6 resolver — `8.8.8.8` is simply not routable there.
*   **Your own subnet**: the optional `subnet_v6` field of `POST /api/servers`
    and the "IPv6 subnet" row in the advanced form. An empty value means "pick
    a free `/64` yourself".
*   **Upgrading**: `web_config.json` is brought up to the current schema version
    by a migration — existing servers and clients get addresses — and the panel
    appends the addresses to the `.conf` files on startup (the `Address` line
    and the peers' `AllowedIPs`), so servers do not have to be recreated.

## DNS

By default a new server is its clients' DNS resolver. The client configs carry
the server's tunnel address — `10.x.x.1`, plus the ULA address when IPv6 is on
— instead of `8.8.8.8`, and the panel runs a small DNS proxy on those
addresses. The proxy forwards queries to the nameservers in
`/etc/resolv.conf`: the host's resolvers on Docker's default bridge, Docker's
embedded resolver (`127.0.0.11`) on a user-defined network, or the host's own
resolver with `network_mode: host`. Nothing has to be installed or
published, and the listener is bound to the tunnel addresses only, so it is not
an open resolver on the host's uplink. The upstream is whatever the container
itself uses; to change it, set Docker's `dns:` for the service or the host's
resolver, not a per-server field.

The create form's **Use this server as the clients' DNS resolver** switch is on
by default. Turning it off writes the server's own `DNS` list (what
`DEFAULT_DNS` seeds) into client configs instead. The list is disabled in both
dialogs while the switch is on — it is not what clients receive then — and the
value is kept, so turning the switch back off needs no retyping. The server
page's **DNS** fact names the server's own tunnel address in that state, not the
stored list. The same switch is in the server's edit dialog; a server created
before this feature keeps its custom list until it is turned on. A config already
imported by a client is not rewritten: download and import it again after
changing the switch.

A client whose `AllowedIPs` is narrowed so that it does not include the
server's tunnel address cannot reach the proxy. The default
`0.0.0.0/0, ::/0` does. With `network_mode: host`, a resolver already listening
on `0.0.0.0:53` on the host has the port before the panel does; the
Diagnostics page reports the missing listener, and the default bridge mode does
not have this conflict.

### Cache and capacity

The proxy remembers answers for as long as the answer itself allows. The
smallest TTL in a response bounds the entry, a negative answer lives for the SOA
minimum the authority sent (RFC 2308 §5), and a truncated, refused or failed
answer is never kept. A cached record's TTL is counted down as the entry ages,
so a client never receives a lifetime longer than the authority granted, and an
entry past its TTL goes upstream again. The question's own case is preserved:
the answer is rebuilt around the question the client sent, which keeps the
0x20-mixed-case check some stubs use against spoofing.

Questions that arrive while the same question is already in flight wait for
that one answer instead of asking again, so a page load that resolves the same
twenty names from two stacks is one exchange each. The cache is per server,
holds 4096 questions (a few MB at most), and is dropped when the server stops:
a restarted server asks again rather than handing out addresses it remembered
from before.

Up to 4096 queries per server are worked on at once. Beyond that a query is
dropped and the client retries, which costs a retry instead of an unbounded
pile of goroutines. The ceiling is also a memory ceiling: each query in flight
holds a goroutine and a 64 KiB answer buffer, so a server with 4096 queries
stuck on unresponsive upstreams would hold about 290 MB. Ordinary load stays far
below it — a query finishes in milliseconds, and identical questions share one
exchange — and `Options.MaxConcurrent` (Go API) moves the line.

## Architecture

### Components

**Go/Fiber backend** (`main.go`, `internal/`)

*   `main.go` — assembly only: reads the environment, brings up the manager, the
    Fiber app, the login guard (`internal/auth`), the REST routes and the
    panel (`internal/panel`), listens on `WEB_UI_PORT`
*   `internal/httpapi` — REST API route handlers: request decoding and turning
    the manager's typed errors into status codes. `routes.go` is the single
    route table: it registers every `/api/*` route, carries its account access
    rule (permission, all-servers and scope), its controller-token scope and
    its MCP tool metadata; `authz.go` enforces that access rule, and
    `instance.go` reads the controller scope from the same table. `mcp.go` and
    `mcp_dispatch.go` serve `POST /mcp`; a tool call is dispatched back through
    the same Fiber app as the signed-in account (signed by `auth` with a
    per-process secret), so there is no second implementation of any
    operation. `users.go` is the account API (`/api/me`, `/api/users`);
    `scope.go` trims server, client, traffic and diagnostics lists to the
    caller's server scope. It starts no process; the files it reads are the
    audit log, `/proc` for the uptime and the TLS pair's timestamps. `app.go`
    also builds the Fiber config and the listener from the TLS settings, and
    `tls.go` holds the certificate loader that follows the files on disk
*   `internal/manager` — business logic: the server and client lifecycle,
    suspension, quota, DNS, backup, import, interface status and a watchdog.
    The only owner of the config lock; one file per subject under
    `internal/manager/`
*   `internal/awg` — the only place that shells out: `awg`, `awg-quick`,
    `ip link`, the iptables scripts — behind the `Runner` interface, which the
    tests replace with the fake from `internal/awg/awgtest`
*   `internal/dnsproxy` — the per-server DNS listener on the tunnel addresses:
    UDP and TCP, forwarding to the nameservers in `/etc/resolv.conf`, with a
    SERVFAIL when no upstream answers, an answer cache bounded by the TTLs the
    authority sent, and one exchange per question even when several clients ask
    it at once. See [DNS](#dns)
*   `internal/wgconf` — the `.conf` text: rendering the `[Interface]` and the
    client config (one shared obfuscation parameter block for both sides),
    peer-block markers, suspended blocks, the default I1–I5, and reading a
    server config written somewhere else (`import.go`, strict about what it
    will keep — see [Import a server](#import-a-server))
*   `internal/amnezialink` — `vpn://` export in AmneziaVPN's native format
*   `internal/store` — reading and atomically writing `web_config.json` and the
    one-shot schema migrations (`migrations.go`)
*   `internal/config` — environment variables → `Settings`; the only place with
    `os.Getenv`, and `tls.go` is where the five TLS variables are parsed and
    validated before the listener opens
*   `internal/auth` — the way into the panel: the credential check (constant
    time, against the built-in administrator in `internal/adminpw` or a managed
    account in `internal/accounts`), the signed session cookie (carrying a
    managed account's session version), the per-address login limiter
    (`WEB_UI_LOGIN_RATE_LIMIT`), the login page embedded from
    `internal/auth/login.html` (the first-run page is the same document with
    `pageData.Setup` set; the wording for both lives in `i18n.go` and
    `setup.go` across the six languages), the double-submit CSRF token and the
    middleware that lets `/status`, `/login`, `/logout` and `/setup` through
    and answers everything else — see [Security](#security). It attaches the
    authenticated account's principal (role, permissions, server scope) for
    `internal/httpapi` to authorize; controller-token and link requests carry
    no account principal and stay under the controller route table. The
    in-process MCP account link (`accountlink.go`) is accepted only with an
    HMAC signed by a per-process secret, and attaches a principal the same
    way a session does.
*   `internal/adminpw` — the admin credential: the argon2id hash format, the
    `admin.hash` file on the config volume, the login name and its `admin.user`
    file, the one-time setup token a first start prints (its digest in
    `setup-pending`, removed the moment a password is set), and the
    `hash-password` / `reset-password` subcommands
*   `internal/accounts` — the additional accounts beside the built-in
    administrator: the role and permission catalogue, server scope, the
    `users.json` store on the config volume (one argon2id hash per account,
    atomic writes), validation, and every account's session version. The
    first administrator stays owned by `internal/adminpw` and is always a super
    administrator; this package adds users beside it. Changing an account
    advances its session version, so its old cookies stop working
*   `internal/security` — the response headers: the CSP and the nonce the
    panel's document and the login page carry, `X-Frame-Options`, `nosniff`,
    `Referrer-Policy`, and `Strict-Transport-Security` on a TLS response
*   `internal/audit` — the opt-in security log (`WEB_UI_AUDIT_LOG`): logins,
    logouts, rejected writes, an account call outside its permissions or server
    scope (`permission-denied`), a controller call outside its token's scope
    and API changes as JSON lines, kept to a window of time
    (`WEB_UI_AUDIT_RETENTION_HOURS`)
*   `internal/panel` — the panel as a browser sees it: one HTML document per
    request, rendered in the language the request asks for, the stylesheet and
    the ES modules beside it (all compiled into the binary with `go:embed`),
    and the API route `GET /api/servers/{id}/clients/{clientId}/qr.png`
    (behind `client_config.view`) drawing that client's config as a QR code
    (a payload up to 2953 bytes — the largest version at the lowest error
    correction — because Medium stops at 2331 and a full config outgrows it;
    anything longer is handed out as a file). The config text never travels
    in a URL query string, so reverse-proxy access logs cannot capture the
    private key. Every view path answers with the same document, so a URL can
    be shared and the
    back button works. Content hashes of the embedded files are both ETag
    validators and URL versions: the page names every asset as `?v=<hash>`,
    those answers are immutable for a year, and the bare names stay `no-cache`
    so an upgrade is never missed
*   `internal/i18n` — the six dictionaries, embedded, and the language
    negotiation (`Accept-Language` → the best tag the panel speaks), plus the
    `{{.Field}}` interpolation and plural forms the login page and the panel
    both use
*   `internal/publicip`, `internal/netutil`, `internal/atomicfile` — small
    helper packages: public address detection, subnet arithmetic, atomic file
    writes
*   No reverse proxy and no supervisor: the single compiled binary
    (`/usr/bin/api` in the container) does everything, and
    [`tini`](https://github.com/krallin/tini) runs as PID 1 only to reap
    orphaned child processes

**Panel** (`internal/panel`)

*   An ordinary document: a real DOM with selectable text, form controls a
    browser already knows, a URL per view, and the browser's own find,
    translate and clipboard. It is hand-written ES modules with no build step,
    no framework and no npm: the template, the stylesheet, the modules and the
    six dictionaries are embedded into the binary, so there is no bundle to
    build and nothing to copy into the image. The document is rendered once per
    language and every asset is read once at startup, so a page load is a
    lookup and one copy of the body
*   One shell, drawn once: a fixed sidebar (Overview, Servers, Clients, the
    Access group with Users for super administrators, and the Settings group
    with Notifications, Downloads, Backup and restore, Diagnostics and About,
    with the server and client counts beside Servers and Clients; pages the
    account's role or scope does not include are left out), a sticky top
    bar carrying the view's name and a theme switch, and a phone layout that
    folds the sidebar behind a hamburger and a scrim. The sidebar foot shows
    the signed-in account's username above *Sign out* and no connection light:
    a line reading *backend unreachable* appears there only while the panel
    cannot reach the backend. Dark and light
    are one stylesheet and one attribute on `<html>`; the choice is written
    before the first paint, so a stored light theme never flashes dark
*   Data as tables: `tables.js` is one component — a filter, sortable headings,
    a clickable row, a per-row menu, and a body that redraws on its own so the
    filter keeps the cursor. The Clients page holds every peer in the
    installation with its server as a column; a server has its own page with
    its facts, its actions and its clients
*   Status and traffic refresh by REST polling: the counters every 5 seconds
    with one `GET /api/traffic` request, the server list every 30 seconds (and
    right after every action). A hidden tab skips its rounds and refreshes as
    soon as it is visible again, so a background tab costs no CPU. The backend
    answers a traffic request from a three-second cache so several tabs do not
    run `awg` once each
*   All request and response structs live in `internal/api`, the module the
    backend and its tests both import: one copy, so the two sides cannot drift
    apart. The AmneziaWG rules live there too — the limits, `Validate` for an
    obfuscation parameter set, `ValidateCPS` for `I1`-`I5`, `GenerateObfuscation`
    — and the backend applies them before it writes a config, so a value the
    engine would refuse comes back as a `400` instead of an interface that will
    not come up. The form checks only what it can know on its own — a name, a
    port, a required field — and the parameter set is checked when it is sent.
    The field captions carry the recommended values, the placeholders the
    accepted range

### Directory layout

```
.
├── main.go                  # wiring: environment, manager, Fiber app, auth guard, REST routes
├── internal/                # one responsibility per package, see Components above
│   ├── httpapi/             # REST handlers (starts no process)
│   ├── manager/             # server and client lifecycle, quota, DNS, backup, import, watchdog
│   ├── awg/                 # every shell command, behind Runner (+ awgtest)
│   ├── wgconf/              # .conf text: rendering, peer blocks, I-settings
│   ├── amnezialink/         # vpn:// export
│   ├── store/               # web_config.json: loading, atomic writes, migrations
│   ├── config/              # environment, including the TLS settings (tls.go)
│   ├── auth/                # login page, accounts, session, CSRF, limiter, /setup
│   ├── accounts/            # roles, permissions, server scope, users.json
│   ├── adminpw/             # the built-in first admin: admin.hash, admin.user, the setup token
│   ├── totp/                # RFC 6238 codes for the second factor
│   ├── security/            # CSP nonce and the response headers
│   ├── audit/               # opt-in security log
│   ├── events/              # the ring of recent events and the one bus that publishes it
│   ├── notify/              # the webhook: queue, cooldown, delivery log
│   ├── dnsproxy/            # the per-server DNS listener on the tunnel addresses
│   ├── panel/              # the page, its stylesheet, its modules and the QR route
│   ├── i18n/               # the six dictionaries and the language negotiation
│   ├── api/                # wire types and the AmneziaWG rules both sides share
│   ├── publicip/            # public address detection
│   ├── sysinfo/             # CPU, memory and disk readings
│   ├── netutil/             # subnet arithmetic
│   ├── atomicfile/          # atomic writes
│   └── version/             # what /api/version answers
├── e2e/                     # browser tests on playwright-go, its own Go module (e2e/README.md)
├── scripts/                 # start.sh, the two iptables scripts, the licence and run-pruning helpers
├── docs/versions/           # what a version means here
├── licenses/                # upstream licence text that travels with the tree
├── .github/workflows/       # five workflows: image, e2e, licences, lint, DCO
├── Dockerfile               # multi-stage build with the pinned amneziawg-go and amneziawg-tools
├── docker-compose.yml       # base: runs the published image, no build
├── docker-compose.build.yml # overlay that adds `build: .` (used by `make run`)
├── docker-compose.host.yml  # overlay for `network_mode: host`
├── .env.example             # documented copy of the optional `.env`
├── Makefile
└── AGENTS.md                # repository conventions for coding agents
```

## Building and running locally

The tree builds with the Go version `go.mod` names, and that is the whole build:
the page, its stylesheet, its modules and the six dictionaries are embedded in
the binary, so there is nothing to compile separately and nothing to copy into
the image.

```bash
make help          # every target with its description
make build         # go build -o server.bin . — a build without docker
make build-server  # the old name for build, kept so existing scripts keep working
make vet           # go vet ./... over both modules (the server and e2e)
make licences      # the licence gate: strict allowlist + the named Unlicense exception (needs go-licenses)
make run           # docker compose -f docker-compose.yml -f docker-compose.build.yml up --build
                   # builds the full image from source (the Go binary + amneziawg-go + amneziawg-tools) and runs it
make exec          # a shell inside the running container
make e2e           # bring a clean test instance up and run the browser tests (playwright-go)
make profile-mem   # fetch a heap profile from the running instance and open it in go tool pprof
make profile-cpu   # collect a CPU profile (30 s) and open it in go tool pprof
make deploy        # build the image, save it to proxy.tar and deploy over ssh (the host is asked interactively)
```

`make run` is the simplest way to get a fully working container (with the real
AmneziaWG engine in user space, v3 capable) without installing anything but
Docker. It tags the result `amneziawg-ui:local`, so a locally built image never
overwrites the published one. Settings are optional: `.env.example` carries the
variables a deployment normally sets, with their defaults (the
[Environment variables](#environment-variables) table has the full list), and
`.env` is read when it exists — a clone without one starts on `54845/tcp` for
the web UI and `54844/udp` for the VPN, with no admin password: the first start
prints a one-time link to `/setup` in the log (`docker compose logs app |
grep -A5 'first start'`), where the password is chosen — and, with
`WEB_UI_USER` unset as well, the login name. The production
settings (their own ports and `WEB_UI_PASSWORD`) live separately in `deploy/.env`
— git ignores it, so create it once on the machine you deploy from: `make deploy`
builds the image, saves it as `proxy.tar`, copies it together with that file and
`docker-compose.yml` to the server, and starts it with `IMAGE=proxy:latest`.

### Browser tests

The panel is an ordinary document, so the tests in `e2e` say what they mean: a
selector, a click, an expectation. Nothing in the suite carries a coordinate, so
a row that moves or a menu that grows an entry cannot make a click land
somewhere else. A screenshot of the walk is saved into `e2e/shots/` at every
step. `TestPhoneNavigation` opens the panel in a 390-pixel touch context - the
sidebar folded into its slide-over, the hamburger opening it, a nav entry
closing it again - and `TestPanelShot` captures the phone layout beside the
desktop one. They are written in Go on
[playwright-go](https://github.com/mxschmitt/playwright-go) and live in their
own `e2e` module so the dependency stays out of the main `go.mod`. The tests
share one backend and build on each other's state, so `go test` runs them in
file order on a single thread, and they expect an instance with no servers
configured. Node.js is not needed: on the first run `TestMain` downloads the
Playwright driver (with its own Node) into `~/.cache/ms-playwright-go`, and the
browser is the Chrome installed on the machine.

```bash
make e2e
```

`make e2e` brings the instance into that state itself: `make e2e-reset` removes
the test container and its volume, rebuilds the image, starts it and waits for
`/status` to answer. It is deliberately separate from the one `make run` leaves
behind — its own container `awgui-test`, volume `awgui-test-data` and port
`51836` — because wiping state before the tests must not touch the servers you
are working on. It stays up after the run so a failing test can be inspected;
`make e2e-down` removes the container together with the volume.

These are overridden with Makefile variables: `E2E_IMAGE`, `E2E_NAME`,
`E2E_VOLUME`, `E2E_PORT`, `E2E_URL`, `E2E_PASSWORD`, `E2E_TIMEOUT` and
`E2E_TEST_TIMEOUT`.
Running the tests against an instance that is already up, without recreating
anything, still works directly:

```bash
cd e2e && AWG_URL=http://localhost:54845 go test -count=1 -v .
```


## API endpoints

Every route except `/status`, `/login`, `/logout` and `/setup` needs a session
cookie or an `Authorization: Basic` header (see [Security](#security)). A request
that carries neither and asks for JSON — anything under `/api` or `/debug`, or any
request with `Accept: application/json` — is answered with `401` and
`{"error":"authentication required"}`; a browser navigation is redirected to the
login page instead. An authenticated account without the permission or server
scope a route needs is answered with `403` and an error sentence; controller
tokens and the push-mode link keep their own allow-list instead of an account's
permissions.

### API conventions

- Every REST route lives under `/api`, and `internal/httpapi/routes.go` is the
  single table where it is declared: handler, account access rule, optional
  controller-token scope and optional MCP tool. The JSON shapes below are the
  contract; `Cache-Control: no-store` is set on every `/api` response.
- Request bodies are JSON (`Content-Type: application/json`). Answers are JSON
  except the file-download routes (`text/plain` `.conf`, `application/octet-stream`
  backup), which carry `Content-Disposition`. Exported configs and links are
  the only answers that contain private keys; list, status and edit responses
  blank `server_private_key` and `client_private_key` (the preshared key stays
  in a client object, as the REST contract has always carried it).
- Errors use one shape, `{"error": "sentence naming the problem"}`, with
  `400` for malformed values or bodies, `401` for missing or wrong credentials,
  `403` for a permission, server scope or CSRF refusal, `404` for a missing
  server, client or account, `409` for a state conflict (duplicate port/subnet,
  interface running, no private key, duplicate account), and `503` for a host
  capability that is unavailable. Refused account calls add a
  `permission-denied` audit line when auditing is on.
- Authentication and CSRF are the same for every route: a session cookie
  (`awg_session`) with the double-submit token in `X-CSRF-Token` for browser
  calls, or `Authorization: Basic` for scripts, which is CSRF-exempt. Full
  roles, permissions and server scope are in the next section.
- AI agents can reach the same operations as MCP tools at `POST /mcp`; see
  [MCP endpoint (`/mcp`)](#mcp-endpoint-mcp). MCP is a thin adapter over these
  routes rather than a second API.

### Accounts and permissions

The built-in first administrator (the name and password in
[The admin password and login name](#the-admin-password-and-login-name)) is
always a super administrator. Additional accounts live in `/etc/amnezia/users.json`
(mode `0600`), created and edited through the **Users** page or these routes:

| Route | What it does |
|---|---|
| `GET /api/me` | The signed-in account: username, role, effective `permissions`, `server_ids` (empty = all servers), `all_servers`, `builtin` |
| `POST /api/me/password` | `{"current_password":"…","new_password":"…"}` for a managed account. Advances its session version, so every cookie it had (including the current one) stops working; the built-in administrator uses `reset-password` or `WEB_UI_PASSWORD` instead |
| `GET /api/users` | All accounts: the built-in administrator first, then managed accounts. Password hashes never appear; `permissions` is the effective list |
| `POST /api/users` | `{"username","password","role","permissions":[…],"server_ids":[…],"disabled":false}`. Password at least 8 characters; usernames are case-insensitively unique, including against the built-in name. `users.manage`, `backup.create` and `backup.restore` are refused for a `feature` account |
| `PUT /api/users/{id}` | Change any of `username`, `password`, `role`, `permissions`, `server_ids`, `disabled`. Omitted fields stay; an omitted/empty `password` keeps the current hash. Every update advances the session version. An account cannot disable, delete or change the role of itself; the built-in `primary` row is read-only here |
| `DELETE /api/users/{id}` | Remove an account. Its cookies and Basic credential stop working at once |

Roles (`role`) and their fixed effective permissions:

| Role | What it may do | Default scope |
|---|---|---|
| `super_admin` | Everything, including `users.manage`, panel settings, backups and the audit log — the same permissions as the built-in first administrator | All servers |
| `feature` | Exactly the custom `permissions` list (every permission below except `users.manage`, `backup.create` and `backup.restore`), with read prerequisites added automatically | All servers, or `server_ids` |
| `server_admin` | Create, edit, start, stop and delete servers; manage clients and view/download configs; diagnostics; refresh public IP; traffic | All servers, or `server_ids` |
| `server_config` | Edit server settings, start/stop and manage clients and configs, on the selected servers only. Cannot create or delete servers, change panel settings, restore backups, read the audit log or manage accounts | **Must** name at least one server in `server_ids` |
| `viewer` | Read everything: servers, clients, server and client configs, traffic, diagnostics, masked settings and the audit log. No write, no backup, no accounts. Settings and the audit log are installation-wide, so a server-scoped viewer is refused those two routes | All servers, or `server_ids` |

The custom permission names are `servers.view`, `servers.create`,
`servers.update`, `servers.delete`, `servers.start_stop`, `server_config.view`,
`clients.view`, `clients.create`, `clients.update`, `clients.delete`,
`clients.state`, `client_config.view`, `traffic.view`, `diagnostics.view`,
`system.refresh_ip`, `settings.view`, `settings.update`, `audit.view`,
`backup.create`, `backup.restore` and `users.manage`: the last three are
reserved to super administrators and never grantable to `feature`. Backups are
installation-wide (an archive carries every private key, the admin password
hash and `users.json`; a restore replaces all of them), as are the panel
settings and the audit log. A feature account gets the read permissions its
chosen functions need — for example `clients.create` also carries
`clients.view` and `servers.view` — so a permission that depends on a page list
is never a broken half-state.

Server scope is applied to every route that names a server
(`/api/servers/{id}/…` and `/api/system/iptables-test?server_id=…`): another
server is `403`. `GET /api/servers`, `/api/clients`, `/api/traffic` and
`/api/system/diagnostics` are trimmed to the account's servers, and the counts
in `/api/system/status` count only those servers. Creating or importing a server
(`POST /api/servers`, `/api/servers/import`), refreshing the public IP
(`POST /api/system/refresh-ip`), the panel settings (`/api/settings` and the
webhook test), the audit log and backup/restore are installation-wide routes:
they require an unrestricted account (`server_ids` empty), so a server-scoped
account is refused (`403`) there. The route table in `internal/httpapi/routes.go` is an allow list: every
`/api/*` route is declared there with its permission, all-servers flag, scope
rule, controller scope and MCP tool, so a route cannot be added without saying
who may call it. The panel's `/panel` pages are documents; the data they draw
is still refused by these API checks, and a page the account's role leaves out
renders a *No access* page.

`GET /api/servers/{id}/config`, `/api/servers/{id}/clients/{clientId}/config`
and config-both/link routes hand out private keys and are separately gated by
`server_config.view` and `client_config.view`. A read-only account that carries
those permissions can therefore see the same secrets an operator can; choose
the viewer's server scope, or leave those two permissions off a custom account,
when that is not wanted.

### Server management

#### Create a server

```yaml
POST /api/servers
Content-Type: application/json

{
  "name": "My VPN Server",
  "port": 54844,
  "subnet": "10.0.0.0/24",
  "subnet_v6": "fd42:ab12::/64",
  "mtu": 1280,
  "endpoint": "vpn.example.com",
  "dns": "8.8.8.8,1.1.1.1",
  "dns_via_server": true,
  "obfuscation": true,
  "auto_start": true,
  "obfuscation_params": {
    "Jc": 8,
    "Jmin": 8,
    "Jmax": 80,
    "S1": 50,
    "S2": 60,
    "S3": 20,
    "S4": 16,
    "H1": 1000,
    "H2": 2000,
    "H3": 3000,
    "H4": 4000
  }
}
```

`endpoint` and `dns` are optional: without them the detected public IP and
`DEFAULT_DNS` are used. `dns_via_server` is on by default: the `dns` list is
then stored but not written into client configs, which receive the server's
tunnel address instead; set it to `false` to put the list back in the configs.
`dns` accepts either a comma separated string or an
array of strings, on either stack (`2606:4700:4700::1111` is a resolver like
any other). `endpoint` is a host on its own — a name, an IPv4 address, or an
IPv6 literal with or without brackets — and a value carrying a port
(`vpn.example.com:54844`), a scheme or an IPv6 zone (`fe80::1%eth0`) answers
`400`: the port is the server's own and is appended to every client config, and
a zone names an interface on the machine that dials, which is the client.
`port`, `subnet` and `mtu` work differently: an omitted field falls back to
`DEFAULT_PORT`, `DEFAULT_SUBNET` and `DEFAULT_MTU`, and the panel's form starts
from those same three plus `DEFAULT_DNS` — which is why they are worth setting
even when every server is created through the UI. `auto_start` follows the same
rule: an omitted field takes `AUTO_START_SERVERS`, and the form's switch starts
from that value as well, so a server created either way follows it until
somebody changes it.

`subnet_v6` is optional too: an empty value (or a missing field) means "take a
free ULA `/64` of the form `fd42:<server ID>::/64`". The subnet must be a ULA
block (`fc00::/7`) with a prefix between `/48` and `/120`; overlapping another
server's subnet answers `409`, a malformed block `400`. The response, like
`GET /api/servers`, carries `subnet_v6` and `server_ipv6`, and a client carries
`client_ipv6`.

`subnet` has bounds for the same reason: it is a route on the host, not just an
address range. It must be an IPv4 CIDR with a prefix between `/8` and `/30` and
may not come from `0.0.0.0/8`, `127.0.0.0/8`, `169.254.0.0/16`, `224.0.0.0/4`
or `240.0.0.0/4`. A wider block — `0.0.0.0/0` above all — would put a route for
it (for `/0`, the default route) on the interface when the server starts, which
takes the host itself off the network. `10.0.0.0/8` is still allowed: a large
private range is a deployment choice, a default route is not.

#### Import a server

```yaml
POST /api/servers/import
Content-Type: application/json

{
  "name": "old box",
  "config": "[Interface]\nPrivateKey = ...\nAddress = 10.9.0.1/24\nListenPort = 54844\n...",
  "auto_start": true
}
```

A server `.conf` written by another installation becomes a server whose
interface is kept as it is: the private key, the addresses, the listen port, the
MTU and every obfuscation parameter (including `HeaderProtectionKey`), so the
clients that already hold a config keep working. Every `[Peer]` becomes a
client, with the public key, the preshared key and the address it had; a comment
directly above a block names that client. `name` is optional and defaults to
"Imported server", `auto_start` follows `AUTO_START_SERVERS`.

An imported peer carries no private key — a server config never had one — so its
own `.conf` and `vpn://` link cannot be produced again (`409`, and the client
menu leaves those entries out): the device already has that config. Everything
else about it works: it can be suspended, capped, reset and deleted, and the
server can be started, stopped and edited like any other.

What cannot be imported faithfully is refused with a `400` that says which line:
`PostUp`/`PostDown`/`PreUp`/`PreDown`/`Table`/`FwMark` (an import cannot keep a
script that runs as root), keys this panel does not know, two IPv4 addresses on
one `Address` line, a peer whose `AllowedIPs` route a subnet rather than name
itself, an address outside the server's subnet, and an AmneziaWG config written before
header protection existed (no `HeaderProtectionKey`, no `H1`-`H4`), which this
panel cannot reproduce.
A port or subnet another server already holds answers `409`.

#### Obfuscation: one mode, no flags

There is one obfuscation mode: `"obfuscation": true` enables the full
parameter set of the pinned AmneziaWG build, header protection included. There
is no reduced mode to ask for and no `awg2`/`awg3` request flag.

*   `S1`, `S2`, `S3`, `S4` must be **≥ 12** (the header protection cipher takes
    its 12-byte nonce from the start of that padding); otherwise the server
    rejects the request. A request that omits `obfuscation_params` gets four
    **separate** values that differ from each other, and `H1`-`H4` at 1/2/3/4;
    the documentation's advice is the other shape — all four equal — and the
    create form's *Generate random parameters* button rolls the same four
    separate values the backend would have generated, leaving them in the fields
    for editing. A field omitted from `obfuscation_params` is generated the same
    way, so a request may carry only the values it cares about (the create form
    sends what the operator typed and leaves the rest out); an omitted
    `RandomTrailers` or `DisableCookies` takes its default, on. More in the
    [Obfuscation parameters](#obfuscation-parameters) section.
*   `S4` rides on every transport packet, so the whole packet has to fit a
    1500-byte path: `MTU + 60 + S4 ≤ 1500`, with `S4` at least 12. A padding of
    12 to 15 therefore leaves room up to an MTU of 1428; from 1429 on no
    padding the engine accepts keeps a full-size packet inside the path, and
    the request answers `400`. Choose a lower MTU, or turn obfuscation off.
*   A 32-byte `HeaderProtectionKey` in base64 is required; it is generated
    automatically if you do not pass one in `obfuscation_params`. It must match
    byte for byte between the server and each of its clients — for the configs
    the application generates, that happens automatically.
*   The optional "client-side" timing parameters (each side applies them to its
    own behaviour, so they do not have to match): `ContentPaddingAddition`,
    `RekeyAfterTime`, `RekeyTimeout`, `RejectAfterTime`, `KeepaliveTimeout`,
    `MaxHandshakeAttempts`, `PersistentKeepalive`. Each takes an integer or an
    `"a-b"` range (for example `"5-10"`), written as a JSON string; a single
    value may also be a bare JSON number. Leave it empty to use the engine
    defaults.

    Each of them is stored by `awg(8)` as a pair of `uint16`, so both bounds of
    the range must fit `0-65535`, and the second must not be below the first;
    the form's field captions state that, and the backend checks it before the
    config is written.

    | Parameter | Engine value (unset) | Recommended range |
    |---|---|---|
    | `ContentPaddingAddition` | off (16-byte alignment) | `0-64` |
    | `RekeyAfterTime` | 120 s | `100-140` |
    | `RekeyTimeout` | 5 s | `4-7` |
    | `RejectAfterTime` | 180 s | `160-200` |
    | `KeepaliveTimeout` | 10 s | `8-12` |
    | `MaxHandshakeAttempts` | 18 | `14-20` |
    | `PersistentKeepalive` | 25 s | `22-30` (from the example in `amneziawg-go`'s own README) |

    The "engine value" column is taken straight from `device/constants.go` in
    the upstream `amneziawg-go` source tree (WireGuard's standard timing
    constants).
    An officially documented recommended range exists only for `Jc` (`4-12`)
    and `PersistentKeepalive` (`22-30`) — the rest of the "recommended range"
    column is conservative jitter around the defaults, not an official
    recommendation: AmneziaWG does not publish one.

*   The two packet-shaping switches, `RandomTrailers` and
    `DisableCookies` — plain JSON booleans, both **on** when the server
    generates the parameters itself:

    | Parameter | Type | Default | Notes |
    |---|---|---|---|
    | `RandomTrailers` | bool | `true` | A random "trailer" on every packet; **must match on server and client** |
    | `DisableCookies` | bool | `true` | Never send a cookie reply; the under-load MAC2 check and handshake rate limiting are skipped |

    Pass `"RandomTrailers": false` (and/or `"DisableCookies": false`) in
    `obfuscation_params` to leave them off. A disabled flag is written as *the
    complete absence of the line* rather than `= off`, because a parser that
    predates these two keys rejects an unknown key outright and would refuse to
    import the config.

```yaml
POST /api/servers
Content-Type: application/json

{
  "name": "My VPN Server (header protection)",
  "port": 54844,
  "subnet": "10.0.1.0/24",
  "mtu": 1280,
  "obfuscation": true,
  "obfuscation_params": {
    "Jc": 8, "Jmin": 8, "Jmax": 80,
    "S1": 50, "S2": 66, "S3": 20, "S4": 16,
    "H1": 1000, "H2": 2000, "H3": 3000, "H4": 4000,
    "ContentPaddingAddition": "0-64",
    "RekeyAfterTime": "100-140",
    "PersistentKeepalive": "22-30",
    "RandomTrailers": true,
    "DisableCookies": true
  }
}
```

> [!NOTE]
> **Bringing an existing server onto these parameters** is a deliberate step.
> Nothing rewrites a stored `.conf`: a server keeps the parameters it was
> created with, and a missing `RandomTrailers` or `DisableCookies` key means
> "off". To move one, recreate it and hand out the client configs again — an
> old config has no matching `HeaderProtectionKey` and cannot connect once the
> server sends one.

#### Roll a parameter set (for the create form's generate button)

`GET /api/obfuscation-params?mtu=1280`

Answers one freshly rolled set — `Jc`, `Jmin`, `Jmax`, `S1`-`S4` and `H1`-`H4`,
four separate paddings — that `Validate` accepts at the MTU it was asked for.
Nothing is stored and no server is created: the panel's *Generate random
parameters* button in the create dialog calls this and leaves the numbers in the
fields, so the set an operator edits is the shape the backend would have
generated from an empty form. An MTU outside `1280`-`1440`, or none at all, is
answered for the deployment default (`DEFAULT_MTU`).

The answer never carries a `HeaderProtectionKey`: the key has to be created
with the server, so the key every client config copies is the one the interface
runs with.

#### List servers

`GET /api/servers`

Every list, status and edit response — this one, the client lists and the
`client` object an add/edit returns — carries `server_private_key` and
`client_private_key` as empty strings. Only the config endpoints above hand a
key out, because that is what they exist for.

#### Start a server

`POST /api/servers/{server_id}/start`

#### Stop a server

`POST /api/servers/{server_id}/stop`

#### Delete a server

`DELETE /api/servers/{server_id}`

Stops the interface first if it is up, then removes the server's `.conf`, the
parked blocks of its suspended clients, and the server with its clients from
`web_config.json`. The parked blocks go too: they are keys on disk that nothing
would own once the server is gone.

#### Change a server's settings

```yaml
PUT /api/servers/{server_id}
Content-Type: application/json
{
  "endpoint": "vpn.example.com",
  "dns": ["8.8.8.8", "2606:4700:4700::1111"],
  "dns_via_server": true,
  "mtu": 1280,
  "auto_start": true
}
```

Every field is optional and an omitted one is left alone. `endpoint` is the
host clients dial; an empty string clears it, so the server follows the
detected public address again. `dns` is the stored custom list, `dns_via_server`
switches between that list and the server's own tunnel address, and `mtu` is
what new client configs are generated from. `auto_start` is whether the server
comes up with the container.

`mtu` may only change while the interface is down (`409` otherwise: the
interface has to be re-created), and the new value is validated against the
server's obfuscation parameters, so an MTU their padding no longer fits answers
`400` and leaves the `.conf` untouched. The rewrite replaces only the
`[Interface]` section — every peer block stays exactly where it was. The subnet,
the port and the keys are not editable: changing any of them invalidates every
config already handed out, which is what deleting and recreating the server is
for.

#### Get a server's configuration

`GET /api/servers/{server_id}/config`

#### Download a server's config

`GET /api/servers/{server_id}/config/download`

#### Server information

`GET /api/servers/{server_id}/info`

#### Traffic

`GET /api/traffic`

The interface and peer counters of every server plus the host readings in one
response — what the frontend polls every 5 seconds:

```json
{
  "timestamp": 1757577600,
  "server_traffic": {
    "<server_id>": { "rx": "1.20 MB", "tx": "3.40 MB", "rx_bytes": 1258291, "tx_bytes": 3565158, "uptime_seconds": 4215 }
  },
  "client_traffic": {
    "<server_id>": {
      "<client_id>": {
        "received": "…", "sent": "…", "last_handshake": "…", "endpoint": "…", "online": true
      }
    }
  },
  "system": {
    "cpu": { "cores": 8, "busy_seconds": 1743.9, "total_seconds": 16755.8 },
    "memory": { "total": 36252966912, "used": 10900393984 },
    "storage": { "total": 105689374720, "used": 26422362112 }
  }
}
```

Every value is a snapshot: `rx_bytes`/`tx_bytes` and `cpu` are cumulative
counters since the interface came up and since the system booted, and the
derived figures are differences between two consecutive responses. The server
and client bytes come from one source: `awg show all dump` when the installation
runs more than one server, which answers for every interface in one process, and
`awg show <iface> dump` per server otherwise (falling back to
`awg show <iface>` plus `awg show <iface> transfer` on an `awg` without `dump`).
The server figure is the sum over its peers, so it always equals the sum of the
client rows (peers written into the `.conf` outside the panel count in the sum
but get no row). An `awg` that refuses `show all dump` is asked the per-server
way from then on; the refusal is remembered until the container restarts.
Only the page keeps the 5-minute history; the server remembers nothing between
requests. `storage` is the filesystem under `/etc/amnezia/amneziawg` (the
config volume), `memory` is as `free` reports it (used = total − available). A
reading that could not be taken comes back as zeros.

### Client management

#### Add a client

```yaml
POST /api/servers/{server_id}/clients
Content-Type: application/json
{
  "name": "Alice's Phone",
  "apply_i_settings": false,
  "i_settings": {},
  "allowed_ips": "0.0.0.0/0, ::/0",
  "suspend_at": "2026-12-31T00:00:00Z",
  "traffic_limit": 53687091200
}
```

`allowed_ips` is a comma separated list of CIDRs and is validated before
anything is stored: an entry the engine cannot parse (`not-a-cidr`, a bare
address, a stray comma) answers `400`, instead of being written into a client
config that then refuses to start on the user's machine. An empty value means
the full-tunnel default. The keys of `i_settings` are `i1`–`i5`; anything else
is refused rather than stored and silently dropped.

`suspend_at` (RFC 3339) and `traffic_limit` (bytes) are the expiry and the
allowance described in [Expiry and traffic allowance](#expiry-and-traffic-allowance).
Both are optional: an omitted or empty `suspend_at` and a `traffic_limit` of 0
mean a client with neither a deadline nor a limit, which is what a client had
before the two fields existed.

#### List a server's clients

`GET /api/servers/{server_id}/clients`

#### List all clients (across every server)

`GET /api/clients`

#### Delete a client

`DELETE /api/servers/{server_id}/clients/{client_id}`

#### Change a client's AllowedIPs

`PUT /api/servers/{server_id}/clients/{client_id}/allowed-ips`

#### Change a client's I-settings (the I1-I5 signature packets)

`PUT /api/servers/{server_id}/clients/{client_id}/i-settings`

#### Suspend / activate a client (drop the peer on the fly without deleting it)

`POST /api/servers/{server_id}/clients/{client_id}/suspend`
`POST /api/servers/{server_id}/clients/{client_id}/activate`

#### Set a client's expiry

`PUT /api/servers/{server_id}/clients/{client_id}/suspend-time`

The body is `{"suspend_at": "<ISO 8601>"}` or `{"suspend_at": null}` to clear
it. The time is the client's expiry: once it passes, the pass described in
[Expiry and traffic allowance](#expiry-and-traffic-allowance) suspends the
client and clears the field, so a client switched back on by hand afterwards
stays on.

#### Reset a client's traffic counter

`POST /api/servers/{server_id}/clients/{client_id}/reset-traffic`

Zeroes `traffic_used` and leaves `traffic_limit` alone: it is how an operator
starts a fresh allowance. Activating a client that was suspended for using up
its traffic does the same thing, because otherwise the next pass would put it
straight back down.

#### Expiry and traffic allowance

Each client carries two independent limits. `suspend_at` is an expiry, and
`traffic_limit` is an allowance in bytes (`traffic_used` counts what has been
used; 0 means no limit). One pass enforces both, once a minute: it reads the
peer counters of every server that has a limited client, adds what each client
used since the previous reading, and suspends every active client whose expiry
has passed or whose traffic is used up. `suspend_reason` records which of the
three suspended it — `expiry`, `quota`, or `manual` for a suspension somebody
asked for — and the client row shows that rather than a plain "suspended".

The counters behind `traffic_used` are the ones `awg show … dump` reports. They
are cumulative since the interface, or the peer, came up, and fall back to zero
whenever either is re-created, so the panel stores its own total:
`traffic_rx_base`, `traffic_tx_base` and `traffic_base_at` are the reading the
next pass differences against. A counter that went backwards becomes the new
baseline instead of negative traffic, a limit that is set later starts counting
from the next reading rather than charging for traffic that predates it, and
the whole total survives a restart because the sample is stored with the
config.

Two consequences are worth knowing. A client can overshoot its allowance by up
to a minute of traffic, because the pass is the only thing looking. And the
page follows the backend on a thirty-second poll, so a client the pass suspended
a moment ago turns into `suspended` on screen within half a minute, with nothing
clicked.

A client is a row in a table: its name and addresses, its state, its allowance,
its deadline and its last handshake. The allowance is two figures and a bar that
turns amber at four fifths and red at the limit; the deadline is time left
rather than a date, because `in 3d 4h` is the figure to weigh while a date makes
the reader do the subtraction. A client that is off, that expires within a week
or that has used four fifths of its allowance is counted on the overview and
marked in its row.

Every table has a filter field, and its headings sort: a click on a heading
sorts by it, a second click reverses it. On a server's own page the filter
appears once it has five clients, because two peers are read at a glance. On a
phone the columns that carry detail - the endpoint, the traffic, the expiry,
the handshake, the server a peer belongs to - fold away, and the rest stays a
table rather than turning into a stack of cards.

A form in a dialog submits on Enter, and Escape closes the top dialog —
including while a field has focus, which is the case a dialog is opened for.

A dialog is a column: a head with the title and the close button, a body that
scrolls and a footer with the actions, bounded by the screen at every width. The
long forms - the client editor with its signature packets, a config with a QR
code and the text behind it - scroll inside that body, so the buttons stay where
the reader left them, on a desktop and on a phone.

The suspension itself is the ordinary one: the peer block leaves the server's
live `.conf`, the block is kept under `suspended/`, and the interface is synced,
so an expired client cannot reconnect until it is activated.

#### Change everything about a client in one request

```yaml
PUT /api/servers/{server_id}/clients/{client_id}
Content-Type: application/json
{
  "allowed_ips": "10.0.0.0/8, ::/0",
  "apply_i_settings": true,
  "i_settings": { "i2": "<b 0xd100000001><rc 8><t><r 50>" },
  "suspend_at": "2026-12-01T22:00:00Z",
  "traffic_limit": 53687091200,
  "traffic_used": 0
}
```

The dialog uses this one: the three narrower updates above are each their own
write, so a value the second refuses leaves the first applied while the UI
reports a failure. Here every field is optional and an omitted one is left
alone, `"suspend_at": ""` clears the expiry, `traffic_limit` 0 removes the
allowance, and a value that fails validation (`allowed_ips`, an I-packet, a
timestamp) applies none of the request. `traffic_used` sets the counter behind
the allowance — 0 restarts it — and drops the sample it is differenced against,
so the first pass after a reset baselines instead of counting the client's
earlier traffic; changing it requires `clients.state` (the same permission as
`reset-traffic`), not just `clients.update`. Mutation responses carry the
rendered `.conf` only when the account also has `client_config.view`.

#### Download a client config as `text/plain` (a .conf file)

`GET /api/servers/{server_id}/clients/{client_id}/config`

#### A client config as text and as QR/JSON at once

`GET /api/servers/{server_id}/clients/{client_id}/config-both`

#### A client config as a QR code PNG

`GET /api/servers/{server_id}/clients/{client_id}/qr.png`

The client config is looked up on the server behind `client_config.view`; the
private key never appears in a URL query string, so reverse-proxy access logs
cannot capture it.

#### Native AmneziaVPN link (`vpn://…`)

`GET /api/servers/{server_id}/clients/{client_id}/link`

The plain-`.conf` importer in the official `amnezia-client` app always marks an
imported AWG config as the outdated `amnezia-awg` container (shown as
"AmneziaWG 2.0", without header protection) instead of the current
`amnezia-awg2`. This native link carries the `container` and
`protocol_version` fields the app uses to recognise the server as AmneziaWG
3.x. In the UI it is the *AmneziaVPN link* button in the client config dialog.

#### Default I-settings (the I1-I5 values applied under `apply_i_settings`)

`GET /api/default-i-settings`

### System endpoints

#### System status (public IP and the like)

`GET /api/system/status`

#### Refresh the public IP

`POST /api/system/refresh-ip`

Re-detects the host's public address. A server created without an `endpoint`
of its own follows it: every client config generated afterwards carries the
new address. A server created with an `endpoint` — a name or an address the
operator typed — keeps that one. Configs already downloaded are not rewritten;
regenerate them after a refresh that changed the address.

It is a `POST` because it is not a read: it makes outbound requests and can
rewrite `web_config.json`. When no service answers, the address already in
force is kept and the request answers `503` — replacing a working address with
the `YOUR_SERVER_IP` placeholder would break every config generated afterwards.
A server's endpoint can also be set or cleared directly with the `PUT
/api/servers/{server_id}` request above.

#### iptables check

`GET /api/system/iptables-test?server_id=abc123`

Every rule `scripts/setup_iptables.sh` should have left, keyed by the command
that looked for it, with `Found` or `Not found` as the value — read with
`iptables -S`, since the plain `-L` listing does not print the interface a rule
is scoped to. Alongside it `nat4` and `nat6` carry the script's own verdict for
each family (`state`, `uplink`, `source`), which is what tells a rule that is
present apart from a rule with something routable to masquerade onto. A server
without an IPv6 subnet has no `ip6tables` rules to look for, but `nat6` still
reports the host's IPv6 view.

#### Build identity

`GET /api/version`

```json
{"version":"c7fc127","commit":"c7fc1277","build_time":"2026-11-19T16:49:46Z","go":"go1.27.x"}
```

The first three are put into the binary by the linker, so they are the build's
own, not something the process worked out at startup: the Makefile and the
workflow take them from git and the clock, the Dockerfile carries the same three
as image labels (`org.opencontainers.image.version`, `.revision`, `.created`), and
a binary nobody passed them to answers `dev` / `unknown` — which is also true.
Behind the login like the rest of the API. See
[docs/versions/README.md](docs/versions/README.md) for what a version means in
this project, and [Verifying a published image](#verifying-a-published-image)
for checking a pulled image against the commit it claims.

#### The instance document (controller mode)

`GET /api/instance` — what a central control panel reads to recognise this
installation and learn what it may do with it. It answers `403` unless the panel
was started with `WEB_UI_CONTROLLER=true`; the token, the modes, the heartbeat
and the scopes behind it are in [Central control panel](#central-control-panel).
An installation in push mode answers the same `403`, because it publishes
nothing — what it has to say travels on the beat instead.

```json
{
  "instance_id": "0b9d2e5c-6a41-4c0e-9c55-2f0f0c7d5e11",
  "api_version": 4,
  "version": "2026.12.09",
  "commit": "250b011",
  "total_servers": 2,
  "total_clients": 8,
  "active_servers": 2,
  "uptime_seconds": 5821.4,
  "timestamp": 1770000000,
  "capabilities": ["servers", "clients", "traffic", "settings", "diagnostics", "backup"],
  "controller": {
    "enabled": true,
    "mode": "pull",
    "token_auth": true,
    "heartbeat": false,
    "rpc": false,
    "scopes": ["instance", "servers", "clients", "traffic", "diagnostics"]
  }
}
```

`instance_id` is generated once, onto the config volume, and then kept: it
survives a restart, a host rename, a new address and — because a backup carries
it — a restore. It is also in `GET /api/system/status` and on the About page.
`api_version` is the revision of this document; a controller refuses one it does
not speak. `timestamp` is when the document was composed, which is how a
receiver tells a live beat from a stale one. `capabilities` names the areas of
the REST API this build serves; `controller.scopes` names the ones the token
actually reaches, and the two are not the same list on purpose. `controller.mode`
is `pull`, `push` or `both` — a receiver reads it before it tries to call back,
`token_auth` says whether that call would be accepted, and `rpc` says whether
the reply to a beat is executed.

#### Health check (no credentials)

`GET /status` — the container uptime; used by the image's `HEALTHCHECK`.

### Central control panel

The panel is meant to be one of several: a small fleet whose operator wants one
place to see which installations are alive and to add a server without opening
each one. There are two ways to be managed, and each has a switch of its own,
because they are separate deployments. A session cannot flip either — they are
compose settings.

| Mode | Switch | Also needs | Who connects | A published port |
|------|--------|-----------|--------------|------------------|
| Pull | `WEB_UI_CONTROLLER=true` | the token, or the admin password | the panel calls in | one per installation, reachable by the panel |
| Push | `WEB_UI_CONTROLLER_PUSH=true` | `WEB_UI_CONTROLLER_URL` and `WEB_UI_CONTROLLER_TOKEN` | the installation calls out and registers | none for the panel |

Both switches on is both: the panel may call in, and the beats also arrive.

"The panel needs no port" is a statement about the panel, not about the box: an
installation still listens on its own `WEB_UI_PORT` for its operator, and
publishing that is a decision about who may reach the panel's own UI. A batch
can leave it unpublished entirely and be run from the central panel.

Pull is one way to be managed: the token opens the tunnel routes, so a panel
that has the address and the token can read the installation, start a server,
add a client or reset a counter over the same API a browser uses. It needs to
reach each installation, which for a batch behind NAT means forwarding a port on
every box.

Push is the other, and it is no longer read-only. The installation calls the
panel at the address it was given, registers itself with the token the panel
issued — the panel keeps it under its `instance_id` from the first beat on — and
then holds the request open. The reply carries work: scoped requests the
installation runs against its own API and reports on the next beat. So a panel
can change a server or add a client on a box behind NAT, with no port published
on that box at all. What it gives up is immediacy at the edges: a command costs
a round trip, not a breath, and the long poll is what keeps that down to
seconds.

The requests are ordinary API calls — `POST /api/servers/s1/stop`,
`PUT …/clients/{id}` — executed through the same guard, the same scope table and
the same audit log a token call goes through. The command vocabulary is the REST
API, so a route the token may not touch is a route a command may not touch
either.

The reports are a third setting, separate from both switches:
`WEB_UI_CONTROLLER_HEARTBEAT_SECONDS` says how often a beat goes out, and `0`
stops the repetition. It does not stop the introduction: a push-mode
installation posts one beat at startup whatever the interval says, so the panel
learns it exists, and with `0` that is the only thing the panel ever hears from
it. The startup log says which of the two it is.

| Variable | Meaning |
|----------|---------|
| `WEB_UI_CONTROLLER` | The pull switch. Publishes `GET /api/instance` and makes the token a credential for the routes in [the scope table](#the-token), so a panel can read and change this installation. Off by default: with it off this installation publishes nothing and accepts no token. |
| `WEB_UI_CONTROLLER_PUSH` | The push switch. Sends this installation to `WEB_UI_CONTROLLER_URL` to register, report, and run the scoped requests the reply carries; publishes nothing, so it needs no reachable address of its own. Off by default. |
| `WEB_UI_CONTROLLER_TOKEN` | What this installation starts life with, at least 32 characters. Pull mode accepts it on the scoped routes instead of the admin password. Push mode treats it as a **join key**: the panel exchanges it for a credential on the first beat, that credential is stored on the config volume, and it is what every later beat carries. |
| `WEB_UI_CONTROLLER_URL` | The panel's registration endpoint, an `https://` URL (plain `http://` is accepted only for a loopback address), as a complete URL. Required by push mode. |
| `WEB_UI_CONTROLLER_HEARTBEAT_SECONDS` | How often a beat goes out after the one that registers. A minute by default, `0` stops the repetition while leaving the registration in place, ten seconds at the least and a day at most. Independent of both switches. |

A configuration that cannot work stops the container at startup instead of being
quietly ignored: push on with no URL or no token, a URL with no push switch, a
token that neither direction uses, a token shorter than 32 characters, a URL
that is not `http(s)`.

Push, on each installation of a batch — the switch, the panel's address, the
token it issued, and how often to report. No port published:

```yaml
    environment:
      WEB_UI_CONTROLLER_PUSH: "true"
      WEB_UI_CONTROLLER_URL: "https://panel.example.com/instances/register"
      WEB_UI_CONTROLLER_TOKEN: "the-token-the-panel-issued"
      WEB_UI_CONTROLLER_HEARTBEAT_SECONDS: "60"
```

Pull, on one installation the panel is allowed to call:

```yaml
    environment:
      WEB_UI_CONTROLLER: "true"
      WEB_UI_CONTROLLER_TOKEN: "paste-32-random-characters-here"
```

To check pull mode, two calls — the token is a credential of its own, so the
admin password is not needed:

```bash
curl -fsS -H "Authorization: Bearer $TOKEN" http://vpn1.example.com:54845/api/instance
curl -fsS -H "Authorization: Bearer $TOKEN" http://vpn1.example.com:54845/api/servers
```

The first answers the document, the second the server list. Asking for
`/api/settings` with the same token is a `403` — that is the scope working, not
a broken token.

To check push mode, read the container's own log — the startup summary names the
mode, the address and the interval, and a receiver that refuses is quoted there:

```bash
docker logs vpn1 2>&1 | grep -i 'push mode\|heartbeat'
```

`Push mode: this installation registers with https://… and reports every 1m0s
(WEB_UI_CONTROLLER_PUSH)` and `The reply may carry commands: …` at startup, then
one line per failed beat. A `403` or `401` in that line is the panel's answer,
and the fault is at that end, not here. With the interval at `0` the first line
ends `then stays quiet`: the registration goes out and nothing follows.

#### The token

`Authorization: Bearer <token>` on any call, in pull mode. It is a second
credential, not a second account: it reaches the same manager through the same
handlers, the audit log names it `controller` so a change it made is told apart
from the operator's, and it reaches exactly the routes with a controller scope
in `internal/httpapi/routes.go` — nothing else.

In push mode nothing sent is ever accepted back: the credential goes out with
each beat and no route takes it, so a `curl` of this installation with it
answers `401` even with the panel's address in hand. That is deliberate, and it
is what makes "no port to publish" a property rather than a hope — a stolen
credential is one that can impersonate this installation to the panel, not one
that can open its tunnels. What push mode does accept is work, and only on a
request it made itself — see [The reply](#the-reply-commands).

| Scope | Calls it opens |
|-------|----------------|
| `instance` | `GET /api/instance` |
| `servers` | list, create, import, update and delete a server; start and stop it; its info; its `.conf` and its download |
| `clients` | list all clients or one server's; add, update and delete one; its allowed IPs, I-settings and expiry; its `.conf`, QR/JSON pair and `vpn://` link; suspend, activate, reset traffic |
| `traffic` | `GET /api/traffic` |
| `diagnostics` | `GET /api/system/status` and `GET /api/system/diagnostics` |

Outside every scope, deliberately: `/api/settings` (the webhook and the panel's
own settings), `/api/backup` and `/api/backup/restore` (the archive of every
key), `/api/system/audit-log` (who reached the panel), `/api/version`,
`/api/system/refresh-ip` and `/api/default-i-settings`. A route added in a later
release also starts out of scope: the table is an allow list, so nobody opens a
new endpoint to the token by forgetting about it.

A correct token on a route outside its scope answers `403` naming the call; a
wrong token answers `401` like any failed credential, and it does **not** feed
the login limiter — a typo in a controller's configuration must not be able to
lock an operator out of the address it shares with the panel.

The credential is one string per installation, with no expiry and no
per-controller identity, and that is the right size for a team that can count
its panels — it is also why the scope list above exists instead of roles. In
pull mode rotating it is changing the variable and restarting. In push mode
there are two strings and two verbs: the join key is spent after one enrolment,
and the credential the panel issued is revoked by deleting the installation,
which the installation cannot undo on its own.

#### Enrolment

A batch cannot be enrolled by hand, and a join key that never dies is a password
shared by the whole fleet. So the value in `WEB_UI_CONTROLLER_TOKEN` is a join
key: the panel exchanges it for a credential, once, and that credential is what
this installation sends from then on.

1. The first beat carries the join key.
2. A panel that accepts it answers `200` with `{"token": "awgn_…"}`. That value
   goes into `controller_state.json` on the config volume, together with the
   hash of the join key that earned it — the hash, not the key.
3. Every later beat carries the credential. A restart reads it from the volume
   and never sends the join key again.

The rule is deliberately narrow: **the stored credential wins while
`WEB_UI_CONTROLLER_TOKEN` is unchanged.** Three consequences worth knowing
before a batch goes out:

- A spent join key can stay in the compose file. It no longer opens anything at
  the panel, so leaving it there is not a risk and keeps the file readable.
- **Changing the value is how an installation enrols again.** Put a new join key
  in the compose file and the next beat carries it; if the panel answers with a
  credential, that replaces the stored one. There is no separate switch, and no
  flag that can be left on by accident.
- **It never falls back to the join key on its own.** A `401` is a credential
  the panel does not accept, and an installation that quietly went back to the
  join key would undo a revocation within a minute. So it keeps trying with
  what it has, and says so once every five minutes: the line names the fix,
  because an installation that keeps being refused otherwise looks exactly like
  a panel that is down. That is what makes deleting a row at the panel a
  revocation.

`controller_state.json` therefore holds a credential, and it sits on the same
volume as the admin hash and the servers' private keys. It is the same trust
boundary, and it is why the file is `0600` and why the log never prints the
value — see SECURITY.md.

#### The heartbeat

With the push switch on and a panel address, a beat goes out immediately at
startup — that one is the registration: a panel that keys installations by
`instance_id` has enrolled the installation from the moment it answers `2xx`.
After that the request is held open for up to `wait_seconds`, so the panel can
answer as soon as it has work instead of waiting for the next beat.
`Content-Type: application/json`, `Authorization: Bearer <token>`, and the body
is the instance document, the inventory the answer never carries, and the
results of the last round:

```json
{
  "instance_id": "0b9d2e5c-6a41-4c0e-9c55-2f0f0c7d5e11",
  "api_version": 4,
  "version": "2026.12.09",
  "total_servers": 1,
  "total_clients": 2,
  "active_servers": 1,
  "timestamp": 1770000000,
  "wait_seconds": 25,
  "controller": {"enabled": false, "mode": "push", "token_auth": false, "heartbeat": true, "rpc": true, "scopes": [ … ]},
  "results": [
    {"id": "c-1", "status": 200, "body": "eyJvayI6dHJ1ZX0="}
  ],
  "inventory": {
    "servers": [
      {
        "id": "s1", "name": "vpn1", "protocol": "amneziawg", "status": "running",
        "public_ip": "203.0.113.7", "endpoint": "203.0.113.7:54844", "port": 54844,
        "subnet": "10.9.0.0/24", "clients_count": 2,
        "clients": [
          {"id": "c1", "name": "alice", "status": "active", "client_ip": "10.9.0.2",
           "allowed_ips": "0.0.0.0/0", "created_at": 1769990000,
           "traffic_used": 1048576, "traffic_limit": 0}
        ]
      }
    ]
  }
}
```

The inventory is what makes push mode useful: a panel that is only ever called
by beats cannot ask for the list, so the list travels. It carries no private key,
no preshared key and no config — `InventoryClient` and `InventoryServer` have
nowhere to put one — which means a receiver never becomes a second copy of the
credentials. It also grows with the fleet: a server with hundreds of clients is
hundreds of lines a minute, and the interval is the only dial — raise it on the
installations that hold the most.

`api_version` is `4` since enrolment was added. Revision 1 to 3 fields are
unchanged, so a receiver that reads their fields can accept a 4; a controller
that refuses numbers it does not know has to learn this one first, which is the
point of the field. `controller.rpc` says whether the reply is read: an older
build answers `false` and is only ever read from.

Any 2xx is a delivered beat, and `204` with no body is a panel with nothing to
say. Anything else — a refusal, a timeout, a receiver that is not there — is a
line in the container log, and the next beat is the retry; the results it was
carrying stay queued, so the panel still learns what happened once it is back.
`timestamp` is what a receiver uses to tell a live beat from a stale one; the
rule and the rest of the receiving half are in [Connecting a
controller](#connecting-a-controller).

#### The reply: commands

A panel that holds the beat can answer with work, or with a credential, instead
of a `204`:

```json
{
  "token": "awgn_9d2c7e4f1a8b5c3d6e0f2a4b7c9d1e3f5a7b9c1d",
  "commands": [
    {"id": "c-1", "method": "POST", "path": "/api/servers/s1/stop", "expires": 1770000300}
  ],
  "retry_after_seconds": 10
}
```

`token` is for enrolment only: it is the credential this installation keeps, and
answering an established installation with a new one on every beat would rotate
it silently. Send it on the beat that presented a join key, and not again.

Each command is one request for the installation to make against itself: the
method, the path, a base64 body when the call takes one, and when it stops being
worth doing. There is no command vocabulary to learn and none to keep in step
with the API — a route the token may reach is a route a command may reach, and
settings, the audit log and backup are refused exactly as they are for a token.

The contract, in order:

- An `id` is executed **once**. A repeated delivery is the panel asking whether
  the first one arrived, so the answer given the first time is queued again
  rather than the command run again. The ids of recent commands are kept in
  `controller_state.json` on the config volume, so a restart does not repeat one
  either.
- `expires` is epoch seconds. A command past it is not run: an installation that
  was offline for an hour must not execute yesterday's "stop" when it comes back.
  The result says `expired` instead of a status.
- Results go back with the next beat, base64, with the status the handler gave
  and up to 256 KB of body — a `.conf` and a QR fit, and a `truncated` flag says
  when something did not. A result that could not be delivered stays queued and
  goes out with the beat after that.
- `retry_after_seconds` asks for a faster or slower loop. The installation
  clamps it (between five seconds and an hour) and otherwise re-polls at once,
  because the request it just made was held open.
- Anything but a `2xx` is a failure of the beat itself: nothing runs, and the
  results the beat carried come back next time.

The cost is latency and nothing else: a command is executed after at most one
round trip through the panel, and a write reaches a box behind NAT without that
box publishing a port. What a command cannot do is stream — a large download is
a body in a JSON document, which is why the panel asks for a `.conf` rather than
a whole archive.

#### Connecting a controller

The other half is yours to write: this panel publishes, answers and posts, and
never asks a controller what to do. Which side of the connection you build
follows from the switch you set:

- **Push** — `WEB_UI_CONTROLLER_PUSH=true` with the panel's address and the token
  it issued, on every installation of a batch. The panel is the receiver: it
  sees a registration and the inventory in each beat, and it hands work back in
  the reply, so it needs neither polling nor a reachable installation. One
  address in the whole fleet, no forwarded port.
- **Pull** — `WEB_UI_CONTROLLER=true` with a token on each installation, and the
  panel polls `GET /api/instance` and `GET /api/servers` on its own schedule.
- **Both** — the beats also arrive, and the panel may call in as well. Nothing
  needs it; the two are for different deployments, and a panel that speaks push
  does not need a port anywhere.

A panel receiving beats, in order:

1. Compare `Authorization` with `Bearer <value>`: hash it and look it up. A
   value that matches no credential and no join key is `401`, and the answer
   says nothing about which of the two it nearly matched. A receiver that skips
   this trusts its network, which is the operator's choice to make.
2. If it is a join key — open, unexpired, with a use left — this beat is an
   enrolment: mint a credential, answer `{"token": …}`, record it against the
   `instance_id` in the beat, and count the use. Count uses per distinct
   `instance_id`, not per request, or a box that reboots burns its own key.
3. If it is a credential you issued, it is a beat from an installation you have
   already enrolled — never answer those with another token.
4. Read the beat: the document, the inventory, and the `results` of the last
   round — those are the answers to the commands you handed out. Answer `2xx`.
5. If there is work, put it in the reply as `commands` instead of an empty
   `204`. The installation is waiting: the request is held for `wait_seconds`,
   so a command queued while it waits goes out at once.
6. Upsert by `instance_id`: an unknown one is a new registration, a known one is
   the same installation reporting again. The counts and `inventory` replace
   what was stored, so a beat is the whole truth and not a delta.
7. Store the arrival time with the row, and treat a beat older than two or three
   intervals — or no beat for that long — as an installation that is down.
8. Ignore JSON fields it does not know, and record an `api_version` it does not
   speak rather than acting on it. Both are what make a panel upgrade safe on
   the controller's side.
9. A command id is yours to choose and yours to keep: until a result comes back
   you may send it again, and the installation will not run it twice. Give it an
   `expires` an installation that was offline cannot ignore.

A receiver that prints what arrives is enough to see the beat and check the
credential, and it is the first thing to run when a new installation is wired
up. It accepts a credential and does not enrol: a node pointed at it with a join
key keeps sending that key, which works for looking and not for a batch —
enrolment is the two lines of step 2.

```python
#!/usr/bin/env python3
# One installation's controller: verify the token, print the beats, and hand
# back a command when there is one waiting. Long-polls, so a queued command
# goes out in seconds rather than at the next interval.
import hmac, http.server, json, os, queue

TOKEN = os.environ["CONTROLLER_TOKEN"]
WORK = queue.Queue()
WORK.put({"id": "c-1", "method": "GET", "path": "/api/servers"})

class Panel(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        if not hmac.compare_digest(self.headers.get("Authorization", ""), "Bearer " + TOKEN):
            self.send_error(401); return
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        servers = body.get("inventory", {}).get("servers", [])
        print(body["instance_id"], body["api_version"], [s["name"] for s in servers], flush=True)
        for result in body.get("results", []):
            print("  <- ", result["id"], result.get("status"), result.get("error", ""), flush=True)
        try:
            commands = [WORK.get(timeout=20)]
        except queue.Empty:
            commands = []
        payload = json.dumps({"commands": commands}).encode() if commands else b""
        self.send_response(200 if commands else 204)
        if commands:
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

http.server.HTTPServer(("0.0.0.0", 8099), Panel).serve_forever()
```

The loop around the existing API, for the modes that can call in, and where that
API stops being a batch API:

- Read first: the beat's `api_version`, `controller.mode`, `controller.rpc` and
  `controller.scopes`, then the inventory, or `/api/servers`, `/api/clients` and
  `/api/traffic` where the installation can be called. An `api_version` the
  controller does not know is a reason to stop, not to guess. A `mode` of
  `push` is a reason to send a command rather than make the request.
- Calls that set a state are safe to retry: `start`, `stop`, `suspend`,
  `activate`, `reset-traffic`, `PUT …/clients/{id}`. Repeating one leaves the
  same state behind.
- Calls that create or delete are not: there is no idempotency key and no
  `ETag`, so a retried `POST /api/servers` or `POST …/clients` makes a second
  one. List, compare, then act — and drop a call that timed out instead of
  repeating it blind.
- `401` means the token is wrong, or that the installation is in push mode and
  accepts no token at all: stop, do not retry, look at the mode. `403` means the
  route is outside the token's scope: fix the call. Both land in the instance's
  audit log as the user `controller`, so the operator can see what was attempted.
- One controller per installation. There is no transaction across calls and no
  optimistic locking; two controllers editing one instance means last write
  wins, so keep one request in flight per installation.
- A volume cloned from a backup carries its `instance_id` with it, so two
  installations can report the same one. Treat the second as a conflict to
  resolve by hand, not as the same machine.

Every write is an ordinary API call: made by the panel when it can reach the
installation, or executed by the installation when it cannot. Both are decided
by the same scope table, run through the same handlers and recorded in the same
audit log, which is why that table is the whole of the controller contract —
and why a route added tomorrow is not something a panel can reach by accident.
The installation never asks the panel a question and never accepts a command
over the network: the work arrives on a request it made itself.

### Panel settings and diagnostics

#### Read and change the panel settings

`GET /api/settings` — the webhook, masked: the URL keeps its scheme and host
and everything after them becomes `…`, because that tail is the credential the
receiver is posted with. `has_secret` says whether a signing secret is stored.

```yaml
PUT /api/settings
Content-Type: application/json
{
  "webhook": {
    "enabled": true,
    "url": "https://ntfy.sh/my-vpn-topic",
    "secret": "optional HMAC key",
    "events": ["client.expired", "client.quota_reached"]
  }
}
```

Every field is optional and an omitted one is left alone: `"url": ""` removes
the address, a `secret` key that is absent keeps the stored one and `""` removes
it, and an `events` list that is absent keeps the set. An enabled webhook needs
an address and an address must be `http://` or `https://`; a kind that the
panel does not publish is refused. An empty `events` list means every kind.
The destination must be a public address: loopback, private, link-local
(including cloud metadata), CGNAT/tailnet, multicast and documentation ranges
are refused at connect time, and redirects are not followed. This keeps a
`settings.update` account from using the webhook as an SSRF probe of the
panel's internal network.

#### Send a test notification

`POST /api/settings/webhook/test` — the same body, and `url`/`secret` here are
what the dialog has on screen rather than what is stored, so a webhook can be
tried before it is saved. The answer is the delivery: status, how long it took,
and the error when there was one. Transport failures are reported as a short
category, never as a raw URL, so the receiver token cannot leak through the
delivery log.

#### Diagnostics

`GET /api/system/diagnostics` — the health checks, one line per server, the
host's readings, the recent events and the recent webhook deliveries in one
answer. It is cached for ten seconds: each answer runs the firewall script once
per server. See [Diagnostics](#diagnostics) for what each check means.

#### The security log

`GET /api/system/audit-log` — `audit.log` as `text/plain`, the last 5 MB of it,
or `404` when the audit log is off.

#### Backup and restore

`POST /api/backup` with `{"passphrase": "…"}` answers with the encrypted archive
as `application/octet-stream`. `POST /api/backup/restore` takes `multipart/form-data`
with a `passphrase` field and a `file` part, and answers `{"restored": true,
"servers": n, "clients": n}`. Both are POSTs because both carry the passphrase,
and the restore refuses with `409` while any interface is up. See
[Backup and restore](#backup-and-restore) for the archive itself.

### MCP endpoint (`/mcp`)

`POST /mcp` speaks the Model Context Protocol over Streamable HTTP (JSON-RPC
2.0). It is a transport over the REST API, not a second API: every tool is
attached to a route in `internal/httpapi/routes.go`, and `tools/call` maps its
arguments to that route's method, path, query string and JSON body, then
dispatches the request through the same Fiber app as the signed-in account.
The route's own guard, authorization, server scope, validation, key redaction
and audit lines apply unchanged. A route changed or added in the table
changes the tool with it; no handler logic is duplicated on `/mcp`.

`POST /mcp` serves the tool registry:

*   `tools/list` returns the tools with their JSON Schemas. The set covers
    servers, clients, traffic, diagnostics, settings, users and system/build
    information. `initialize`, `notifications/initialized`, `ping` and
    `tools/call` are supported; JSON-RPC batches are accepted. The endpoint is
    stateless: no `Mcp-Session-Id` is issued and no SSE stream is offered
    (`GET` and `DELETE` answer `405`). Protocol revisions served are
    `2025-11-25`, `2025-06-18`, `2025-03-26` and `2024-11-05`.
*   `tools/call` returns the REST response body as text content. A JSON object
    answer is also placed in `structuredContent`; a non-2xx REST answer becomes
    `isError: true` with the REST error body as text. An unknown tool, a
    missing schema-required argument or an unexpected argument is JSON-RPC
    `-32602`; a REST permission or scope refusal stays the route's `403` JSON.
*   Authentication is the REST API's: an `Authorization: Basic` header (exempt
    from CSRF) or a session cookie plus the `awg_csrf` cookie echoed in
    `X-CSRF-Token`. The
    controller Bearer token and the push-mode link cannot reach `/mcp`; its
    in-process account link is signed with a secret generated at startup and
    never leaves the process. With `WEB_UI_TOTP_SECRET` set, a Basic MCP client
    must send a fresh `X-TOTP-Code` on every request because each code is
    single-use; use a session cookie plus the CSRF header for a long-running
    agent, or leave TOTP unset for a static-header client.
*   Backup/restore, the security log download, the server/client file
    downloads, the own-password change and the instance document remain REST
    only.

```bash
curl -s -u admin:password -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}' \
  http://localhost:54845/mcp

curl -s -u admin:password -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_servers","arguments":{}}}' \
  http://localhost:54845/mcp
```

## Profiling

The server can serve `net/http/pprof` profiles, but only when started with
`WEB_UI_PPROF=1`: collecting a CPU profile costs the running server real time,
and the endpoints themselves hand out goroutine stacks and the process command
line. The routes are registered **after** the login guard and the account
authorization middleware, so `/debug/pprof` also requires an account with
`users.manage` (a super administrator).

```bash
# docker compose: add the variable to .env (or to the service's environment)
echo 'WEB_UI_PPROF=1' >> .env && docker compose up -d
```

After that the profile is taken with Makefile targets — they download it into
`profiles/` (a directory in `.gitignore`) and open it in `go tool pprof`:

```bash
make profile-mem                      # current heap (inuse_space), with a GC before the snapshot
make profile-alloc                    # everything allocated since start (alloc_space)
make profile-cpu                      # 30 seconds of CPU; load the server while it collects
make profile-cpu PPROF_SECONDS=60     # a different duration
make profile-clean                    # remove the downloaded profiles
```

Every snapshot lands under its own timestamp (`heap-20260903-141500.pprof`), so
the last two are a "before/after" pair. Compare them:

```bash
make profile-diff                     # the last two heap profiles
make profile-diff PPROF_KIND=cpu      # the last two CPU profiles
make profile-diff PPROF_KIND=alloc    # the last two alloc profiles
```

`profile-diff` subtracts the older snapshot from the newer one
(`go tool pprof -base`) and shows only what changed: growth between two heap
snapshots after GC is a sign of a leak, and a drop after a fix confirms it
worked. The comparison works across different binaries too: samples are matched
by function name, not by address.

The settings are overridden with make variables:

| Variable | Default | Description |
|----------|---------|-------------|
| `PPROF_HOST` | `localhost` | Host of the running instance |
| `PPROF_PORT` | `54845` | Port (that instance's `WEB_UI_PORT`) |
| `PPROF_USER` | `admin` | Login name, sent as `curl -u` |
| `PPROF_PASSWORD` | *unset* | The password **in plain text**, not the hash from `WEB_UI_PASSWORD`. It has no default: the targets refuse to run without it, because on a first start the panel has no password until one is chosen on `/setup` |
| `PPROF_SECONDS` | `30` | How long the CPU profile is collected |
| `PPROF_DIR` | `profiles` | Where the downloaded profiles go |
| `PPROF_KIND` | `heap` | What `profile-diff` compares: `heap`, `cpu` or `alloc` |
| `PPROF_FLAGS` | `-http=:8081` | `go tool pprof` flags: the default opens the web UI (needs graphviz); `-top -nodecount=20` just prints the hot spots, and an empty value gives the interactive prompt |

```bash
make profile-mem PPROF_PASSWORD=secret PPROF_FLAGS=-http=:8081
```

The other profiles (`goroutine`, `allocs`, `block`, `mutex`, `trace`) are
available by hand at the same addresses; the index is `GET /debug/pprof/`. Note
that `block` and `mutex` are always empty without
`runtime.SetBlockProfileRate` / `SetMutexProfileFraction`.

## Deploying in Docker

CI builds and publishes the image to GitHub Container Registry on every push to
`main` (see `.github/workflows/docker.yml`). Each build publishes a dated tag
(`2026.11.11`, the day the build was made) and `latest`, which always points at
the newest commit on main; a second push on the same day moves that day's tag,
because the registry holds one image per tag. The package keeps only that newest
build — an older version and its signature are deleted — so there is nothing to
pin: to stay on a version, save the image locally (`docker save`) before the next
build, and to go back, rebuild the commit `/api/version` names. A `v*.*.*` git
tag starts no build, so no version-named image appears. The image is
`ghcr.io/<owner>/<repository>`, built with the workflow's built-in
`GITHUB_TOKEN` — no secret has to be configured. Every build is also signed and
accompanied by an SBOM: see
[Verifying a published image](#verifying-a-published-image).

Every action in every workflow is pinned by full commit SHA (with the release
in a trailing comment), and `.github/dependabot.yml` keeps those pins, the three
Go modules and the Dockerfile's base images moving with weekly pull requests.
The browser workflow caches its test image in the Actions cache
(`E2E_BUILD_FLAGS`), prints the Chrome and playwright-go versions it runs with,
and retries the suite once before failing the run — a flaky browser is worth one
second attempt, not a red pull request.

Every workflow also keeps its own run list short: a `prune-runs-before` job at
the top of `jobs:` and a `prune-runs-after` job after the main jobs (`if:
always()`) call `scripts/prune-runs.sh 3`, which deletes every run of that
workflow older than the newest three, together with its logs and artifacts. Both
use the automatic `github.token` with `actions: write` — no repository secret or
cache key is involved. A pull request from a fork receives a read-only token, so
the script only warns there and the job still passes; the checks are not
affected either way.

The package is public, so `docker pull ghcr.io/noelbennettz/amneziawg-ui:latest`
needs no login. To run your own build instead, `make run` or
`docker compose build` produce the image locally.

The CI job prints the pulled image's compressed size on every build, with a
warning above 20 MB; the image is 14 MB per platform. No nginx, no supervisor,
and no language runtime beyond what `awg-quick` itself needs (bash, `ip`,
`iptables`, `resolvconf`). The bulk of it is the API binary, 17.8 MB with the
panel, the six dictionaries and the QR encoder embedded in it; the AmneziaWG
engine built from source is 3.4 MB, and the two command-line tools are 125 KB
together.

The upstream AmneziaWG versions are pinned in the `Dockerfile`
(`AWG_GO_VERSION` and `AWG_TOOLS_VERSION`), so a rebuild cannot silently pick up
an incompatible or broken commit from `master`. Both versions must belong to the
same AmneziaWG generation. To build with
different tags:

```bash
docker build --build-arg AWG_GO_VERSION=vX.Y.Z --build-arg AWG_TOOLS_VERSION=vX.Y.Z -t awgui .
```

### After `up`: what to expect

- `docker compose ps` shows the container as `Up … (healthy)`; the image carries
  a `HEALTHCHECK` that runs `api healthcheck` every 30 s, which asks
  `127.0.0.1:$WEB_UI_PORT/status` over the scheme the panel is served with.
- `docker compose logs -f app` prints `AmneziaWG Web UI (Go/Fiber) starting...`,
  then — on the first start — the banner carrying the one-time setup link
  (`/setup?token=…`), the
  `=== Environment Configuration ===` block, any `Auto-starting server:` lines,
  `Serving the frontend from …` and `Listening on :54845` — with TLS on, one
  more line naming the certificate or the ACME domain. The token is in that
  banner and nowhere else; it works once and expires an hour after it is
  printed, so a restart of the container issues a new one:
  `docker compose logs app | grep -A5 'first start'`.
- `curl -s http://127.0.0.1:54845/status` answers `Container Uptime: 0d 0h 0m 3s`
  and needs no credentials. `curl -u admin:<password> http://127.0.0.1:54845/api/servers`
  answers a JSON list that is empty on a fresh volume.
- `http://<server>:54845/` serves the login page; after signing in with the
  credentials the container was started with, the server list is empty and the
  empty card states the three steps to a first server, with **Create your first
  server** opening the create dialog.
- **Create server**, then **Add client** on its page (or its row menu), produces a
  `.conf`, a QR code and a `vpn://` link. A client that imports one shows the server as reachable
  within a few seconds, and the panel's server row gains a handshake time and
  traffic in the same interval (the page polls every 5 seconds).

If the container restarts instead of staying up, `docker compose logs app` is
the first place to look: a port already in use and a missing `/dev/net/tun` are
the two failures that happen before anything is logged by the panel itself.

### Environment variables

| Variable | Default | Description |
|----------|---------|-------------|
| `WEB_UI_PORT` | `54845` | Port the application listens on for the web UI. The same default is set in the image's `ENV`, in the binary and in `docker-compose.yml` (where it is also published on the host) |
| `WEB_UI_BIND` | *every address* | Address the panel binds **inside the container**. Unset means `[::]` with `v6only` off, one listener for both stacks. With published ports this has to stay unset — Docker forwards to the container's address, not to its loopback — and the restriction belongs on the host side of the mapping (`"127.0.0.1:54845:54845/tcp"`). It exists for `network_mode: host`, where there is no mapping |
| `WEB_UI_USER` | *unset* | Login name of the built-in first administrator, used by the login page and `curl -u`. Additional accounts have their own names in `users.json`. Unset means nobody named the panel: the first-run page asks for a name and stores it in `/etc/amnezia/admin.user` (mode `0600`) next to the password hash. Set, it wins over the stored name, and the first-run page does not ask. Until a name is chosen — or when `reset-password` closed that page — the name in force is `admin`. A name is 1–64 characters, without spaces or a colon |
| `WEB_UI_PASSWORD` | *unset* | Password of the built-in first administrator, as a hash and never as the password itself: an argon2id PHC string (`$argon2id$v=19$m=…`, what `api hash-password` prints). Unset — the default — means the panel has no password on its first start: it prints a one-time link to `/setup` (works once, an hour, a restart prints a new one), serves nothing else until a password is chosen there, and keeps only that password's hash in `/etc/amnezia/admin.hash`. Set it to override the stored hash, and a pending first run is dropped. `changeme` is refused at startup, and so is the old base64(SHA-256) format |
| `WEB_UI_SECURE_COOKIE` | *auto* | `true` marks every cookie `Secure`, `false` never does, unset follows the request and `X-Forwarded-Proto`. Behind a TLS proxy the container sees plain HTTP, so `true` (or a proxy that sends the header) is what makes the flag appear at all. With `WEB_UI_TLS_MODE` set the request is TLS, so leaving this unset is right |
| `WEB_UI_TLS_MODE` | `off` | How the panel is served. `off` is plain HTTP (a TLS proxy in front, or a firewall); `cert` serves `WEB_UI_TLS_CERT`/`WEB_UI_TLS_KEY` from disk, reloading them when either file changes; `acme` obtains and renews a Let's Encrypt certificate for `WEB_UI_TLS_DOMAIN` over TLS-ALPN-01 on the panel's own port. `custom` is accepted as another spelling of `cert`, `letsencrypt` of `acme`. A mode that cannot work — a missing file, a certificate that does not parse, no domain — stops the container at startup |
| `WEB_UI_TLS_CERT` / `WEB_UI_TLS_KEY` | *unset* | The PEM certificate (chain) and its private key; required by `WEB_UI_TLS_MODE=cert`. A renewal that replaces the files takes effect on the next handshake, and a half-written one leaves the certificate already loaded in place — a broken renewal does not take the panel down |
| `WEB_UI_TLS_DOMAIN` | *unset* | The name the ACME certificate is issued for; required by `WEB_UI_TLS_MODE=acme`. It must resolve to this host and reach the panel's own port: the challenge is TLS-ALPN-01, so port 80 is not involved. The certificate is only ever obtained for this name |
| `WEB_UI_TLS_CACHE` | `/etc/amnezia/acme` | Where an ACME deployment keeps the certificate and its account key, on the config volume: a cache on a scratch layer requests a new certificate on every restart, which is how a deployment reaches Let's Encrypt's rate limits. Created at startup (mode `0700`) |
| `WEB_UI_TLS_MIN_VERSION` | `1.2` | The oldest TLS version accepted: `1.2` or `1.3`. Anything else stops the container at startup; 1.0 and 1.1 are not offered at all |
| `WEB_UI_AUDIT_LOG` | `false` | Append logins, logouts and every change made through the API to `/etc/amnezia/audit.log`: time, address, user, route, status. Off by default — it records who reached the panel |
| `WEB_UI_AUDIT_RETENTION_HOURS` | `24` | How long an entry stays in that file: a value below `1` is raised to `1`, one above `720` (30 days) is lowered to `720`, and anything that is not a number falls back to `24`. The file is swept on startup, on an hourly timer and after an event at most once an hour, and rewritten atomically only when something has aged out |
| `WEB_UI_LOGIN_RATE_LIMIT` | `true` | Five failed logins from one address block it for 15 minutes; the second block lasts 30, and each one after that doubles, up to 24 hours. A blocked address gets `429` and `Retry-After` on the login form, on the API and on a basic-auth header alike, and is refused **before** any password hash is computed — guessing cannot spend the server's CPU once it is blocked. On by default; `false` turns it off, which is the right setting only behind a proxy that does not forward the client address — every request then looks like one address, and the limiter would lock the operator out along with the attacker. Any value other than `false`/`0`/`no`/`off` leaves it on |
| `WEB_UI_TOTP_SECRET` | *unset* | Optional second factor: the base32 secret an authenticator app is given (grouping spaces and dashes are accepted). When set, every account (built-in and managed) needs the code: the login form draws an authentication-code field, and a Basic credential has to carry the six digits in `X-TOTP-Code`. A code is accepted in its own 30-second step and one step either side, and **only once**: the panel remembers the last accepted step and refuses anything at or before it, so a script that sends one code twice gets `401` the second time — log in for a session cookie instead. The counter is in memory and a restart forgets it. Adding or replacing the secret ends every existing session, because the session key mixes it with the password hash and the installation's random `session.key`. Generate your own secret; never use the public example/test secret from an old compose file. A secret that is not valid base32, or shorter than 80 bits, stops the container at startup |
| `WEB_UI_TRUST_PROXY` | `false` | Take the client address from `X-Forwarded-For` instead of the connection, only when the header holds a single IP address (a proxy that overwrites it, or an appending proxy with no client-supplied header). A multi-entry header — such as one a client prepended before an appending proxy added its own address — is ignored and the connection address is used, so a guesser cannot pick a new limiter key per attempt. It feeds the limiter and the audit log. Only turn it on when every request arrives through a proxy; a client that can reach the panel directly sets that header itself |
| `WEB_UI_PPROF` | `false` | Enables the profiler at `/debug/pprof` (behind the login, for accounts with `users.manage` — super administrators). Parsed as a boolean (`1`, `true`, `t`); anything else is "off" |
| `WEB_UI_CONTROLLER` | `false` | The pull switch: publishes the instance document at `GET /api/instance` (the stable instance ID, the build, the counts and the capability list) and makes `WEB_UI_CONTROLLER_TOKEN` a credential, so a panel with the address and the token can read and change this installation. Off by default — an installation nobody opted in answers `403` naming this variable and accepts no token. Parsed as a boolean (`1`, `true`, `t`); anything else is "off" |
| `WEB_UI_CONTROLLER_PUSH` | `false` | The push switch: this installation calls `WEB_UI_CONTROLLER_URL`, registers with the panel under its `instance_id` and then reports. Publishes nothing and accepts no token, so a batch deployed this way needs no forwarded port. It needs both the URL and the token, and it does not need this switch for pull mode. Parsed as a boolean |
| `WEB_UI_CONTROLLER_TOKEN` | *unset* | What this installation starts life with, at least 32 characters. With `WEB_UI_CONTROLLER` it is accepted instead of the admin password on the instance, server, client, traffic and diagnostics routes and nothing else; the audit log names it `controller`; a wrong token is refused without touching the login limiter. With `WEB_UI_CONTROLLER_PUSH` it is a join key: the panel answers the first beat with a credential, which is stored in `controller_state.json` on the config volume and sent instead of this value from then on - see [Enrolment](#enrolment). Unset means only the admin credential reaches the API |
| `WEB_UI_CONTROLLER_URL` | *unset* | The panel's registration endpoint, a complete `https://` URL (loopback `http://` is allowed for local development), required by `WEB_UI_CONTROLLER_PUSH`. The installation POSTs the instance document and its inventory there at startup and then every interval, with the token in `Authorization: Bearer`. A beat that fails is a line in the container log; the next beat is the retry. Setting it without the push switch stops the start, and a plain-HTTP URL to a remote host is refused at startup |
| `WEB_UI_CONTROLLER_HEARTBEAT_SECONDS` | `60` | How often a beat goes out after the one that registers, independently of either switch. `0` stops the repetition and keeps the registration; a value below `10` is raised to `10` and one above `86400` (a day) is lowered; anything that is not a number falls back to `60` |
| `AUTO_START_SERVERS` | `true` | Bring servers up automatically: on container start, and for a server created in the panel — the form's "Start this server automatically" switch defaults to it |
| `DEFAULT_MTU` | `1280` | Default MTU for new servers: what the panel's form defaults to, and what an API request that omits `mtu` gets. With obfuscation enabled an MTU above 1428 has no legal padding left under a 1500-byte path |
| `DEFAULT_SUBNET` | `10.0.0.0/24` | Default subnet for new servers: the first one the panel's form offers — a second server moves to the next `/24` of the same block — and what an API request that omits `subnet` gets |
| `DEFAULT_PORT` | `54844` | Default port for new servers: what the panel's form defaults to, and what an API request that omits `port` gets. `docker-compose.yml` publishes exactly this one over UDP |
| `DEFAULT_DNS` | `8.8.8.8,1.1.1.1` | Default DNS servers for clients: what the panel's form defaults to, and what an API request that omits `dns` gets. A new server stores this list but, while its **Use this server as the clients' DNS resolver** switch is on (the default), client configs receive the server's tunnel address instead; the list is what the switch falls back to. IPv4 and IPv6 resolvers are both accepted — a client on an IPv6-only network needs a v6 one |

### Compose parameters

`docker-compose.yml` is the file the panel is normally run with, `.env` (copied
from `.env.example`) overrides the variables in it, and
`docker-compose.example.yml` is the same service with every key and variable
spelled out and the optional ones commented. What each key does:

| Key | Meaning |
| --- | --- |
| `image` | The image to run. `${IMAGE:-ghcr.io/noelbennettz/amneziawg-ui:latest}` lets `make run` and `make deploy` substitute their own build; only the newest build is kept, so `docker save` the image locally if an upgrade has to wait |
| `ports` | `"host address:host port:container port"`. Naming the host address (`127.0.0.1:54845:54845/tcp`) binds that address only — the usual setup behind a local TLS proxy. A UDP range (`54844-54864:54844-54864/udp`) publishes several servers at once: each server keeps a port of its own, a second one walks up to the next free port, and a port the host does not publish answers nothing from outside. The create form says so whenever the port it holds is not `DEFAULT_PORT` |
| `environment` / `env_file` | The variables from the table above. `.env` is optional (`required: false`) because every one of them has a default; when no password is set, the first start prints a one-time `/setup` link in the log |
| `volumes` | `/etc/amnezia` holds `web_config.json` and `audit.log`, plus the servers' `.conf` files under `amneziawg/`, `suspended/` included, `admin.hash`, `admin.user` once a login name is chosen, `session.key` (the random session signing key, not included in backups), and `setup-pending` until the first password is chosen. A named volume or a host directory both work; this is the only state to back up |
| `cap_add: NET_ADMIN` | Needed to write iptables rules, create the interface and manage routes inside the container's network namespace |
| `devices: /dev/net/tun` | The TUN device the userspace engine attaches to. No kernel module, so no `SYS_MODULE` |
| `sysctls` | Forwarding for the tunnel. With `network_mode: host` Docker refuses them; `docker-compose.host.yml` drops them and they belong on the host |
| `logging` | Rotates the request log; client configurations are responses and are never logged |
| `networks` | Only needed for IPv6 egress on a bridge — see [IPv6 and NAT6](#ipv6-and-nat6) |

### docker compose example

The repository already ships three compose files: `docker-compose.yml` (the
base one, running the published `image:` and reading an optional `.env`),
`docker-compose.build.yml` (an overlay adding `build: .`) and
`docker-compose.host.yml` (an overlay switching the service to host networking,
which is what gives the clients IPv4 and IPv6 egress on a host with a public
address of each). `make run` merges the first two to build from source and run;
to bring up the published image, use the base file alone:
`docker compose -f docker-compose.yml up -d`. The base file needs a `.env` only
if you want to change something: `cp .env.example .env` and edit it, or set
`IMAGE`,
`WEB_UI_PORT`, `DEFAULT_PORT` and the credentials in the environment. Without
`.env`, the built-in defaults apply — `54845/tcp` for the web UI and `54844/udp`
for the VPN, the same numbers `docker-compose.yml` substitutes when a variable
is not set. `env_file` is declared with `required: false`, which is why a missing
`.env` is not an error. `docker-compose.example.yml` is the same service, key by
key, with the optional variables commented out in place, and
[Compose parameters](#compose-parameters) explains what each key does.

A standalone `docker-compose.yml` for a VPS with the ready image from GitHub
Container Registry:

```yaml
services:
  app:
    image: ghcr.io/noelbennettz/amneziawg-ui:latest
    restart: unless-stopped
    ports:
      - "54845:54845/tcp"   # web UI
      - "54844:54844/udp"   # VPN (a range works too)
    environment:
      # The login name. Remove this line and the first-run page asks for one
      # instead, and keeps it in admin.user on the config volume.
      - WEB_UI_USER=admin
      # Leave this out and the panel has no password on the first start: it
      # prints a one-time link to /setup in the log (look for "/setup?token="),
      # which works once and expires an hour later. Read it with
      # "docker compose logs app | grep -A5 'first start'". To set your own:
      #   printf '%s' 'your-password' | docker run --rm -i \
      #     ghcr.io/noelbennettz/amneziawg-ui:latest api hash-password
      # The hash is a $argon2id$... string, and compose reads $ as a variable:
      # write every $ of it as $$.
      # - WEB_UI_PASSWORD=$$argon2id$$v=19$$m=19456,t=2,p=1$$<salt>$$<hash>
    volumes:
      - data:/etc/amnezia
    cap_add:
      # iptables, interfaces and routes: the tunnel runs in userspace, so no
      # kernel module is loaded and SYS_MODULE is neither needed nor granted.
      - NET_ADMIN
    devices:
      - /dev/net/tun
    sysctls:
      - net.ipv4.ip_forward=1
      - net.ipv4.conf.all.src_valid_mark=1
      - net.ipv6.conf.all.disable_ipv6=0
      - net.ipv6.conf.all.forwarding=1
      - net.ipv6.conf.default.forwarding=1
    logging:
      options:
        max-size: 10m
        max-file: 3

volumes:
  data:
```

```sh
docker compose up -d
```

Other ports and defaults are set through `environment` with the same variables
from the table above; when changing `WEB_UI_PORT` or `DEFAULT_PORT`, remember
to adjust `ports` as well.

The panel can terminate TLS itself instead, with a certificate of your own
(`WEB_UI_TLS_MODE=cert`) or one from Let's Encrypt (`WEB_UI_TLS_MODE=acme`), and
then no proxy is needed. [The FAQ](#do-i-need-https-and-how-do-i-enable-it)
compares the two routes.

### Verifying a published image

Every image the workflow publishes is signed by [cosign](https://docs.sigstore.dev/cosign/overview/)
with a keyless identity — the signature is made by the workflow run, recorded in
the public transparency log, and tied to the commit it was built from. There is
no long-lived signing key in this repository. The same run attaches an SPDX
software bill of materials: an `amneziawg-ui.spdx.json` artifact on the run, and
an attestation stored with the image itself.

Both are checked against the digest, which is the only name of an image that
cannot move:

```bash
digest=$(docker buildx imagetools inspect ghcr.io/noelbennettz/amneziawg-ui:latest --format '{{json .Manifest.Digest}}' | tr -d '"')

cosign verify \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity https://github.com/noelbennettz/amneziawg-ui/.github/workflows/docker.yml@refs/heads/main \
  "ghcr.io/noelbennettz/amneziawg-ui@${digest}"
```

A `verify` that exits 0 says the image was built and pushed by this repository's
`docker.yml` on `main`; anything else means it was not, and should be treated as
somebody else's image. The SBOM is readable without trust in this file:

```bash
cosign verify-attestation --type spdxjson \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity https://github.com/noelbennettz/amneziawg-ui/.github/workflows/docker.yml@refs/heads/main \
  "ghcr.io/noelbennettz/amneziawg-ui@${digest}" \
  | jq -r '.payload' | base64 -d | jq -r '.predicate.packages[].name' | sort -u
```

That list is the image's Alpine packages (name, version and the licence
expression each declares), the server binary's Go modules by path and version,
`amneziawg-go`, and the image itself — the machine-readable counterpart of
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md), which also says what the
document does *not* cover (`amneziawg-tools`, and the programs the panel runs) and
what covers those. The image is a multi-platform
index; syft follows it to the runner's platform (`linux/amd64`), and the package
set and its licences are the same on `linux/arm64` apart from the architecture
suffix apk adds to a few package names. Pinning a deployment to the
digest instead of `latest` is the other half: a tag can be moved, the digest
cannot.

## Obfuscation parameters

Every server created here uses the full obfuscation parameter set. The
header-protection parameters, the two packet-shaping switches, the engine
defaults and the recommended ranges of the optional timing parameters are in
[AmneziaWG 3.1 — the essentials](#amneziawg-31--the-essentials).
This section describes the base junk-packet, padding and header parameters
shared with the earlier AmneziaWG generations.

### Parameter reference

The "accepted" column is what the engine takes (and what the application
checks); "recommended" is what the AmneziaWG documentation advises. The
recommended values are what the form's field captions carry, the accepted range
is in the placeholder.

Two rows of the table are conditional. The `H1`-`H4` advice belongs to header
protection, which is always on in this application, so it holds
unconditionally. The advice to set all four `S` values equal belongs to
`RandomTrailers` — a checkbox that is on by default — but it is *advice*, not a
rule, and this application deliberately ships the other shape: `S1`-`S4` are
rolled separately, so a new server gets four different numbers unless the
operator clears that switch.

| Parameter | Accepted | Recommended | Description |
| --- | --- | --- | --- |
| `Jc` | 0-65535 | 4-12 | Number of junk packets before the handshake |
| `Jmin` | 1-65535, < `Jmax` | 8 | Minimum junk packet size |
| `Jmax` | 1-65535, > `Jmin`, ≤ MTU | 80 | Maximum junk packet size |
| `S1` | 12-65535, ≤ MTU-148, `S1+56 ≠ S2` | 15-150 | Padding before the handshake initiation message |
| `S2` | 12-65535, ≤ MTU-92 | 15-150, different from `S1` | Padding before the handshake response message |
| `S3` | 12-65535 | 15-150, different from the others | Padding before the cookie reply message |
| `S4` | 12-65535 | 15-150, different from the others | Padding before every transport (data) message |
| `H1`-`H4` | Unique, 1-4294967295 | 1/2/3/4 | The message-type field values for handshake-init/response/cookie/transport |
| `HeaderProtectionKey` | 32 bytes in base64 | generated automatically | The AmneziaWG 3.0 header protection key; must match on server and client |
| `RandomTrailers` | bool | `true` | A random "trailer" on every packet; must match on server and client |
| `DisableCookies` | bool | `true` | Never send a cookie reply; the under-load MAC2 check and handshake rate limiting are skipped |
| `MTU` | 1280-1440 | 1280 | MTU of the tunnel interface |

The `S1`/`S2` bounds depend on the MTU (`S1 ≤ MTU-148`, `S2 ≤ MTU-92`); the
application checks that, along with the `S1+56 ≠ S2` rule and `S3`/`S4` ≥ 12,
before any configuration file is written. The generator keeps every padding draw
inside the recommended 15-150 window and rolls `Jc` in 1-4 (see
[Jc, Jmin, Jmax](#jc-jmin-jmax-junk-packets)).

The types come from the
[AmneziaWG parameter reference](https://docs.amnezia.org/documentation/amnezia-wg/):
`Jc`, `Jmin`, `Jmax` and `S1`-`S4` are `uint16`; `H1`-`H4` are `uint32` ranges
that must not overlap each other (`mergeWithDevice` in `amneziawg-go` rejects an
overlap); the timing parameters and `ContentPaddingAddition` are `uint16`
ranges. The advice on `Jc`, `Jmin`, `Jmax`, `S1` and `S2` comes from the
[amneziawg-linux-kernel-module README](https://github.com/amnezia-vpn/amneziawg-linux-kernel-module).

Two recommendations are specific to the header-protection mode and explain the
"recommended" column:

*   **Four separate paddings — the shape this application ships.** The
    documentation's advice for `RandomTrailers` is the opposite: "When using
    `RandomTrailers`, it is recommended to set the same values for `S1`, `S2`,
    `S3` and `S4`" — the random trailers make the packet sizes float, and equal
    `S` values keep one message type from being taken for another. That shape is
    reachable by hand: type the same number into `S1`-`S4` and the field keeps
    it. The *Generate random parameters* button in the create dialog rolls the
    four separately, which is what this application ships.

    The default here is the other way round for a reason the documentation does
    not mention. With equal `S` values the gap between the minimum sizes of the
    message types stays exactly WireGuard's own (148/92/64/32), and an observer
    who collects the minimums recovers that structure; different `S` values mask
    it, at the price of more padding on the wire and less margin for the
    receiver. Field reports from operators credit the separate values with
    surviving longer, so new servers get them. The generator keeps the padded
    sizes of the handshake messages apart (`S1+56 ≠ S2`, plus `S1+84 ≠ S3` and
    `S2+28 ≠ S3` for the same arithmetic), and validation still accepts either
    shape.
*   **`H1`-`H4` stay at 1/2/3/4.** "When using Header Protection, it is
    recommended to leave `H1`-`H4` at the standard compatibility values… In
    this mode, the custom header mechanism is disabled, and the message type is
    hidden by Header Protection". Header protection encrypts the message-type
    field itself, so there is no reason to substitute it on top. The advice to
    use "unique values from 5-2147483647" belongs to AmneziaWG **without**
    header protection.

The application generates parameters in exactly this shape but does not forbid
departing from it: the validation rejects only what the engine itself would
reject.

### Detailed parameter descriptions

#### Jc, Jmin, Jmax (junk packets)

*   Sent right before every handshake attempt, to break WireGuard's fixed
    two-datagram handshake signature.
*   A lower `Jc` means fewer junk packets (better throughput, weaker
    obfuscation); a higher `Jc` means more junk packets (stronger obfuscation,
    a little more overhead). The 4-12 range is what is usually recommended.
*   The application's generator rolls `Jc` in 1-4 rather than in the
    recommended 4-12: the junk burst is client-only and goes out before the
    handshake, so a generated set keeps it short. An explicit `Jc` and an
    imported one keep exactly the value they carry — the accepted range is
    still 0-65535.

#### S1-S4 (message padding)

*   `S1`/`S2` pad the handshake initiation/response messages; `S3`/`S4` the
    cookie reply and the transport messages.
*   Because AmneziaWG 3.0 header protection takes the cipher's 12-byte nonce
    from the start of that padding, **all four must be ≥ 12** whenever a
    `HeaderProtectionKey` is set (and this application always sets one).
*   With `RandomTrailers` on (the default checkbox, which can be cleared) the
    documentation recommends setting all four **equal**: the packet sizes float
    anyway because of the random trailer, and different `S` values raise the
    risk of taking one message type for another. This application does the
    opposite by default — four different values — because over time the equal
    paddings keep the message-type sizes at WireGuard's own 148/92/64/32, which
    an observer can recover, and operators report that the separated values
    survive longer. Typing one value into all four brings back the
    documentation's shape; either way the engine accepts the set.

#### I1-I5 (signature packets, CPS)

*   Sent before every handshake, in the order `I1`…`I5`, even before the `Jc`
    junk packets. Unset ones are skipped; if none is set, no CPS packets are
    sent at all. In this application an empty `I1` switches the whole set off.
*   The value is not a number but a byte-by-byte description of a packet in the
    **CPS** (Custom Protocol Signature) format: a sequence of tags.

    | Tag | What it adds | Constraint |
    |---|---|---|
    | `<b 0x…>` | static bytes — an imitation of a real protocol | hex, an **even** number of digits; the `0x` prefix is optional |
    | `<t>` | Unix time, 4 bytes, network byte order | no argument |
    | `<r N>` | N cryptographically random bytes | N ≤ 1000 |
    | `<rc N>` | N random letters `[a-zA-Z]` | N ≤ 1000 |
    | `<rd N>` | N random digits `[0-9]` | N ≤ 1000 |

    Example: `<b 0xd100000001><rc 8><t><r 50>`. Text outside the tags is
    ignored by the engine. The parser also accepts `d`, `ds` and `dz`, the
    three tags in `obfBuilders` that copy or measure a source buffer: an
    I-packet is built with no source, so they add nothing, and a value that
    uses them is accepted rather than refused.
*   The application parses the value by the same rules as `newObfChain` in
    `amneziawg-go` — in the form and on the server, before the config is
    written. It is stricter than the engine in two places: a non-empty value
    with no tags at all is accepted upstream and silently sends no packet at
    all, which can only ever be a typo; and the byte count `N` is capped at 1000
    here, while the engine accepts any non-negative count (both refuse a
    negative one).
*   The packet size is limited by the path, not by the tags: "If the final size
    of any packet exceeds system MTU, it would be fractured into fragments,
    which looks suspicious". Keep it at about 1472 bytes or less. The default
    `I1` shipped here is `<r 900>`: 900 random bytes built at send time. Seven
    characters of text, so a client config carrying it stays inside the QR code
    limit.
*   **These belong to the client, not to both sides.** Only the side that
    initiates the handshake sends them, so they are never written into the
    server config — only into client configs and into the `vpn://` link. The
    upstream advice: "no need to specify it on both sides… use it on the client
    side only".
*   They are stored **per client** (`apply_i_settings` + `i_settings`). The
    server-wide default set is served by `GET /api/default-i-settings` and is
    the base when a client is created with `apply_i_settings` on; non-empty
    values entered by hand override it key by key. The client dialog leaves the
    fields empty for exactly that reason and names the default each one falls
    back to in its placeholder, and *Use the server defaults* writes the set in
    for an operator who wants it visible and editable before saving.

#### H1-H4 (header values)

*   They replace the message-type field of every packet type so it does not
    look like a recognisable WireGuard/AmneziaWG signature. All four must
    differ from each other.
*   The values 1/2/3/4 are WireGuard's ordinary message types: for AmneziaWG
    that means "header substitution off". With header protection the
    documentation recommends exactly those, because the type field is encrypted
    anyway. Unique values from 5-2147483647 are the advice for AmneziaWG
    **without** header protection; the application accepts them but never
    generates them itself.
*   The choice has no effect on DPI resistance whatsoever. The `S` padding is
    filled with `rand.Read` on every packet, its first 12 bytes are the
    ChaCha20 nonce, and `cip.XORKeyStream` covers the whole packet for
    handshakes and the 16-byte header for transport packets. The `H` value
    never reaches the wire in the clear, so `1` and `868561` are
    indistinguishable to an observer.

#### MTU

*   `1280` is the safest and most compatible value; a higher MTU gives better
    throughput where the path really carries 1500 bytes.
*   The simple mode of the form takes the MTU from the `DEFAULT_MTU` the
    backend was started with (the value arrives in the frontend through
    `/api/system/status`) rather than from a hardcoded constant. The advanced
    mode seeds the field with it too when the form opens, until you type your
    own.
*   The `S4` padding is added to **every** transport packet and must be ≥ 12,
    so fragmentation is a calculation rather than a property of the network. A full-size packet on the wire weighs `MTU + 32` (the
    WireGuard header and tag) `+ 28` (IPv4/UDP) `+ S4`, so on a normal
    1500-byte path `1440 − MTU` is left for the padding: at MTU 1280 that is
    160 (the whole recommended 15-150 window fits), at 1420 only 20, and at
    1440 nothing is left, so the set is refused instead of being sent
    fragmented. The generator narrows the padding window to the chosen MTU.

## Logs and monitoring

### Application logs

The application writes to stdout/stderr only (the usual practice for
containers); read it with:

`docker compose logs -f app`

The base `docker-compose.yml` caps the log at three 10 MB files.

At start-up, and on every start or stop, a handful of lines are worth knowing:

| Line | What it means |
|---|---|
| `Reconcile <server>: …` | the `.conf` and the clients the panel knows about disagreed, and this is what was fixed |
| `Rebuilt <path> from the config: the file was missing` | the server's `.conf` was gone and was written again from `web_config.json` |
| `Server <name> is up, but its NAT rules were not applied: …` | the tunnel is up and its clients will connect and reach nothing — see below |
| `Reconcile <server>: open …: no such file or directory` | the `.conf` is missing *and* cannot be rebuilt (no key in the config) |

Everything printed here is the panel's own work, not a request: the request log
lines (method, route, status, address) come from Fiber's logger and carry no
bodies or query strings.

## Notifications

Settings → Notifications posts the panel's events to one webhook. One is the
whole integration story on purpose: a single POST of JSON covers ntfy, Slack,
Discord, Home Assistant, or a script of the operator's own, and a per-service
list would be a list of services to keep up with.

Events are the last fifty things the panel told itself happened, kept in memory
for the [Diagnostics](#diagnostics) page and handed to the notifier in the same
breath. Nothing is persisted: a container that restarts loses the ring, and the
audit log is the only trace of what came before.

| Event | When |
|---|---|
| `client.expired` | the suspension pass found a client past its expiry |
| `client.quota_reached` | a client used up its traffic allowance |
| `server.unexpected_stop` | an interface this process saw up is gone |
| `login.bruteforce` | the login limiter blocked an address |
| `backup.restored` | a backup was restored |
| `panel.started` | the backend came up and reconciled the servers |

Manual suspensions, manual stops and everything the operator did with their own
hands are not events: they are answered by the request that made them, and an
event for each would teach the operator to ignore the channel.

The body is JSON:

```json
{
  "schema": 1,
  "id": "e00017",
  "event": "client.quota_reached",
  "severity": "warning",
  "title": "Client \"alice\" used up its traffic",
  "text": "Client \"alice\" on server \"vpn\" reached its allowance and was suspended.",
  "data": {"client_id": "a1b2c3", "client_name": "alice", "server_id": "s1", "server_name": "vpn"},
  "time": "2026-12-02T03:12:07Z"
}
```

`text` is the sentence most receivers show, which is why ntfy, Slack and Discord
need no adapter (Discord reads `content`, so point it at a shim or use its
`?wait` patch). `data` is what a script sorts on. The text is English: the page
is translated for the browser that reads it, and a webhook has one reader the
panel cannot ask.

Delivery is best effort, and the page says so rather than promising otherwise:
an in-memory queue of 64, one retry after two seconds on a 5xx or a transport
failure, a five-second timeout, and no retry at all on a 4xx — the request is
wrong and sending it again is noise. Receiving is an HTTP 2xx. A ten-minute
cooldown per subject keeps a client that flips between states from paging twice.
When a secret is set, every request carries
`X-AWG-Signature: sha256=<hex HMAC-SHA256 of the body>`, so the receiver can
prove the post came from here; `X-AWG-Event` names the kind, and the user agent
is `amneziawg-ui`.

The last fifty attempts are shown on the Diagnostics page with the status that
came back — a receiver that answers 500 is a line with a status on it, not
silence. A queue that is full drops the newest event and records that too: the
queue is a backlog, not a promise.

## Diagnostics

Settings → Diagnostics answers the question a self-hoster actually asks — "why
can a client not connect?" — with rows that each say what is wrong and what to
do about it. The page is run on open and on demand, and the endpoint behind it
caches its answer for ten seconds, because each answer runs the firewall script
once per server.

The checks, in the order they appear:

| Check | Fails or warns when |
|---|---|
| amneziawg-tools | `awg` or `awg-quick` is missing: servers can be configured and none can be started |
| Tunnel device | `/dev/net/tun` is absent: no tunnel can be created |
| First run | the panel has no admin password yet: the `/setup` page and the token in the log are the only way in. With `WEB_UI_USER` unset that page also asks for the login name and stores it in `admin.user` |
| Second factor | no `WEB_UI_TOTP_SECRET`: the password alone opens the panel (info) |
| Audit log | `WEB_UI_AUDIT_LOG` is off, so logins and changes are not recorded (info) |
| Storage | the volume is 85 % full (warn) or 95 % (fail) |
| Public address | nothing could be detected, so new client configs carry `YOUR_SERVER_IP` |
| DNS | no nameserver can be read from `/etc/resolv.conf`, or a server that should answer has no listener on its tunnel address |
| Servers | a server is stopped, the firewall script rejected its rules, or a running server with clients has not seen a handshake for half an hour |
| Reverse proxy | `WEB_UI_TRUST_PROXY` disagrees with whether `X-Forwarded-For` actually arrived |

Two things the page does not claim. It cannot prove that the UDP port is
reachable from outside — only a real client can — so the row reports the last
handshake and names the `nc -u` command to try from another machine. Nor can it
verify the clock, which TOTP and TLS both depend on: that needs an outbound
request the page does not make.

The rest of the page is the servers as the panel reads them — interface, state,
what clients dial, what was detected, the last handshake — the host's CPU, RAM
and disk, the recent events, and the recent webhook deliveries. **Copy report**
puts all of it on the clipboard, which is what a bug report wants. Two more
actions sit beside it: **Refresh IP** asks the backend to detect the public
address again (the detection is an outbound request, so it is a button and not a
page load), and **Audit log** downloads the security log when
`WEB_UI_AUDIT_LOG` is on. Each server's row has a **Test firewall** action that
runs that server's iptables check on its own.

## Backup and restore

Settings → Backup and restore writes one encrypted file holding everything the
panel owns, and reads it back. You type a passphrase; it encrypts the archive
and is not stored anywhere, so a backup whose passphrase is forgotten is a
backup nobody can restore.

The archive is a tar.gz of:

| Path | Contents |
|---|---|
| `web_config.json` | every server, client, key, obfuscation parameter and the panel's own settings |
| `amneziawg/*.conf` | each server's interface config, peer blocks included |
| `amneziawg/suspended/*.conf` | the parked blocks of suspended clients |
| `admin.hash` | the built-in administrator's password hash, when there is one |
| `admin.user` | the login name chosen on `/setup`, when `WEB_UI_USER` is not set |
| `users.json` | the additional accounts: roles, permissions, server scopes and their password hashes, when any exist |
| `MANIFEST.json` | the format version, when it was made, the panel's commit, and the server and client counts |

It deliberately does **not** contain `setup-pending` (the pending first run),
the random `session.key` that signs session cookies, `audit.log` (it can be
large and it is personal
data), or anything outside the volume. `WEB_UI_PASSWORD` and
`WEB_UI_TOTP_SECRET` are environment variables rather than volume state, so a
restore into a new container keeps that container's credentials — the archive
carries the built-in password hash only when one is stored on the volume. A
backup made before `users.json` existed restores to a panel with no additional
accounts, and an existing `users.json` is replaced (or removed with the rest of
the old state) even though it is not listed in an older archive's manifest.

The file itself is `AWGBACKUP1`, a 16-byte salt, a 12-byte nonce, and the
tar.gz sealed with ChaCha20-Poly1305 under a key derived from the passphrase
with scrypt (N=2¹⁵, r=8, p=1). Nothing about it needs this panel to open:

```go
// golang.org/x/crypto/scrypt, golang.org/x/crypto/chacha20poly1305, os
data, err := os.ReadFile("backup.awgbak") // the file you downloaded
if err != nil {
	return err
}
key, err := scrypt.Key([]byte(passphrase), data[10:26], 1<<15, 8, 1, 32)
if err != nil {
	return err
}
aead, err := chacha20poly1305.New(key)
if err != nil {
	return err
}
plain, err := aead.Open(nil, data[26:38], data[38:], []byte("AWGBACKUP1"))
if err != nil {
	return fmt.Errorf("wrong passphrase, or not a backup: %w", err)
}
// plain is the gzip stream; untar it and /etc/amnezia is what you get.
```

Restoring replaces the volume's state and rebuilds the running panel from it:

- It refuses while any interface is up (`409`). A restore under a live tunnel
  would leave the kernel with peers the panel no longer knows about; stop the
  servers first.
- The archive is parsed as hostile input — no absolute paths, no `..`, no
  symbolic links, no entry larger than 1 MB, nothing that is not one of the
  paths above — and a manifest that names a newer schema than this panel
  understands is refused rather than half-read. A `users.json` entry must parse
  as a valid account table (valid role, password hash and scope), `admin.hash`
  must be a valid argon2id hash (and not `changeme`), `admin.user` must be a
  valid login name, and `web_config.json` must carry safe server interface
  names, config paths inside the wireguard config directory, valid subnets and
  ports, and a valid webhook setting, before any of the old volume is replaced;
  a broken entry refuses the whole restore.
- The tree it replaces is moved aside to `restore-<unix time>/` beside the
  volume and moved back if anything fails while the new one is written or
  reloaded; if even that fails, it is left where it is and the error names the
  path. After a successful restore the directory is removed — the previous keys
  go with it. The session signing key is rotated on success, so every cookie
  issued before the restore stops working.
- On success the panel reloads `web_config.json`, runs the same reconciliation a
  start does and brings the auto-start servers up, without restarting the
  container.

The whole state directory can also be copied by hand, which is what the
archive is a convenience for: it holds `web_config.json` (the server and client
metadata, the keys, all the obfuscation parameters) and, under `amneziawg/`,
the `.conf` file of every interface:


```bash
docker cp "$(docker compose ps -q app)":/etc/amnezia ./amnezia-backup/
```

To restore, stop the container, copy the saved directory back into the
`/etc/amnezia` volume and start the container again.

That directory also holds `amneziawg/suspended/` — the peer blocks of suspended
clients, and any block the panel found in a `.conf` without a client to belong
to (`suspended/orphan-<id>.conf`, parked by the start-up reconcile) — and
`audit.log` when the audit log is on. Copying the whole directory takes all of
it; a `.conf` restored without its parked blocks leaves those clients suspended
with nothing to activate them from.

On every start the panel reconciles each server's `.conf` with the clients it
knows about, and prints one `Reconcile <server>: ...` line when it had to change
anything. A `.conf` edited by hand is otherwise left alone, except for peer
blocks that carry no client marker: those are reported and kept.

A `.conf` that is missing altogether is rebuilt first, from the config: the
private key, addresses, port, MTU and obfuscation parameters come from the
server, the peer blocks from its active clients, and the line
`Rebuilt <path> from the config: the file was missing` says it happened. A
server whose `.conf` cannot be rebuilt — no private key in the config — is
reported instead of being started without one. Deleting a server also deletes
the parked blocks of its suspended clients: they are keys on disk, and the
`suspended/` directory belongs to no server in particular.

A suspended client is only ever reactivated from its parked block after that
block has been checked against the client's public key. Anything else in
`suspended/<client id>.conf` is refused, with the key it found and the key it
expected in the error, and the client stays suspended.

A single server or client can also simply be downloaded through the UI or with
`GET /api/servers/{server_id}/config` /
`GET /api/servers/{server_id}/clients/{client_id}/config`.

## Removing it

The compose file declares one named volume, `data`, mounted at `/etc/amnezia`.
What each command removes:

| Command | Removes | Keeps |
| --- | --- | --- |
| `docker compose stop` | the running container (process) | container, volume, image, `.env` |
| `docker compose down` | the container and the compose network | the `data` volume, the image, `.env`, `docker-compose.yml` |
| `docker compose down -v` | the above **and the `data` volume**: every server, every client, every private key and obfuscation parameter, `web_config.json` and `audit.log`, `session.key`, plus the ACME certificate cache under `acme/` and a `setup-pending` that a first run left behind | the image, `.env`, the compose file |
| `docker image rm ghcr.io/noelbennettz/amneziawg-ui:latest` | the downloaded image only | — |

`down -v` cannot be undone: the client private keys are not stored anywhere
else. The `.conf` files already on client devices do not disappear, but every
handshake with them fails from then on, because the server side of the key pair
was in the volume. Export the configs (or the QR/`vpn://` links) before removing
it; a recreated server generates new keys and old configs no longer match.

The image itself stays in the local Docker cache. Removing it is a separate step
(`docker image rm`, or `docker image prune`) and does not touch the volume.

Three details the table does not show:

*   If you mounted a host directory at `/etc/amnezia` instead of the named
    volume, `down -v` leaves it alone — deleting it is a `rm -rf` you run
    yourself.
*   `.env` holds your password hash and is never touched by compose. Remove it
    separately if it must not stay on the host.
*   Firewall rules follow the network mode. In the default bridge deployment
    every rule the panel writes lives in the container's network namespace, so
    the rules disappear with the container and nothing on the host changes.
    With `docker-compose.host.yml` (`network_mode: host`) the rules are written
    in the host's namespace: stop the servers in the panel before removing the
    container (that runs `cleanup_iptables.sh`), or check `iptables -S` and
    `ip6tables -S` for leftover `awg` rules afterwards and delete them by hand.


## Debugging commands

If the answer is not below, open a bug report: the form asks for the build
identity, the compose file and the first step that failed, which is most of what
a report needs before anything can be reproduced.

### Check the server status

`curl -u admin:<password> http://localhost:54845/api/system/status`

`-u` works on any route: a basic-auth header is accepted everywhere, so scripts
do not need the login page or a cookie.

### Check the iptables setup

`curl -u admin:<password> "http://localhost:54845/api/system/iptables-test?server_id=abc123"`

A start that could not apply the rules says so on stdout and still reports the
server as running:

```
Server home is up, but its NAT rules were not applied: setup_iptables.sh is not deployed at /app/scripts/setup_iptables.sh: ...
Clients on wg-1a2b3c can connect and will have no internet until that is fixed.
```

That is the first thing to look for when a client says it is connected and
nothing loads: the tunnel is up, so the handshake succeeds, and only the
forwarding and masquerade rules are missing. The causes are a `scripts/`
directory that did not make it into the image, a container without
`NET_ADMIN`, or a failing rule; the message carries which.

### Check that the container is alive (no credentials)

`curl http://localhost:54845/status`

## Security

The application is exposed directly on `WEB_UI_PORT` (`54845` by default) with
the login built into the Fiber application itself
(`internal/auth`, registered before every route and the assets). Four paths
answer without credentials: `/status` (the container health check), `/login`,
`/logout`, and `/setup` — which exists only while the first run is unfinished,
needs the token printed at startup, and is the only place a password can be set
([The admin password and login name](#the-admin-password-and-login-name)). Everything else, the panel's own page
and its assets included, needs a session cookie or an `Authorization: Basic`
header. A signed-in account additionally needs the permission and server scope
the route requires (`internal/httpapi/routes.go` is the allow list of method,
route pattern, permission and scope; `authz.go` enforces it); every refusal is
a `403` and, when auditing is on, a `permission-denied` line in the audit log.

## The login page

A browser that asks for any guarded path is redirected (`303`) to
`/login?next=<the path it asked for>` and lands back on that path once logged
in. The same document is the first-run page: with `pageData.Setup` set it asks
for a new password twice instead of a login (see
[The admin password and login name](#the-admin-password-and-login-name)). It is a single server-rendered HTML
document embedded in the binary from `internal/auth/login.html`, with no
external assets, so it renders on a host with no route to the internet.

The page uses the same shell and components as the panel after login and as
`amneziawg-controller`'s sign-in page: a 52px top bar with the brand and a
theme switch, a centred card (`max-width: 380px`, 1px border, 12px radius), the
panel's tokens in the dark and light schemes, labels above the inputs, and the
panel's 30px filled accent button. Its `<html lang>`, `color-scheme`,
`theme-color` and `100dvh` rules match `internal/panel/page.html`. The theme
switch writes the panel's `theme` key in `localStorage` and flips `data-theme`,
so a choice made before signing in is the one the panel opens in. The two
inline theme blocks carry the same CSP nonce as the panel's document
(`auth.WithNonce` in `main.go`); without a nonce they are left out and the
form still works, as it does with scripting off.

The form posts the login name and the password. The pair is checked in constant
time first against the built-in administrator — the name from `WEB_UI_USER` or
`/etc/amnezia/admin.user`, the hash from `WEB_UI_PASSWORD` when that is set and
from `/etc/amnezia/admin.hash` otherwise — and then against the managed
accounts in `/etc/amnezia/users.json`
([The admin password](#the-admin-password-and-login-name) describes where both
come from). A managed account disabled by its administrator is refused with
the same failed login as a wrong password, and an unknown name still runs one
argon2id derivation against the built-in hash so response time does not say
which names exist. A wrong pair re-renders
the page with `401` and *Incorrect username or password.*; a right pair sets the
cookie for the account it belongs to and redirects to `next`. A `next` that
points at another host is ignored
and the browser goes to `/` instead, so the form cannot be used as an open
redirect.

### The second factor

With `WEB_UI_TOTP_SECRET` set, the same page draws one more field and the
password alone is no longer a login. The secret is base32 — the string an
authenticator app is given — and `internal/totp` derives the six digits itself:
RFC 6238 on RFC 4226, HMAC-SHA1, a 30-second step, and no dependency beyond the
standard library. A code is accepted in its own step and one step either side,
which is the window a phone and a container need when nobody synchronised their
clocks.

**A code is single use.** The panel remembers the step the last accepted code
belonged to, and refuses any code from that step or an earlier one, so a code
that was observed — in a proxy log, over a shoulder, in a screen recording —
cannot be replayed inside the window that would otherwise still accept it. The
counter is in memory only: a container restart forgets it, and the first code
after a restart is accepted whatever step it falls in. A code from an earlier
step is refused from the same moment, which is why a client that races the clock
should send its newest code, not one it kept from a minute ago.

A Basic credential cannot open a second form, so the code travels in a header:

```bash
curl -u admin:<password> -H "X-TOTP-Code: 123456" https://panel.example/api/servers
```

Each request needs a code that has not been used yet; the same header sent twice
is a `401` the second time. That makes Basic auth a poor fit for a long script
with a second factor on. Log in once for a session cookie instead — `POST
/login` with `username`, `password`, `totp` and the CSRF token — and send
`awg_session` afterwards; the cookie carries no code and does not expire with
one.

A wrong code is a failed login: it counts against the address, is audited, and
the page says *Incorrect username, password or authentication code.* — the panel
does not say which half was wrong, because that would tell somebody guessing
passwords when they had found the right one. A secret that is not base32, or is
shorter than 80 bits, stops the container at startup rather than leaving a
factor nobody can produce.

### The login limiter

Five failures from one address inside fifteen minutes block it: the first block
lasts fifteen minutes, and each one after that doubles, up to a day. It is on by
default. A blocked address gets `429` with `Retry-After` on the form, on the API
and on a refused Basic header alike, and is refused before any password hash is
computed — the block is the point at which guessing must stop costing the server
anything. A request that is already authenticated never consults it, so a
working session cannot be locked out by somebody sharing its address.
`WEB_UI_LOGIN_RATE_LIMIT=false` turns it off — the setting for a deployment
behind a proxy that does not forward the client address, where every request
looks like one address and the limiter would lock the operator out along with
the attacker. `WEB_UI_TRUST_PROXY=true` is the other way out: with it the
address is read from `X-Forwarded-For`, but only when the header carries a
single IP address; a multi-entry header is ignored in favour of the connection
address. Configure the proxy to overwrite the header with the address it saw.

## The session cookie

The cookie is called `awg_session`, is `HttpOnly` and `SameSite=Strict` (no other
site gets to send it, not even by navigating the browser here — the cost is one
redirect through `/login` and back), lives 12 hours and
is marked `Secure` according to `WEB_UI_SECURE_COOKIE`: `true` always, `false`
never, unset when the request itself arrived over TLS or a proxy said
`X-Forwarded-Proto: https`. Behind a TLS-terminating proxy the container sees
plain HTTP, which is why setting the variable is the normal deployment. Its
value is the username, the expiry and a random nonce, signed with an HMAC whose
key mixes the random installation secret `/etc/amnezia/session.key` (0600, not
included in backups), the built-in password hash in force and, when a second
factor is configured, the TOTP secret. A managed account's cookie also carries
its session version, so editing that account — password, role, permissions or
scope — ends its cookies at once. Nothing else is kept on the server: a
container restart keeps everyone logged in because the secret persists on the
volume, while changing the built-in password or the TOTP secret ends every
session, managed accounts included. A backup restore rotates `session.key`, so
cookies issued before a restore stop working; a backup archive cannot forge
cookies from `admin.hash` alone.

## The CSRF token

The session cookie is an ambient credential — the browser attaches it to
anything that asks — so every `POST`, `PUT` and `DELETE` also has to carry a
token that matches the one in a second cookie, `awg_csrf`. The panel reads that
cookie and echoes it in `X-CSRF-Token`; the login form carries
it in a hidden field and the server rotates it when the session starts. One kind
of request is exempt: one that authenticates with an `Authorization` header (no
browser attaches one by itself, which is what keeps
`curl -u admin:<password> -X DELETE ...` working). Nothing else is; a write
without the token is `403`.

`/logout` — GET or POST — deletes the cookie and redirects to `/login`. The
sidebar foot shows the signed-in account's username above a *Sign out* entry
that simply follows `/logout`; there is no confirmation step, because there is
nothing to lose that is not already on disk.

## Security headers

Every response carries `Content-Security-Policy`, `X-Frame-Options: DENY`,
`X-Content-Type-Options: nosniff` and `Referrer-Policy: no-referrer`. A
response that arrived over TLS — the panel's own listener, or a proxy that sent
`X-Forwarded-Proto: https` — also carries
`Strict-Transport-Security: max-age=31536000`; over plain HTTP it is not sent,
because a browser ignores it there and a proxy is the right place for it.

The policy allows the panel's own origin and nothing else. Scripts are the
page's own modules plus the inline blocks under `nonce` — the panel's theme
choice before first paint and the dictionary block the renderer reads, and the
login page's two theme blocks (the pre-paint choice and the switch that writes
it). A server started without a nonce (a development run) leaves the attribute
off and the policy falls back to `'unsafe-inline'`, so the panel still runs;
the login page's theme blocks are omitted and its form works without them.

`style-src` keeps `'unsafe-inline'` because the renderer sets style attributes —
a quota's bar width, a column's alignment — and those cannot be nonce'd. `frame-ancestors 'none'` and `X-Frame-Options: DENY` keep
the panel out of someone else's frame, `form-action 'self'` keeps a form from
posting elsewhere, and `base-uri 'none'` / `object-src 'none'` close the two
classic leftovers. `SECURITY.md` in the repository says what the panel assumes
and what it does not protect against.

## What a request without credentials gets

It depends on what asked. Anything under `/api` or `/debug`, and any request
that sends `Accept: application/json`, gets `401` with
`{"error":"authentication required"}` — the two kinds of client that parse a
body get something to parse. Every other request is a navigation, and a
navigation is redirected to the login page.

## The admin password and login name

This is the built-in first administrator: one login name and password, always a
super administrator, resolved from the environment or the `admin.*` files. It
is the account `/setup` finishes and the one `reset-password` changes; additional
accounts are described under [Additional accounts and
permissions](#additional-accounts-and-permissions). The name is resolved at
every start, and from then on at most once a second, so rewriting the file takes
effect without a restart:

1. `WEB_UI_USER`, when it is set. An environment variable an operator spelled out
   wins over anything on the volume, and the first-run page does not ask for a
   name.
2. `/etc/amnezia/admin.user` on the config volume, mode `0600`, when it exists:
   the name chosen on the first-run page.
3. Neither: `admin`. Nothing writes that name, which is exactly why the first-run
   page asks for one. A panel that never chose a name answers to `admin`; so
   does one whose setup page `reset-password` closed, because that command writes
   the default name to `admin.user` rather than leave a panel with a password
   and a name nobody wrote down.

A name is 1–64 characters, without whitespace or a colon (a Basic credential is
split at the first colon, so a name containing one could never log in) and
without control characters. An unusable `WEB_UI_USER` stops the panel at startup
with a message that says so.

The password is resolved in this order at every start:

1. `WEB_UI_PASSWORD`, when it is set. It holds a hash, never the password: an
   argon2id PHC string (`$argon2id$v=19$m=19456,t=2,p=1$…`), which is what
   `api hash-password` prints. Any other format — including the base64 of a
   SHA-256 that releases before argon2id used — stops the panel at startup with
   a message that says what to generate instead. An environment variable beats
   anything on the volume, so a deployment that sets it does not care what
   `admin.hash` holds.
2. `/etc/amnezia/admin.hash` on the config volume, mode `0600`, when it exists.
   The panel writes this file itself and prints nothing when it is the source.
3. Neither: the panel has no password. It stores a placeholder hash in
   `admin.hash` — an argon2id hash of 24 random characters that are thrown away
   unused, so nothing opens the panel with it — and writes
   `/etc/amnezia/setup-pending` next to it, which holds a digest of a one-time
   token and its expiry (an hour) and nothing else. Until that file goes,
   everything except `/status` and the page itself is redirected to `/setup`,
   and the API answers `503`. The page only accepts the token, and a
   submission needs it in the form as well as the CSRF cookie the page issued.
   With no login name chosen either — no `WEB_UI_USER`, no `admin.user` — the
   same page asks for one and stores it in `admin.user`; the field is required,
   and a name that is empty, longer than 64 characters or carrying a space or a
   colon comes back with the form and the reason. The password must be at least
   12 characters and typed twice. Setting both writes the name to `admin.user`
   and the hash to `admin.hash`, and removes `setup-pending`, which closes
   the window: the token stops verifying, the page redirects to `/login`, and a
   spent token cannot be replayed. The token is printed once, on stdout:

   ```bash
   docker compose logs app | grep -A5 'first start'
   ```

   A restart prints a new one (the old one stops working, it is not extended),
   so a log that outlives the container holds a link that has expired rather
   than a password that has not. `WEB_UI_PASSWORD` beats this state: if it is
   set, a leftover `setup-pending` is removed at startup rather than locking
   the operator out. The audit log records the completed setup as `setup` when
   auditing is on.

The hash is what is compared, in constant time. argon2id is deliberately
expensive (19 MiB per verification), so two things bound what a script can make
the panel do: at most two verifications run at a time, and a Basic credential
that verified is cached in memory for five minutes — keyed by an HMAC of the
pair under a random per-process key, never the password itself, and never
written to disk. A password change empties that cache, because the entry carries
the generation it was written under.

Changing the password:

```bash
# in place: writes a new hash, prints the password once, ends every session
docker compose exec app api reset-password

# your own: hash it with the image, then put it in .env or the compose file
printf '%s' 'your-password' | docker run --rm -i \
  ghcr.io/noelbennettz/amneziawg-ui:latest api hash-password
```

`hash-password` reads the password from stdin on purpose: an argument would be
in the shell history and in the process list. The result is a `$argon2id$…`
string, and compose reads `$` as the start of a variable, so in a compose file
and in `.env` alike every `$` of the hash is written `$$`.
`reset-password` writes `admin.hash`, and a panel that is already running
notices the rewritten file within a second and adopts it — no restart. With
`WEB_UI_PASSWORD` set the variable still wins, and the command says so. It also
removes a pending `setup-pending`, so an installation whose first run was never
finished is reachable through the login page afterwards; a deployment that never
chose a login name gets `admin` written to `admin.user` at the same time, and
the command prints the name it left behind.

The third subcommand, `api healthcheck`, is what the image's `HEALTHCHECK` runs:
it asks `127.0.0.1:$WEB_UI_PORT/status` over the scheme the panel is served with
and exits non-zero when the answer is not a `200`. It lives in the binary rather
than in a shell line because the image has no `curl`, and a `wget http://…`
against a panel with TLS on can only fail.

Three refusals at startup: a hash in the base64(SHA-256) format that earlier
releases used (the message says to make a new one with `hash-password`), a hash
that does not parse exactly (including argon2id parameters above the ceilings
the panel will run — 256 MiB, `t=10`, `p=8`, so a compose file cannot turn every
login attempt into a memory bomb), and a hash that verifies `changeme`, which
the image used to ship. Each exits non-zero with the way out spelled out.

## Additional accounts and permissions

The **Users** page (in the sidebar's **Access** group, shown only to accounts
with `users.manage`, which only `super_admin` carries) lists the built-in
administrator and every managed account, and creates, edits, disables and
deletes them. The built-in row is read-only there: its name comes from
`WEB_UI_USER` or `admin.user` and its password from `WEB_UI_PASSWORD`,
`admin.hash` or `reset-password`. A managed account can change its own password
from **Change my password** with its current password, which ends all of its
sessions so it signs in again.

A managed account stores its username, argon2id password hash, role, custom
permission list (only for the selected-functions role), optional `server_ids`
scope, disabled flag and `session_version` in `/etc/amnezia/users.json` (mode
`0600` on the config volume, written atomically). The file is read at startup
and reloaded when it changes, so a restore or a hand edit takes effect without a
restart; a file that exists but cannot be parsed stops the start rather than
being treated as empty. The first-run page and the built-in administrator are
unchanged: a fresh installation has one super administrator and no other
accounts. `users.json` is part of every backup; restoring a backup made before
it existed removes any accounts the backup did not have.

Five roles cover the common shapes:

*   **Super administrator** (`super_admin`) — every permission, including
    `users.manage`, settings, backups, the audit log and the profiler. This is
    a managed account with the same powers as the built-in first administrator.
*   **Selected functions** (`feature`) — exactly the custom permissions ticked
    in the dialog, optionally restricted to selected servers. The read
    permissions a function depends on are added automatically. Account
    management and backups are reserved to super administrators, and the
    installation-wide settings/audit routes require an unrestricted account.
*   **Server administrator** (`server_admin`) — create, import, edit, start,
    stop and delete servers and manage their clients and configs, on all
    servers or the selected ones. No panel settings, backups, audit log or
    accounts.
*   **Selected server configurations** (`server_config`) — edit server settings,
    start/stop and manage clients and configs for the selected servers only.
    Cannot create or delete servers, change panel settings, restore backups,
    read the audit log or manage accounts. At least one server must be selected.
*   **View only** (`viewer`) — every read route the panel has (servers, clients,
    configs, traffic, diagnostics, masked settings, audit log); no write, no
    backup and no accounts. On a server-scoped viewer, the installation-wide
    settings and audit-log routes are refused.

The full permission table and REST API are under [Accounts and
permissions](#accounts-and-permissions). Three implementation details matter
when auditing it:

*   Authorization is an allow list in `internal/httpapi/routes.go`: every API
    route has one entry naming its handler, the permission it needs, whether
    all servers are required, its server scope rule, and (where applicable)
    the controller-token scope and MCP tool. A route cannot be registered
    without that entry, and `authz.go` enforces it. Controller tokens and the
    push-mode link keep their scope in the same table
    (`ControllerScope`); they do not become account principals.
*   Scope is checked twice: the middleware refuses a named route for another
    server (`/api/servers/{id}/…` and `?server_id=…`), and the list handlers
    trim `/api/servers`, `/api/clients`, `/api/traffic`, `/api/system/status`
    and `/api/system/diagnostics` to the account's servers. Creating or
    importing a server, refreshing the public IP, panel settings, the audit log
    and backup/restore require an unrestricted account (`server_ids` empty).
*   Edits are immediate: authorization reads the account's current role,
    permissions and scope on every request, and any update to the account (by an
    administrator or its own password change) advances `session_version`, so
    its existing cookies are refused from the next request. A disabled or
    deleted account cannot sign in, and its old cookies and Basic credentials
    stop working. Usernames are exact on login and case-insensitively unique
    among managed accounts and against the built-in name.

**Second factor.** `WEB_UI_TOTP_SECRET` is one installation-wide secret: when it
is set, every account — built-in and managed — needs the same authenticator
code in addition to its own password. Per-account TOTP secrets, recovery codes,
session listing, OIDC/LDAP and email invitations are not implemented. A
read-only account with `server_config.view` or `client_config.view` can read or
download the configurations (and therefore the private keys) of the servers in
its scope; leave those permissions off a custom account, or scope a viewer to
the servers it should see, when that matters. The login limiter counts failures
per address across all accounts.

## Basic auth for scripts

An `Authorization: Basic` header is accepted on every route, checked against
the same accounts as the login form: the built-in administrator or any enabled
managed account, with that account's permissions and server scope. This is what
keeps `curl -u admin:<password>`, the `make profile-*` targets and existing
automation working. No `WWW-Authenticate` header is sent, so a browser never
shows its native credential dialog and always gets the login page instead.

> [!IMPORTANT]
> A login form and a 12-hour cookie are no substitute for TLS. Restrict the port
> with a firewall or put a TLS-terminating proxy in front of the container.
> `WEB_UI_LOGIN_RATE_LIMIT` is on by default and makes guessing expensive per
> address — turn it off only when a proxy hides the client address — and
> `WEB_UI_TOTP_SECRET` adds a second factor.

The login name is `WEB_UI_USER` when it is set, otherwise the one chosen on
`/setup`, otherwise `admin`; the password is the one chosen on `/setup` or
written by `reset-password`, until `WEB_UI_PASSWORD` overrides both. See
[The admin password and login name](#the-admin-password-and-login-name).
## FAQ

### How is AmneziaWG different from WireGuard?

The cryptography and the speed are WireGuard's; the packet format is not, and
that is the point. Junk packets, padding and altered header values keep DPI from
recognising the protocol, header protection encrypts the 16-byte WireGuard
packet header itself, and the current parameters add random trailers and do
away with the cookie exchange. See
[AmneziaWG 3.1 — the essentials](#amneziawg-31--the-essentials).

### Which clients can connect?

The official AmneziaVPN app on Windows, macOS, Linux, Android and iOS: paste
the `vpn://` link or scan the QR code. The link carries the protocol version the
app reads, so it is recognised as the header-protection variant. A client build
that predates `RandomTrailers` and `DisableCookies` does not know those two keys:
clear both checkboxes in the server form for it, and the rest of the parameters
stay compatible.

### How do I add another administrator or a read-only account?

Open **Users** in the sidebar as a super administrator, choose **New user**,
and pick a role: **Super administrator** has the same powers as the built-in
first administrator, **Selected functions** grants only the permissions you
tick, **Server administrator** manages servers and clients but not panel
settings or backups, **Selected server configurations** edits only the servers
you choose, and **View only** can read but change nothing. An optional server
restriction works with any role except super administrator; the selected-server
configurations role requires it. The account signs in at the same `/login` page
with its own username and password. See [Additional accounts and
permissions](#additional-accounts-and-permissions).

### How do I change the panel password?

```bash
docker compose exec app api reset-password
```

It writes a new hash, prints the password once and ends every session, and a
running panel adopts it within a second. `WEB_UI_PASSWORD` still wins over it.
[The admin password and login name](#the-admin-password-and-login-name) has both routes and how to supply a
hash of your own.

### How do I back up and move the VPN to another server?

The state is the `/etc/amnezia` volume, so
`docker cp <container>:/etc/amnezia ./backup/` copies all of it, and putting it
back on another host is the whole move. [Backup and restore](#backup-and-restore)
has the encrypted archive in one file.

### How do I update?

`docker compose pull && docker compose up -d` from the directory holding the
compose file. State is untouched, and the container brings the servers it finds
back up on its own; VPN clients reconnect by themselves. A browser tab left open
from the previous version can still read, but its writes are refused until it is
reloaded, because a tab keeps the modules it loaded and they do not know the
token the new page carries.

The package keeps one build, so an upgrade that has to wait means saving the
image you run now; [Deploying in Docker](#deploying-in-docker) covers that, and
the two password formats a startup refuses to run with.

### My client configs say `YOUR_SERVER_IP`, and the panel shows a warning

The panel could not detect the host's public address: every external service it
asks was unreachable, so a server with no `endpoint` of its own has nothing to
put on the `Endpoint` line. Set the endpoint explicitly with **Edit server**
(the overflow menu on the server's row) or `PUT /api/servers/{id}`; the name or address
you give is used from then on. Otherwise fix the container's outbound access
and press **Refresh** on the Diagnostics page — a
failed refresh keeps the address already in force and answers `503` instead of
replacing it with the placeholder.

### A banner says amneziawg-tools is missing

The panel is running in a container that has no `/usr/bin/awg` or
`/usr/bin/awg-quick`. Servers and clients can be configured, and the keys are
real, but starting an interface and applying peers will fail until the binaries
are there. Use the published image (it builds both from source) rather than a
custom one; `GET /api/system/status` reports the same fact as
`"awg_available": false`.

### Do I need HTTPS, and how do I enable it?

The container speaks plain HTTP unless `WEB_UI_TLS_MODE` is set. The login page
covers every route except `/status` and the first-run page, so a browser never
shows its own password prompt.

For anything reachable from the internet, pick one of the two:

- **Let the panel terminate TLS.** `WEB_UI_TLS_MODE=acme` with
  `WEB_UI_TLS_DOMAIN=vpn.example.com` obtains and renews a Let's Encrypt
  certificate by itself over TLS-ALPN-01 on the panel's own port — no port 80,
  no proxy, and the cache on the config volume means a restart does not request
  a new one. `WEB_UI_TLS_MODE=cert` with `WEB_UI_TLS_CERT` and `WEB_UI_TLS_KEY`
  serves a certificate you already have; a renewal by certbot is picked up on
  the next handshake, without a restart. Either way the cookies are marked
  `Secure` on their own and `Strict-Transport-Security` is sent.
- **Put a TLS-terminating proxy** (Caddy, nginx, Traefik) in front of it, or
  restrict port `54845` with a firewall. Behind a proxy the container sees plain
  HTTP, so either set `WEB_UI_SECURE_COOKIE=true` or let the proxy send
  `X-Forwarded-Proto: https`, which the panel follows when the variable is unset.
  With a proxy in front, leave `WEB_UI_TLS_MODE` off: the proxy holds the
  certificate, and a second handshake behind it protects nothing.

Publishing the port on the host's loopback (`"127.0.0.1:54845:54845/tcp"`) is
what keeps it off the network. `WEB_UI_BIND` is for `network_mode: host` and
stays unset with published ports.

### How do I move a server from another installation here?

Paste its `.conf` into **Import a server** in the create dialog, or post it to
`/api/servers/import` ([Import a server](#import-a-server)). The interface keeps
its private key, addresses, port, MTU and obfuscation parameters, and every
`[Peer]` becomes a client, so the devices that already hold a config keep
working without touching them. Two things to know before doing it: the imported
peers have no private key on this panel, so their `.conf` and `vpn://` link
cannot be produced again, and the config has to carry a `HeaderProtectionKey`:
one written before header protection existed is refused, because this panel
cannot reproduce the packet shape its clients expect.

## Support

There is no paid support and no service-level promise. Bug reports are read and
fixed as time permits, and the issue forms ask for the build identity, the
compose file, the iptables check and the first step that failed — a report
without them costs a round trip before anyone can reproduce it. Security
problems go to [SECURITY.md](SECURITY.md), never to a public issue.
