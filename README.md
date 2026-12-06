# AmneziaWG Web UI — a self-hosted admin panel for AmneziaWG VPN in Docker

> This tree documents the current `main`, which is what `latest` and the dated
> image tags point at. There are no numbered releases, so there is no
> per-version documentation; each image records the commit it was built from —
> see [docs/versions/](docs/versions/README.md).

[![Container image](https://img.shields.io/badge/ghcr.io-amneziawg--ui-blue?logo=github)](https://github.com/noelbennettz/amneziawg-ui/pkgs/container/amneziawg-ui)
[![Website](https://img.shields.io/badge/website-noelbennettz.github.io%2Famneziawg--ui-5b7cff)](https://noelbennettz.github.io/amneziawg-ui/)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)
[![AmneziaWG](https://img.shields.io/badge/AmneziaWG-3.1-blue)](DOCS.md#amneziawg-31--the-essentials)
[![License](https://img.shields.io/badge/license-AGPL--3.0-blue)](LICENSE)

**AmneziaWG Web UI** is a web panel for **AmneziaWG**, the obfuscated fork of
WireGuard that gets past DPI blocks on VPN traffic. One container holds the
panel and the VPN servers it manages: create servers, add clients, hand out a
`.conf` file, a QR code or a `vpn://` link for the AmneziaVPN app, and watch
traffic and handshakes in the browser. A server from somewhere else comes in by
pasting its `.conf`, keys and obfuscation parameters included, so the clients it
already has keep working. A client can carry an expiry and a
traffic allowance, and either one suspends it without anyone watching. It is a
single Go binary with a WebAssembly front end, about 41 MB, no Node.js, nginx or
supervisor, licensed AGPL-3.0. AmneziaWG 3.1 (header protection, random
trailers, cookies disabled) is on for every server, with nothing to configure by
hand.

<p align="center">
  <img src="screenshot.png" alt="AmneziaWG Web UI: the VPN traffic card, the create-server form, and a server card whose client list shows a client near its traffic limit and one expiring tomorrow, under a count of the clients that need attention"/>
</p>

## Requirements

- A Linux host with Docker Engine and Docker Compose **2.24 or newer** (the compose files use `env_file.required` and `!reset`).
- A public IPv4 and/or IPv6 address. IPv6 per server is optional, but a bridge network gives clients an IPv6 tunnel without IPv6 egress — see [DOCS.md](DOCS.md#ipv6-and-nat6).
- Host ports `54845/tcp` (panel) and `54844/udp` (the first VPN server), or your own values.
- `/dev/net/tun` on the host. The tunnel runs in user space (`amneziawg-go`), so no kernel module and no `SYS_MODULE`.

## Quick start

```bash
git clone https://github.com/noelbennettz/amneziawg-ui.git
cd amneziawg-ui
docker compose up -d
docker compose logs app | grep -A3 'first start'   # the one-time setup link
```

`docker compose up -d` pulls `ghcr.io/noelbennettz/amneziawg-ui:latest` and
starts it. The first start has no admin password: it prints a one-time link to
`/setup` in the log — the line naming `/setup?token=…` — and nothing else opens
until a password is set. Open `http://<server-ip>:54845/setup?token=…`, choose
one (12 characters or more), sign in as `admin` with it, then **Create server →
Add client** and take the `.conf`, the QR code or the `vpn://` link. Update
with `docker compose pull && docker compose up -d`.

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
  **Create server → Add client** gives a `.conf`, a QR code and a `vpn://` link.
  A client that imports one shows a handshake and traffic in the panel within
  a few seconds.

> [!IMPORTANT]
> The setup link works **once**, for an hour, and a restart of the container
> prints a new one — the log is the only place it appears. Only the argon2id
> hash of the password you choose is stored, in `admin.hash` on the config
> volume; the password itself is never written anywhere. Lose it and the fix is
> `docker compose exec app api reset-password`, which writes a new one and
> prints it.

### Set your own password

The panel reads `WEB_UI_PASSWORD` and uses it instead of the stored hash. The
variable holds a hash, never the password; the image produces one for you:

```bash
printf '%s' 'your-password' | docker run --rm -i ghcr.io/noelbennettz/amneziawg-ui:latest api hash-password
```

Paste the result into `.env` or into the compose file as `WEB_UI_PASSWORD`,
writing every `$` of the hash as `$$`: compose reads `$` as the start of a
variable in both files. Then `docker compose up -d`. Changing the password ends
every session the panel had issued.

To replace the password without leaving the container, use
`docker compose exec app api reset-password`: it writes a new hash to
`/etc/amnezia/admin.hash`, prints the password once, ends every session, and the
running panel adopts it within a second — no restart, unless
`WEB_UI_PASSWORD` is set, in which case the variable still wins and has to be
removed first. A first run that nobody finished is the same command: the pending
setup link stops mattering once `reset-password` has written a hash.

Removing it later: `docker compose down` stops the container and keeps the
`/etc/amnezia` volume; `docker compose down -v` deletes that volume — every
server, client and key — and cannot be undone. [DOCS.md](DOCS.md#removing-it)
lists what each command leaves behind.

The container terminates TLS itself when asked. Set `WEB_UI_TLS_MODE=acme` with
`WEB_UI_TLS_DOMAIN=vpn.example.com` and it obtains and renews a Let's Encrypt
certificate over TLS-ALPN-01 on its own port (no port 80, no proxy), or
`WEB_UI_TLS_MODE=cert` with `WEB_UI_TLS_CERT`/`WEB_UI_TLS_KEY` for a certificate
you already have; a renewal is picked up without a restart. Off by default, and
then restrict port `54845` with a firewall or put a TLS proxy in front of it.
The [FAQ](DOCS.md#do-i-need-https-and-how-do-i-enable-it) has both routes and
the two proxy settings that matter.

## Documentation

| Document | Contents |
| --- | --- |
| [DOCS.md](DOCS.md) | Features, AmneziaWG 3.1 parameters, IPv6 and NAT6, REST API, environment variables, compose variants, building from source, profiling, logs, backup and restore, security details, FAQ |
| [SECURITY.md](SECURITY.md) | What the panel assumes, what it does not protect against |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Development environment, commit messages, the DCO sign-off every commit needs |
| [docs/versions/](docs/versions/README.md) | What a version means here: there are no numbered releases, and which commit a build came from is in `/api/version` and the image labels |
| [Project site](https://noelbennettz.github.io/amneziawg-ui/) | English and Traditional Chinese pages, hosted in the [`noelbennettz.github.io`](https://github.com/noelbennettz/noelbennettz.github.io) repository under `docs/amneziawg-ui/` |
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
