// Package panel is the panel as a browser sees it: one HTML document a session
// opens, the stylesheet and the renderer beside it, and the QR code a client's
// config is drawn as.
//
// It replaces a WebAssembly bundle that painted the page into a canvas. The
// page here is an ordinary document - selectable text, real form controls, a
// URL, the browser's own find and translate - and the renderer beside it talks
// to the REST API that was already there, so nothing about the backend's shape
// changed with it.
package panel

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"mime"
	"path"
	"strings"
	"sync"

	"github.com/gofiber/fiber/v3"
	qrcode "github.com/skip2/go-qrcode"

	"amneziawg-web-ui/internal/i18n"
)

//go:embed page.html
var pageFile string

//go:embed assets
var assetFiles embed.FS

const (
	// Path is where the page is served. The page and everything it loads sit
	// under it, behind the same login as the API.
	Path = "/panel"

	staticPath = Path + "/static"
	qrPath     = Path + "/qr.png"

	// qrMaxBytes is the longest payload this route draws: 2953 bytes is what
	// a QR code holds in byte mode at the lowest error correction, in its
	// largest version. A client config that has outgrown that is handed out
	// as a file instead - the page says so, and the route refuses with a
	// clear refusal rather than a broken image.
	qrMaxBytes = 2953
)

// Panel is the page, its assets and the dictionary they are drawn in.
type Panel struct {
	tags    map[string]string // asset file name -> weak validator
	files   map[string][]byte // asset file name -> its bytes, read once
	catalog *i18n.Catalog
	nonce   string
	page    *template.Template

	// pages is the document itself, built per language on first use. The
	// dictionary, the nonce and the asset versions are fixed for the life of
	// the process, so the language is the only thing a request chooses: without
	// this every navigation re-merges 345 dictionary entries into a map,
	// marshals them and executes the template again.
	pageMu sync.RWMutex
	pages  map[string]string
}

// New parses the page once. A failure there is a programming error - the
// template is a constant next to this file - so it panics rather than leaving a
// running panel with no way to draw itself.
func New(catalog *i18n.Catalog, nonce string) *Panel {
	assets, err := fs.Sub(assetFiles, "assets")
	if err != nil {
		panic("panel: " + err.Error())
	}

	tags, files := loadAssets(assets)
	return &Panel{
		tags:    tags,
		files:   files,
		catalog: catalog,
		nonce:   nonce,
		page:    template.Must(template.New("page").Parse(pageFile)),
		pages:   map[string]string{},
	}
}

// Register attaches the page, its assets and the QR route. It goes with the
// other page routes, before the frontend's catch-all.
//
// The view paths under the page - "servers", "servers/<id>", "clients" and the
// settings pages - answer with the same document: the route is the shell's, and
// the renderer decides what to draw from the path. That is what makes a view a
// link an operator can send to somebody.
func (p *Panel) Register(app *fiber.App) {
	app.Get("/", p.showPage)
	app.Get(Path, p.showPage)
	app.Get(Path+"/", p.showPage)
	app.Get(staticPath+"/*", p.showAsset)
	app.Get(qrPath, p.showQR)
	app.Get(Path+"/*", p.showPage)
}

// pageData is what the document is rendered from.
type pageData struct {
	// Lang is the language the request asked for, and what the document
	// declares in <html lang="...">.
	Lang string
	// Dict is the whole dictionary in that language, as JSON for the renderer.
	// It is escaped by encoding/json, so a sentence carrying "</script>"
	// cannot close the block it sits in.
	Dict template.JS
	// Nonce is what the page's inline block carries, and the same value the
	// response's policy names.
	Nonce string
	// CSS, JS and Icon are the asset URLs, each carrying the version of the
	// bytes behind it.
	CSS, JS, Icon string
	// Skip, Nav, Menu, Theme and SignOut are the words the document itself
	// carries. They are translated here rather than by the renderer: they are on
	// screen before it has run.
	Skip, Nav, Menu, Theme, SignOut string
}

// showPage answers the document in the language the browser asked for.
func (p *Panel) showPage(c fiber.Ctx) error {
	lang := p.catalog.Resolve(c.Get(fiber.HeaderAcceptLanguage))

	page, err := p.document(lang)
	if err != nil {
		return err
	}

	c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
	// The document carries a script nonce and the language this request asked
	// for: one copy per request, and never a copy in a shared cache.
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.SendString(page)
}

// document renders the page for one language, once. Everything it is drawn
// from - the dictionary, the nonce, the three asset versions and its own five
// labels - is fixed when the process starts, so a second request for the same
// language would produce the same bytes.
func (p *Panel) document(lang string) (string, error) {
	p.pageMu.RLock()
	cached, ok := p.pages[lang]
	p.pageMu.RUnlock()
	if ok {
		return cached, nil
	}

	dict, err := json.Marshal(p.catalog.Dict(lang))
	if err != nil {
		// The dictionary comes from disk and holds only strings; a failure
		// here is a file somebody has to look at, and an empty dictionary
		// still draws the page with the source sentences in it.
		dict = []byte("{}")
	}

	data := pageData{
		Lang:    lang,
		Dict:    template.JS(dict), //nolint:gosec // encoding/json escaped every <, > and &
		Nonce:   p.nonce,
		CSS:     p.assetURL("app.css"),
		JS:      p.assetURL("app.js"),
		Icon:    p.assetURL("icon.png"),
		Skip:    p.catalog.T(lang, "Skip to the panel", nil),
		Nav:     p.catalog.T(lang, "Navigation", nil),
		Menu:    p.catalog.T(lang, "Menu", nil),
		Theme:   p.catalog.T(lang, "Toggle theme", nil),
		SignOut: p.catalog.T(lang, "Sign out", nil),
	}

	var page strings.Builder
	if err := p.page.Execute(&page, data); err != nil {
		return "", err
	}
	built := page.String()

	p.pageMu.Lock()
	p.pages[lang] = built
	p.pageMu.Unlock()
	return built, nil
}

