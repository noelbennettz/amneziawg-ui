# AmneziaWG Web UI — a self-hosted admin panel for AmneziaWG VPN in Docker

> This tree documents the current `main`, which is what `latest` and the dated
> image tags point at. There are no numbered releases, so there is no
> per-version documentation; each image records the commit it was built from —
> see [docs/versions/](docs/versions/README.md).

[![Container image](https://img.shields.io/badge/ghcr.io-amneziawg--ui-blue?logo=github)](https://github.com/noelbennettz/amneziawg-ui/pkgs/container/amneziawg-ui)
[![Website](https://img.shields.io/badge/website-noelbennettz.github.io%2Famneziawg--ui-5b7cff)](https://noelbennettz.github.io/amneziawg-ui/)
[![Go](https://img.shields.io/badge/Go-go.mod-00ADD8?logo=go&logoColor=white)](go.mod)
[![AmneziaWG](https://img.shields.io/badge/AmneziaWG-3.1-blue)](DOCS.md#amneziawg-31--the-essentials)
[![License](https://img.shields.io/badge/license-AGPL--3.0-blue)](LICENSE)

**AmneziaWG Web UI** is a web panel for **AmneziaWG**, the obfuscated fork of
WireGuard that gets past DPI blocks on VPN traffic. One container holds the
panel and the VPN servers it manages: create servers, add clients, hand out a
`.conf` file, a QR code or a `vpn://` link for the AmneziaVPN app, and watch
traffic in the browser.

A client can carry an expiry and a traffic allowance; either one suspends it
without anyone watching. A server from somewhere else comes in by pasting its
`.conf` — keys, addresses and obfuscation parameters kept as they are, so the
devices already connected keep working.

More people can sign in beside the first administrator: **Users** creates
accounts that are super administrators, a chosen set of functions, server
administrators, editors of selected server configurations, or view-only, each
optionally limited to chosen servers. Every API call is checked against that
account's role and scope — see [Additional accounts and
permissions](DOCS.md#additional-accounts-and-permissions).

It is a single Go binary whose panel is an ordinary web page compiled into it —
no Node.js, no nginx, no CDN, no supervisor next to it, licensed AGPL-3.0. It
speaks AmneziaWG 3.1, the current generation of the protocol, with nothing to
configure by hand: header protection, random trailers and disabled cookies are on
for every server, and the upstream build behind them is pinned in the
`Dockerfile`.

<p align="center">
  <img src="screenshot.png" alt="AmneziaWG Web UI in the dark theme: a sidebar with Overview, Servers, Clients, the Users page and the settings pages, and an overview with four figures - servers running, clients, how many need attention and the public address - over a traffic chart"/>
</p>

## Requirements

- A Linux host with Docker Engine and Compose. The compose files use `env_file.required` and `!reset`, so Compose has to know both; `docker-compose.yml` names the first version that does.
- A public IPv4 and/or IPv6 address. IPv6 per server is optional, but a bridge network gives clients an IPv6 tunnel without IPv6 egress — see [DOCS.md](DOCS.md#ipv6-and-nat6).
- Host ports `54845/tcp` (panel) and `54844/udp` (the first VPN server), or your own values.
- `/dev/net/tun` on the host. The tunnel runs in user space (`amneziawg-go`), so no kernel module and no `SYS_MODULE`.

## Quick start

```bash
git clone https://github.com/noelbennettz/amneziawg-ui.git
cd amneziawg-ui
docker compose up -d
docker compose logs app | grep -A5 'first start'   # the one-time setup link
```

`docker compose up -d` pulls `ghcr.io/noelbennettz/amneziawg-ui:latest` and
starts it. The first start has no admin password: it prints a one-time link to
`/setup` in the log — the line naming `/setup?token=…` — and nothing else opens
until a password is set. Open `http://<server-ip>:54845/setup?token=…`, choose
the login name and a password (12 characters or more) and sign in with them,
then **Create server**, open it, press **Add client** and take the `.conf`, the
QR code or the `vpn://` link. The login-name field is there because this
compose file sets no `WEB_UI_USER`: set one in `.env` and the page stops
asking. Update with `docker compose pull && docker compose up -d`.

Every published image is signed keylessly with [cosign](https://docs.sigstore.dev/cosign/overview/)
and carries an SPDX software bill of materials; [Verifying a published
image](DOCS.md#verifying-a-published-image) has the commands that check
either, against the image digest.

Check it came up:

- `docker compose ps` shows `Up … (healthy)` within a minute.
- `docker compose logs app` prints `AmneziaWG Web UI (Go/Fiber) starting...`,
  then on the first start the banner carrying the setup link, the
  `=== Environment Configuration ===` block, and finally `Listening on :54845`.
- `curl -s http://127.0.0.1:54845/status` answers `Container Uptime: 0d 0h 0m 3s`
  without a login.
- `http://<server-ip>:54845/` sends you to `/login`, or on a first start to
  `/setup`, and the setup page asks for the token. After it, the empty server
  list states three steps and **Create your first server** opens the form.
  **Create server**, open it and press **Add client**: the dialog offers a
  `.conf`, a QR code and a `vpn://` link. A client that imports one shows a
  handshake and traffic in the panel within a few seconds.

> [!IMPORTANT]
> The setup link works **once**, for an hour, and a restart of the container
> prints a new one — the log is the only place it appears. Only the argon2id
> hash of the password you choose is stored, in `admin.hash` on the config
> volume, with the login name next to it in `admin.user`; the password itself is
> never written anywhere. This first account is the built-in super
> administrator. Lose its password and the fix is
> `docker compose exec app api reset-password`, which writes a new one and
> prints it; further accounts are managed from **Users** in the panel.

### Change it, or set your own

```bash
docker compose exec app api reset-password    # new password, printed once
```

`WEB_UI_PASSWORD` in `.env` or in the compose file overrides the stored hash. It
takes a hash, never the password, and the image produces one:

```bash
printf '%s' 'your-password' | docker run --rm -i ghcr.io/noelbennettz/amneziawg-ui:latest api hash-password
```

Write every `$` of the result as `$$`, because compose reads `$` as the start of
a variable. [The admin password and login name](DOCS.md#the-admin-password-and-login-name) covers the
precedence between the two, and what a change does to open sessions — it is
the built-in first administrator's password; managed accounts change their own
from **Users**, or a super administrator resets one there.

TLS is the panel's own (`WEB_UI_TLS_MODE=acme` for a Let's Encrypt certificate
over TLS-ALPN-01 on its own port, `cert` for a pair you already have) or a
proxy's; [the FAQ](DOCS.md#do-i-need-https-and-how-do-i-enable-it) has both
routes.

Removing the panel is `docker compose down`; `docker compose down -v` also
deletes the `/etc/amnezia` volume and every key in it.
[Removing it](DOCS.md#removing-it) lists what each command leaves behind.

## Documentation

| Document | Contents |
| --- | --- |
| [DOCS.md](DOCS.md) | Features, AmneziaWG 3.1 parameters, IPv6 and NAT6, REST API, environment variables, compose variants, building from source, profiling, logs, backup and restore, security details, FAQ |
| [SECURITY.md](SECURITY.md) | What the panel assumes, what it does not protect against |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Development environment, commit messages, the DCO sign-off every commit needs |
| [docs/versions/](docs/versions/README.md) | What a version means here: there are no numbered releases, and which commit a build came from is in `/api/version` and the image labels |
| [Project site](https://noelbennettz.github.io/amneziawg-ui/) | The English page, hosted in the [`noelbennettz.github.io`](https://github.com/noelbennettz/noelbennettz.github.io) repository under `docs/amneziawg-ui/` |
| [`.env.example`](.env.example) | Every environment variable with its default |
| [`docker-compose.example.yml`](docker-compose.example.yml) | The same service with every compose key and variable commented |

The [container package](https://github.com/noelbennettz/amneziawg-ui/pkgs/container/amneziawg-ui)
keeps one build: `latest`, the date of that build, and the signature that belongs
to it. Older versions are deleted, so neither an old date nor an old digest stays
pullable — to go back, rebuild the commit `/api/version` reports. The date tag is
not a pin either: a second push on the same day replaces it.

## Licence

**[AGPL-3.0](LICENSE)**, and section 13 is the operative part: run a modified
panel as a network service and its users get the source of the version you run.
Self-hosting, forking and selling support are fine; withholding your changes
from the people using them is not.

### Origins

This tree started from
[mycelium-mesh/amneziawg-ui](https://github.com/mycelium-mesh/amneziawg-ui),
which is Apache-2.0. The server, the store, the front end, the image build and
the documentation here have since been rewritten or replaced; the changes are
substantial, and the repository as a whole is AGPL-3.0. The upstream licence
text travels with the tree at
[licenses/Apache-2.0.txt](licenses/Apache-2.0.txt), and its notice requirements
still apply to whatever part of this code came from there.

What the image ships besides this repository — amneziawg-go, the AmneziaWG
tools, the Alpine packages and the Go modules — is listed with its version and
licence in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md), and the texts are in
the image under `/usr/share/doc/amneziawg-ui/`.
