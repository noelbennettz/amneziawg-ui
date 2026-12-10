// Package e2e drives the panel in Chrome through playwright-go and asserts
// against the backend's REST API.
//
// The page is an ordinary document now, so a test says what it means: a
// selector, a click, an expectation. There are no coordinates here - a card that
// grows a row or a table that reorders itself cannot silently send a click
// somewhere else. The tests share one backend and build on each other's state,
// so they run in file order, one at a time; never add t.Parallel.
package e2e

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mxschmitt/playwright-go"
)

const (
	user     = "admin"
	password = "not-the-default-password"

	// viewportWidth and viewportHeight are the desktop the screenshots are taken
	// at, so two runs are comparable.
	viewportWidth  = 1500
	viewportHeight = 950

	// narrowWidth is the phone the compact layout is checked at.
	narrowWidth = 390
)

var (
	baseURL string
	browser playwright.Browser
)

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	baseURL = strings.TrimRight(cmp.Or(os.Getenv("AWG_URL"), "http://localhost:51836"), "/")

	// Only the driver: the tests reuse the Chrome installed on the machine
	// instead of Playwright's own download.
	if err := playwright.Install(&playwright.RunOptions{SkipInstallBrowsers: true}); err != nil {
		fmt.Fprintln(os.Stderr, "install the playwright driver:", err)
		return 1
	}
	pw, err := playwright.Run()
	if err != nil {
		fmt.Fprintln(os.Stderr, "start playwright:", err)
		return 1
	}
	defer pw.Stop()

	browser, err = pw.Chromium.Launch(playwright.BrowserTypeLaunchOptions{Channel: new("chrome")})
	if err != nil {
		fmt.Fprintln(os.Stderr, "launch chrome:", err)
		return 1
	}
	defer browser.Close()

	if err := os.MkdirAll("shots", 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return m.Run()
}

// app is one test's browser page with the panel loaded in it.
type app struct {
	t    *testing.T
	page playwright.Page

	mu     sync.Mutex
	errors []string
}

// newApp opens a fresh browser context - its own cookies and viewport, as
// Playwright Test gives every test.
func newApp(t *testing.T) *app {
	t.Helper()
	return newAppIn(t, viewportWidth, viewportHeight, "en-US")
}

// newPhoneApp opens a phone-sized context: the touch flags are what Chrome reads
// to honour the viewport meta, and the width is what the stylesheet's query sees.
func newPhoneApp(t *testing.T) *app {
	t.Helper()
	ctx, err := browser.NewContext(playwright.BrowserNewContextOptions{
		BaseURL:  new(baseURL),
		Viewport: &playwright.Size{Width: narrowWidth, Height: 844},
		HasTouch: new(true),
		IsMobile: new(true),
		Locale:   new("en-US"),
	})
	must(t, err)
	t.Cleanup(func() { _ = ctx.Close() })
	return wrap(t, ctx)
}

// newAppIn opens a context at another size and language, for the tests that are
// about those two.
func newAppIn(t *testing.T, width, height int, locale string) *app {
	t.Helper()
	ctx, err := browser.NewContext(playwright.BrowserNewContextOptions{
		BaseURL:  new(baseURL),
		Viewport: &playwright.Size{Width: width, Height: height},
		Locale:   new(locale),
	})
	must(t, err)
	t.Cleanup(func() { _ = ctx.Close() })
	return wrap(t, ctx)
}

// wrap makes a page and records anything it throws: a module that fails to load
// or a promise that rejects shows up here and nowhere else.
func wrap(t *testing.T, ctx playwright.BrowserContext) *app {
	page, err := ctx.NewPage()
	must(t, err)

	a := &app{t: t, page: page}
	page.OnPageError(func(err error) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.errors = append(a.errors, err.Error())
	})
	return a
}

// login signs the page in through the form at /login and waits for the panel.
func (a *app) login() {
	a.t.Helper()
	a.submitLogin(user, password)

	err := a.page.WaitForURL(baseURL+"/", playwright.PageWaitForURLOptions{
		WaitUntil: playwright.WaitUntilStateDomcontentloaded,
		Timeout:   new(float64((30 * time.Second).Milliseconds())),
	})
	if err != nil {
		a.t.Fatalf("logging in as %q did not reach the panel: %v", user, err)
	}
	a.waitReady()
}

// submitLogin loads the form, fills it in and presses the button, and leaves the
// outcome to the caller: a wrong pair answers 401 and renders the form again.
func (a *app) submitLogin(name, secret string) {
	a.t.Helper()
	_, err := a.page.Goto("/login", playwright.PageGotoOptions{WaitUntil: playwright.WaitUntilStateDomcontentloaded})
	must(a.t, err)
	must(a.t, a.page.Locator("#username").Fill(name))
	must(a.t, a.page.Locator("#password").Fill(secret))
	must(a.t, a.page.Locator("button[type=submit]").Click())
}

