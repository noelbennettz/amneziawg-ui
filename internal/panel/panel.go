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

	// qrMaxBytes is the longest payload this route draws. A QR code at medium
	// error correction holds 2953 bytes in its largest version, and a client
	// config that has outgrown that is handed out as a file instead - the page
	// says so, and the route refuses with a clear refusal rather than an
	// unreadable code.
	qrMaxBytes = 2953
)

// Panel is the page, its assets and the dictionary they are drawn in.
type Panel struct {
	assets  fs.FS
	tags    map[string]string // asset file name -> weak validator
	catalog *i18n.Catalog
	nonce   string
	page    *template.Template
}

// New parses the page once. A failure there is a programming error - the
// template is a constant next to this file - so it panics rather than leaving a
// running panel with no way to draw itself.
func New(catalog *i18n.Catalog, nonce string) *Panel {
	assets, err := fs.Sub(assetFiles, "assets")
	if err != nil {
		panic("panel: " + err.Error())
	}

	return &Panel{
		assets:  assets,
		tags:    assetTags(assets),
		catalog: catalog,
		nonce:   nonce,
		page:    template.Must(template.New("page").Parse(pageFile)),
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
		return err
	}

	c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
	// The document carries a script nonce and the language this request asked
	// for: one copy per request, and never a copy in a shared cache.
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.SendString(page.String())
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

	data, err := fs.ReadFile(p.assets, name)
	if err != nil {
		return err
	}
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		c.Set(fiber.HeaderContentType, ct)
	}
	return c.Send(data)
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

	png, err := qrcode.Encode(text, qrcode.Medium, 640)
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

// assetTags hashes every embedded file once, at startup: the validator a
// response carries and the version the page writes come from the same digest.
func assetTags(files fs.FS) map[string]string {
	tags := map[string]string{}

	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return tags
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := fs.ReadFile(files, entry.Name())
		if err != nil {
			continue
		}
		tags[entry.Name()] = assetTag(data)
	}
	return tags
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
