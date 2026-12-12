package panel

import (
	"bytes"
	"io"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/i18n"
)

// testPanel is the panel over the dictionaries this repository ships, so a test
// fails when a file does not parse, a key is not there, or the page stops being
// answered in the language it asked for.
func testPanel(t *testing.T) *Panel {
	t.Helper()

	catalog, err := i18n.Shipped()
	if err != nil {
		t.Fatalf("loading the shipped dictionaries: %v", err)
	}
	return New(catalog, "nonce-value")
}

// fetch runs one request against the panel's routes.
func fetch(t *testing.T, p *Panel, target string, headers map[string]string) (int, string, []byte) {
	t.Helper()

	app := fiber.New()
	p.Register(app)

	req := httptest.NewRequest("GET", target, nil)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("%s: %v", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s: reading the body: %v", target, err)
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), body
}

// The page is answered in the language the browser asked for, and it says so in
// its lang attribute, in the two labels it draws itself, and in the dictionary
// the renderer reads.
func TestPageSpeaksTheBrowsersLanguage(t *testing.T) {
	p := testPanel(t)

	cases := []struct {
		header   string
		lang     string
		settings string
		signOut  string
	}{
		{"en-US,en;q=0.9", "en", `aria-label="Toggle theme"`, `>Sign out</span>`},
		{"ru-RU,ru;q=0.9", "ru", `aria-label="Сменить тему"`, `>Выйти</span>`},
		{"zh-TW,zh;q=0.9", "zh-TW", `aria-label="切換主題"`, `>登出</span>`},
	}
	for _, c := range cases {
		status, contentType, body := fetch(t, p, Path, map[string]string{"Accept-Language": c.header})
		if status != 200 {
			t.Fatalf("Accept-Language %q: status %d", c.header, status)
		}
		if !strings.Contains(contentType, "text/html") {
			t.Errorf("Accept-Language %q: content type %q", c.header, contentType)
		}

		page := string(body)
		for _, want := range []string{`lang="` + c.lang + `"`, c.settings, c.signOut} {
			if !strings.Contains(page, want) {
				t.Errorf("Accept-Language %q: the page does not contain %q", c.header, want)
			}
		}
	}
}

// The dictionary, the nonce and the asset versions: the three things the document
// hands the renderer and the policy on the way in.
func TestPageCarriesItsDictionaryAndNonce(t *testing.T) {
	p := testPanel(t)

	_, _, body := fetch(t, p, Path, map[string]string{"Accept-Language": "ru"})
	page := string(body)

	if !strings.Contains(page, `id="dict" nonce="nonce-value"`) {
		t.Error("the dictionary block does not carry the nonce")
	}
	if !strings.Contains(page, `nonce="nonce-value"`) || !strings.Contains(page, `<script type="module"`) {
		t.Error("the module script does not carry the nonce")
	}
	// A sentence from the dictionary, in the language that was asked for: the
	// renderer draws every card from this block.
	if !strings.Contains(page, "Сервер") {
		t.Error("the dictionary in the page is not the Russian one")
	}
	// No action of the page's own template is left behind. The dictionary's
	// keys are English sentences that carry {{.Name}}-style placeholders of
	// their own, so the check is for this template's actions, not for braces.
	for _, action := range []string{"{{.Lang}}", "{{.Dict}}", "{{.CSS}}", "{{.JS}}", "{{.Icon}}", "{{.Menu}}", "{{.Theme}}", "{{.Skip}}", "{{.Nav}}", "{{.SignOut}}", "{{.Nonce}}"} {
		if strings.Contains(page, action) {
			t.Errorf("the page still carries %s", action)
		}
	}

	versioned := regexp.MustCompile(`/panel/static/app\.css\?v=[0-9a-f]{16}`)
	if !versioned.MatchString(page) {
		t.Error("the stylesheet URL carries no version")
	}
	if !regexp.MustCompile(`/panel/static/app\.js\?v=[0-9a-f]{16}`).MatchString(page) {
		t.Error("the script URL carries no version")
	}
}