// showAsset answers one file of the renderer. The URL the page wrote carries the
// version when it knows it, and that answer is immutable for a year; a bare name
// is answered with no-cache and an ETag, so a browser asks again and an upgrade
// arrives without a hard reload.
func (p *Panel) showAsset(c fiber.Ctx) error {
	name := strings.TrimPrefix(c.Path(), staticPath+"/")
	tag, known := p.tags[name]
	if !known {
		return fiber.NewError(fiber.StatusNotFound, "no such asset")
	}
	if c.Method() != fiber.MethodGet && c.Method() != fiber.MethodHead {
		return fiber.NewError(fiber.StatusMethodNotAllowed, "GET only")
	}

	if version := c.Query("v"); version != "" && version == versionOf(tag) {
		c.Set(fiber.HeaderCacheControl, "public, max-age=31536000, immutable")
	} else {
		c.Set(fiber.HeaderCacheControl, "no-cache")
	}
	c.Set(fiber.HeaderETag, tag)
	if etagMatches(c.Get(fiber.HeaderIfNoneMatch), tag) {
		return c.SendStatus(fiber.StatusNotModified)
	}

	// The bytes were read once at startup, so a response sends the same
	// immutable slice rather than a fresh copy of the file.
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		c.Set(fiber.HeaderContentType, ct)
	}
	return c.Send(p.files[name])
}

// showQR draws a payload - a client's config - as a QR code. The page already
// holds the text it asks to be drawn, so the route is a renderer and not a
// second way to read a config: it takes the text, draws it, and keeps nothing.
func (p *Panel) showQR(c fiber.Ctx) error {
	text := c.Query("data")
	if text == "" {
		return fiber.NewError(fiber.StatusBadRequest, "data is required")
	}
	if len(text) > qrMaxBytes {
		return fiber.NewError(fiber.StatusRequestEntityTooLarge,
			fmt.Sprintf("data is %d bytes, a QR code holds %d", len(text), qrMaxBytes))
	}

	// Medium error correction holds 2331 bytes, not the 2953 the largest
	// version reaches at Low: a full-size client config outgrows it, and
	// encoding at Medium then answers 400 for a payload the page was told
	// fits, which the browser draws as a broken image. The fallback keeps the
	// stronger level for every config that fits it and still draws the rest.
	png, err := qrcode.Encode(text, qrcode.Medium, 640)
	if err != nil {
		png, err = qrcode.Encode(text, qrcode.Low, 640)
	}
	if err != nil {
		return fiber.NewError(fiber.StatusBadRequest, err.Error())
	}

	c.Set(fiber.HeaderContentType, "image/png")
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.Send(png)
}

// assetTag is the validator an asset is served with: the digest of its bytes,
// short enough to sit in a header and unique enough to name a build. It is weak
// in the HTTP sense - the same content always answers the same tag - which is
// what lets a browser revalidate instead of downloading again.
func assetTag(data []byte) string {
	sum := sha256.Sum256(data)
	return `W/"` + hex.EncodeToString(sum[:8]) + `"`
}

// versionOf is the value of "?v=" that names an asset: the digest inside the
// weak tag, without the W/"..." wrapper.
func versionOf(tag string) string {
	return strings.TrimSuffix(strings.TrimPrefix(tag, `W/"`), `"`)
}

// assetURL is how the document names an asset: the path, and the version of the
// bytes behind it.
func (p *Panel) assetURL(name string) string {
	return staticPath + "/" + name + "?v=" + versionOf(p.tags[name])
}

// loadAssets reads every embedded file once, at startup: the validator a
// response carries and the version the page writes come from the same digest,
// and the bytes are kept so a response sends them rather than copying the file.
func loadAssets(files fs.FS) (map[string]string, map[string][]byte) {
	tags := map[string]string{}
	data := map[string][]byte{}

	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return tags, data
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		content, err := fs.ReadFile(files, entry.Name())
		if err != nil {
			continue
		}
		tags[entry.Name()] = assetTag(content)
		data[entry.Name()] = content
	}
	return tags, data
}

// etagMatches reports whether an If-None-Match header covers tag. The weak
// marker is not part of the comparison, and "*" matches everything.
func etagMatches(header, tag string) bool {
	tag = strings.TrimPrefix(tag, "W/")
	for candidate := range strings.SplitSeq(header, ",") {
		candidate = strings.TrimPrefix(strings.TrimSpace(candidate), "W/")
		if candidate == "*" || candidate == tag {
			return true
		}
	}
	return false
}
