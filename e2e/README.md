# Browser tests

End-to-end tests that drive the real panel in Chrome through
[playwright-go](https://github.com/mxschmitt/playwright-go) and assert against
the backend's REST API.

The panel is an ordinary document, so a test says what it means: a selector, a
click, an expectation. Nothing in here carries a coordinate. A card that grows a
row cannot silently send a click somewhere else, and a table that reorders
itself cannot make an assertion pass by accident. Screenshots of the walk land in
`shots/`.

The overview draws the host's public address in its Public address card, and a
test instance running in `network_mode: host` draws the real one. Before a
screenshot of this walk is committed - the README's `screenshot.png` is the
overview - replace that address with one from a documentation range:
`192.0.2.0/24`, `198.51.100.0/24` or `203.0.113.0/24`.

## Authentication

The panel sits behind a login page at `/login`, server-rendered plain HTML. The
helpers log a fresh context in by filling `#username` and `#password` and
pressing the submit button. The REST helpers in `main_test.go` send
`Authorization: Basic` instead, which every route keeps accepting, including
`/api`.

The page is translated according to the request's `Accept-Language`, so every
context states the language it works in (`Locale: en-US`) rather than inheriting
the host's. `TestChinesePanel` opens a `zh-TW` context on purpose and reads the
translated sidebar and heading straight out of the DOM.

## Layout

This directory is its own Go module, so playwright-go stays out of the root
`go.mod`.

- `main_test.go` - `TestMain` installs the Playwright driver and launches Chrome
  once. The helpers give every test a fresh context, log it in, wait for a view
  to be drawn (`waitReady`), and wrap clicks, fills, menus, screenshots and the
  REST calls. `seedServer` and `seedClient` create state through the API, walking
  a port and subnet range until one is free, so a test starts from the state it
  needs instead of spending its steps on another test's form.
- `10_panel_test.go` - the shell: the login landing on the overview, a deep link
  to a server and the back button, an unknown path, the theme surviving a reload,
  signing out, and the phone's folded sidebar.
- `20_servers_test.go` - the workflows: creating a server through the dialog
  (advanced settings included), adding a client and reading its config with the
  QR code, a menu action going through a confirm, the server's own menu, and the
  Clients page's filter and its link back to a server.
- `30_settings_test.go` - notifications saving, the download bundle producing a
  real `.zip`, backup/diagnostics/about rendering, and the panel in Chinese.
- `90_panel_shot_test.go` - the walk that writes every screenshot.

## Running

From the repository root:

```sh
make e2e
```

That is the whole thing. `make e2e` depends on `make e2e-reset`, which recreates
the instance from scratch before every run: it removes the test container and its
volume, rebuilds the image from the working tree, starts it on port 51836, and
waits for `/status` to answer.

The reset is why the suite gets its own container, volume and port rather than
the stack `make run` leaves behind: the tests share one backend and build on each
other's state, so they run in file order, one at a time (never `t.Parallel`), and
expect to start against an instance with no servers configured. Wiping state
before a test run must never discard the servers you are working on.

The instance stays up after the run, so a failed test can be inspected in the
browser at <http://localhost:51836> (admin / not-the-default-password).
`make e2e-down` removes the container and the volume.

Override any of it with the Makefile variables `E2E_PORT`, `E2E_NAME`,
`E2E_VOLUME`, `E2E_IMAGE`, `E2E_URL`, `E2E_TIMEOUT` and `E2E_TEST_TIMEOUT`.

To run the tests against a backend you started yourself, skip the Makefile:

```sh
cd e2e
AWG_URL=http://localhost:54845 go test -count=1 -v .
```

`AWG_URL` defaults to `http://localhost:51836`. Whatever it points at needs
`WEB_UI_USER=admin` and an argon2id hash of `not-the-default-password` in
`WEB_UI_PASSWORD` - that is the password the tests type into the login form
(`make e2e` sets exactly that). It is deliberately not `changeme`: the panel
refuses the old default password at startup.

No Node.js is needed: on the first run `TestMain` installs the Playwright driver
into `~/.cache/ms-playwright` and reuses the Chrome already on the machine. A
machine without Chrome needs one (`google-chrome`, `chromium`, or Playwright's
own download if `SkipInstallBrowsers` is turned off).