// goto opens a path in the panel and waits for the view to be drawn.
func (a *app) open(path string) {
	a.t.Helper()
	_, err := a.page.Goto(path, playwright.PageGotoOptions{WaitUntil: playwright.WaitUntilStateDomcontentloaded})
	must(a.t, err)
	a.waitReady()
}

// waitReady waits until the shell has drawn a view: the page is no longer busy
// and something that belongs to a view is on screen.
func (a *app) waitReady() {
	a.t.Helper()
	_, err := a.page.WaitForFunction(`() => {
		const main = document.getElementById("main");
		return main && main.getAttribute("aria-busy") === "false" && main.querySelector(".page-head, .empty");
	}`, nil, playwright.PageWaitForFunctionOptions{Timeout: new(float64((30 * time.Second).Milliseconds()))})
	must(a.t, err)
}

// waitFor blocks until a selector matches something visible. It is how a test
// waits for the page to catch up with an action it just took.
func (a *app) waitFor(selector string, timeout time.Duration) {
	a.t.Helper()
	must(a.t, a.page.Locator(selector).First().WaitFor(playwright.LocatorWaitForOptions{
		Timeout: new(float64(timeout.Milliseconds())),
	}))
}

// text is the text of the first match of a selector, failing when there is none.
func (a *app) text(selector string) string {
	a.t.Helper()
	locator := a.page.Locator(selector).First()
	must(a.t, locator.WaitFor(playwright.LocatorWaitForOptions{
		Timeout: new(float64((15 * time.Second).Milliseconds())),
	}))
	value, err := locator.TextContent()
	must(a.t, err)
	return strings.TrimSpace(value)
}

// has reports whether a selector matches anything on the page.
func (a *app) has(selector string) bool {
	a.t.Helper()
	count, err := a.page.Locator(selector).Count()
	must(a.t, err)
	return count > 0
}

// click clicks the first match of a selector, failing when there is none.
func (a *app) click(selector string) {
	a.t.Helper()
	locator := a.page.Locator(selector).First()
	must(a.t, locator.WaitFor(playwright.LocatorWaitForOptions{
		Timeout: new(float64((15 * time.Second).Milliseconds())),
	}))
	must(a.t, locator.Click())
}

// box is where a selector's first match sits on the page, in CSS pixels. A
// slider that is folded away still reports itself as visible, so its position is
// what a test has to look at.
func (a *app) box(selector string) playwright.Rect {
	a.t.Helper()
	box, err := a.page.Locator(selector).First().BoundingBox()
	must(a.t, err)
	return *box
}

// clickMenu clicks the entry of the open menu whose text contains label: a menu
// is a list of sentences, and a test that clicks the third button is a test that
// breaks when the menu grows an entry above it.
func (a *app) clickMenu(label string) {
	a.t.Helper()
	entries := a.page.Locator(".menu button")
	count, err := entries.Count()
	must(a.t, err)
	for i := 0; i < count; i++ {
		text, err := entries.Nth(i).TextContent()
		must(a.t, err)
		if strings.Contains(text, label) {
			must(a.t, entries.Nth(i).Click())
			return
		}
	}
	a.t.Fatalf("no menu entry %q on the page", label)
}

// menuEntries is the label of every entry in the open menu, in order: what a
// test compares against when the question is which actions a list offers.
func (a *app) menuEntries() []string {
	a.t.Helper()
	entries := a.page.Locator(".menu button")
	count, err := entries.Count()
	must(a.t, err)
	out := make([]string, 0, count)
	for i := 0; i < count; i++ {
		text, err := entries.Nth(i).TextContent()
		must(a.t, err)
		out = append(out, strings.TrimSpace(text))
	}
	return out
}

// fill types into the field a selector names.
func (a *app) fill(selector, value string) {
	a.t.Helper()
	locator := a.page.Locator(selector).First()
	must(a.t, locator.WaitFor(playwright.LocatorWaitForOptions{
		Timeout: new(float64((15 * time.Second).Milliseconds())),
	}))
	must(a.t, locator.Fill(value))
}

// shot saves a screenshot of the page to shots/<name>.png.
func (a *app) shot(name string) {
	a.t.Helper()
	_, err := a.page.Screenshot(playwright.PageScreenshotOptions{Path: new("shots/" + name + ".png")})
	must(a.t, err)
}