// An asset named with the version it has is answered as immutable; a bare name is
// answered with an ETag a browser can revalidate against.
func TestAssetsAreCachedByTheirVersion(t *testing.T) {
	p := testPanel(t)

	status, contentType, body := fetch(t, p, staticPath+"/app.css", nil)
	if status != 200 {
		t.Fatalf("status %d", status)
	}
	if !strings.Contains(contentType, "text/css") {
		t.Errorf("content type %q", contentType)
	}
	if len(body) == 0 {
		t.Error("the stylesheet is empty")
	}

	versioned := staticPath + "/app.css?v=" + frontendVersion(p, "app.css")
	app := fiber.New()
	p.Register(app)
	req := httptest.NewRequest("GET", versioned, nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if got := resp.Header.Get("Cache-Control"); !strings.Contains(got, "immutable") {
		t.Errorf("a versioned asset is answered with %q", got)
	}

	if status, _, _ := fetch(t, p, staticPath+"/nope.css", nil); status != 404 {
		t.Errorf("an unknown asset answered %d", status)
	}
}

// The QR route draws a payload the page already holds. It is a renderer, so the
// only thing it has to refuse is a payload no QR code can carry.
func TestQRDrawsARefusalBeyondTheFormat(t *testing.T) {
	p := testPanel(t)

	status, contentType, body := fetch(t, p, qrPath+"?data=hello", nil)
	if status != 200 {
		t.Fatalf("status %d", status)
	}
	if contentType != "image/png" {
		t.Errorf("content type %q", contentType)
	}
	if !bytes.HasPrefix(body, []byte("\x89PNG\r\n\x1a\n")) {
		t.Error("the answer is not a PNG")
	}

	if status, _, _ := fetch(t, p, qrPath+"?data="+strings.Repeat("a", qrMaxBytes+1), nil); status != 413 {
		t.Errorf("an oversized payload answered %d", status)
	}
	if status, _, _ := fetch(t, p, qrPath, nil); status != 400 {
		t.Errorf("a missing payload answered %d", status)
	}
}

// The cap the page checks against is the one the format actually holds. Medium
// error correction stops at 2331 bytes, so drawing a 2953-byte payload at it
// answered 400 for a config the page had been told fits - the browser showed a
// broken image instead of a code.
func TestQRDrawsTheFullPayloadRange(t *testing.T) {
	p := testPanel(t)

	for _, size := range []int{2331, 2332, qrMaxBytes} {
		status, contentType, body := fetch(t, p, qrPath+"?data="+strings.Repeat("a", size), nil)
		if status != 200 {
			t.Errorf("a %d-byte payload answered %d", size, status)
			continue
		}
		if contentType != "image/png" {
			t.Errorf("a %d-byte payload answered %q", size, contentType)
		}
		if !bytes.HasPrefix(body, []byte("\x89PNG\r\n\x1a\n")) {
			t.Errorf("the answer to a %d-byte payload is not a PNG", size)
		}
	}
}

// The document is rendered once per language and reused afterwards: the same
// language answers the same bytes, and a different one answers a different
// document. Nothing about a page depends on the request beyond its language.
func TestTheDocumentIsBuiltOncePerLanguage(t *testing.T) {
	p := testPanel(t)

	english := func() string {
		_, _, body := fetch(t, p, Path, map[string]string{"Accept-Language": "en-US,en;q=0.9"})
		return string(body)
	}
	first, second := english(), english()
	if first != second {
		t.Error("two requests in the same language answered different bytes")
	}

	_, _, russian := fetch(t, p, Path, map[string]string{"Accept-Language": "ru-RU,ru;q=0.9"})
	if string(russian) == first {
		t.Error("Russian and English answered the same document")
	}
	if !strings.Contains(string(russian), `lang="ru"`) {
		t.Error("the Russian document does not declare its language")
	}
}

// frontendVersion is the "?v=" the page would write for an asset, read back out
// of the tags the panel computed.
func frontendVersion(p *Panel, name string) string {
	tag := p.tags[name]
	return tag[strings.LastIndex(tag, `"`)-16 : strings.LastIndex(tag, `"`)]
}
