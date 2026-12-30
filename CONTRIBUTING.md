# Contributing

Bug reports, documentation fixes and patches are welcome. This is a one-person
project maintained alongside a full-time job, so a review may take a few days;
the pull request queue is the only queue.

## Before you write code

Open an issue for anything larger than a documentation fix or an obvious bug.
The bug form asks for the build identity (`/api/version`), the compose file, the
iptables check and the first step that failed; without those a report cannot be
reproduced.
The panel is kept small. A feature that adds a runtime, a service or a
JavaScript build step does not fit the project; raise it in an issue before
writing the patch.

Security issues do not belong in an issue or a pull request: [SECURITY.md](SECURITY.md)
says where to send them.

## Development environment

Go (the version in `go.mod`), Docker with Compose, and nothing else. The panel
is embedded in the binary with `go:embed`; there is no Node.js, no npm and no
bundler.

```sh
make build        # the server binary, panel included
make run          # build the image from source and run it (docker compose)
make vet          # go vet over both Go modules
make e2e          # rebuild a clean test instance and run the browser tests
go test ./...     # the backend tests; there is no make target for them
make help         # every target, with its description
```

`go test ./...` in the repository root runs the backend tests; the packages
under `internal/` contain most of them. Read `AGENTS.md` before moving code
between packages; it describes the layout and which package owns what.

The browser tests in `e2e/` are their own module and drive the real panel
through playwright-go; `make e2e` provisions the container they need, so Docker
has to be running. They are the only place a UI change is verified against a
rendered page; a moved control fails them.

## Commit messages

English, imperative subject line, and a body that explains *why* the change is
needed; the diff already shows what changed. One logical change per commit; a
fix and its test belong together.

## Sign-off (DCO)

Every commit has to carry a `Signed-off-by` trailer. It is the
[Developer Certificate of Origin](https://developercertificate.org/) — the
statement that you wrote the patch, or have the right to submit it under the
project's licence ([AGPL-3.0](LICENSE)). `git commit -s` adds the trailer from
your git identity:

```
Signed-off-by: Your Name <you@example.com>
```

The name and address have to be your real ones and match the commit's author
or committer address. Do not sign off somebody else's work, and do not add the
trailer to a commit whose authorship is not yours.

The `DCO` workflow (`.github/workflows/dco.yml`) checks every commit in a pull
request and skips merge commits and bot commits, which cannot sign anything.
Fixing a missing trailer takes one command on the branch:

```sh
git commit -s --amend          # the newest commit
git rebase --signoff HEAD~3    # the last three, keeping their contents
git push --force-with-lease
```

## Continuous integration

Five workflows: `docker.yml` (a push to `main` or a manual run: the unit tests,
image build and push, signing, SBOM), `e2e.yml` (pushes and
pull requests: the browser suite), `licences.yml` (the same), `lint.yml` (changes
under `.github/` only: actionlint) and `dco.yml` (pull requests only). Every
one of them keeps only its own three newest runs: a `prune-runs-before` job at
the top of `jobs:` and a `prune-runs-after` job after the main jobs (`if:
always()`) call `scripts/prune-runs.sh 3`, which also deletes the logs and
artifacts of the removed runs. Both authenticate with the automatic
`github.token` under a job-level `permissions: actions: write` +
`contents: read`; keep it that way. A pull request from a fork gets a read-only
token; the script warns and exits successfully there instead of failing the
check. Keep the action pins: every `uses:` is a full commit SHA, maintained by
`.github/dependabot.yml`.

## Pull requests

- Branch from `main` and keep the branch rebased on it; the project squash-merges,
  so the pull request is the unit of change and its commits arrive as one on
  `main`.
- Say what behaviour changes, which commands you ran, and what the output was.
  Name any tests and lint that were not run.
- New user-visible text in the panel goes into every file under
  `internal/i18n/translation/` and, for the login page, into
  `internal/auth/i18n.go` — the two lists are the same six languages, and both
  have a test that fails when they drift.
- `README.md` and `DOCS.md` are English. A behaviour change that an operator can
  see belongs in `DOCS.md`, not only in the commit message.
- No telemetry, no outbound requests and no assets fetched at runtime: the panel
  has to work on a host with no route to the internet.

## Licence

By contributing you agree that your contribution is licensed under the
[GNU AGPL-3.0](LICENSE), the same licence as the rest of the project.