// noPageErrors fails the test if the page threw anything uncaught.
func (a *app) noPageErrors() {
	a.t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.errors) > 0 {
		a.t.Errorf("uncaught page errors:\n%s", strings.Join(a.errors, "\n"))
	}
}

// must is the short form of "this has to work for the test to mean anything".
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// apiPost sends a JSON body with the same credentials the browser uses, and
// returns the status code.
func apiPost(t *testing.T, path string, payload any) int {
	t.Helper()
	return apiJSON(t, http.MethodPost, path, payload)
}

// apiPut is apiPost with PUT.
func apiPut(t *testing.T, path string, payload any) int {
	t.Helper()
	return apiJSON(t, http.MethodPut, path, payload)
}

func apiJSON(t *testing.T, method, path string, payload any) int {
	t.Helper()
	body, err := json.Marshal(payload)
	must(t, err)
	req, err := http.NewRequest(method, baseURL+path, bytes.NewReader(body))
	must(t, err)
	req.SetBasicAuth(user, password)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	must(t, err)
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

// apiGet returns the body of a GET to the backend, failing on anything but 200.
func apiGet(t *testing.T, path string) []byte {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, baseURL+path, nil)
	must(t, err)
	req.SetBasicAuth(user, password)
	resp, err := http.DefaultClient.Do(req)
	must(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	must(t, err)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s -> %d: %s", path, resp.StatusCode, body)
	}
	return body
}

// getJSON decodes the JSON the backend returns for path into a T.
func getJSON[T any](t *testing.T, path string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(apiGet(t, path), &v); err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	return v
}

// seedServer creates a server through the API and answers its id, so a UI test
// starts from state instead of spending its steps on the form of another test.
//
// Servers need a port and a subnet of their own - the backend refuses two on
// either - and a volume that was not wiped between runs already holds some, so
// this walks a range until one is accepted.
func seedServer(t *testing.T, name string) string {
	t.Helper()
	for attempt := 0; attempt < 200; attempt++ {
		n := int(atomic.AddInt32(&seedPort, 1)) % 200
		status := apiPost(t, "/api/servers", map[string]any{
			"name":       name,
			"port":       52000 + n,
			"subnet":     fmt.Sprintf("10.%d.0.0/24", 40+n),
			"auto_start": false,
		})
		if status == http.StatusOK || status == http.StatusCreated {
			return serverID(t, name)
		}
		if status != http.StatusConflict && status != http.StatusBadRequest {
			t.Fatalf("creating the server %q: %d", name, status)
		}
	}
	t.Fatalf("no free port and subnet for %q after 200 attempts", name)
	return ""
}

// seedPort is the walk above: it starts at a value no default deployment uses
// and moves up until something is free.
var seedPort int32 = 0

// serverID looks a server up by name.
func serverID(t *testing.T, name string) string {
	t.Helper()
	var servers []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(apiGet(t, "/api/servers"), &servers); err != nil {
		t.Fatalf("listing the servers: %v", err)
	}
	for _, server := range servers {
		if server.Name == name {
			return server.ID
		}
	}
	t.Fatalf("server %q is not in the list after it was created", name)
	return ""
}

// freeSubnet picks a /24 no server holds, for a test that creates one through
// the UI and cannot choose the port the dialog would default to.
func freeSubnet(t *testing.T) string {
	t.Helper()
	var servers []struct {
		Subnet string `json:"subnet"`
	}
	if err := json.Unmarshal(apiGet(t, "/api/servers"), &servers); err != nil {
		t.Fatalf("listing the servers: %v", err)
	}
	used := map[string]bool{}
	for _, server := range servers {
		used[server.Subnet] = true
	}
	for n := 240; n > 40; n-- {
		candidate := fmt.Sprintf("10.%d.0.0/24", n)
		if !used[candidate] {
			return candidate
		}
	}
	t.Fatal("every subnet in 10.41.0.0/16 is taken")
	return ""
}

// seedClient adds a client to a server through the API and answers its id.
func seedClient(t *testing.T, serverID, name string, extra map[string]any) string {
	t.Helper()
	body := map[string]any{"name": name}
	for key, value := range extra {
		body[key] = value
	}
	status := apiPost(t, "/api/servers/"+serverID+"/clients", body)
	if status != http.StatusCreated && status != http.StatusOK {
		t.Fatalf("creating the client %q: %d", name, status)
	}

	var clients []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(apiGet(t, "/api/servers/"+serverID+"/clients"), &clients); err != nil {
		t.Fatalf("listing the clients: %v", err)
	}
	for _, client := range clients {
		if client.Name == name {
			return client.ID
		}
	}
	t.Fatalf("client %q is not in the list after it was created", name)
	return ""
}
