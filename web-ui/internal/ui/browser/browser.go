//go:build js && wasm

// Package browser is the UI's whole view of the page: where the app was
// served from, how to open a link, write the clipboard and hand the viewer a
// file, plus the page-level setup a wasm build needs before the first frame
// (Install: viewport, touch, wheel, keyboard, clipboard and repaint - see
// install.go). Nothing else in the UI touches syscall/js.
package browser

import (
	"encoding/base64"
	"strings"
	"syscall/js"
)

// The browser is the only supported target: the UI always runs inside the
// page served by the Go backend it talks to. See unsupported.go for
// the stubs that keep a native toolchain able to type-check this package.

// Origin is the origin the app was served from, so every API call stays
// same-origin and the browser attaches the session cookie it was given at the
// login page to each of them.
func Origin() string {
	return js.Global().Get("location").Get("origin").String()
}

// Visible reports whether the page is in front of the user.
//
// A hidden tab keeps running its timers - throttled by the browser, but
// running - and for this panel every poll behind a timer is a set of awg
// commands on the server for a page nobody is looking at. The polling loops
// skip a round while this is false, and the wait between rounds returns early
// when it becomes true again.
func Visible() bool {
	return js.Global().Get("document").Get("visibilityState").String() != "hidden"
}

// Visibility is the channel WaitForVisible reads: it is closed the moment the
// page is in front of the user again, and every caller waiting on it wakes at
// once. The polling loops select on it against their own timer, which is how a
// round that is parked comes back as soon as the tab does.
func Visibility() <-chan struct{} {
	return pageVisibility.wait()
}

// WaitForVisible parks the caller until the page is visible again, and returns
// at once if it already is.
//
// The channel is taken before the check: a wake-up that lands in between closes
// the one this caller holds instead of being lost, and the check covers the
// transition that already happened. Off the browser there is nothing to wait
// for - the window is always in front - see unsupported.go.
func WaitForVisible() {
	wake := pageVisibility.wait()
	if Visible() {
		return
	}
	<-wake
}

// CSRFToken is the double-submit token the panel handed the browser in a
// cookie. The page is the only place it can be read - a cookie another site
// cannot read is one another site cannot echo - so every write sends it back
// in a header the server compares against that cookie.
func CSRFToken() string {
	const name = "awg_csrf"
	for part := range strings.SplitSeq(js.Global().Get("document").Get("cookie").String(), ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && key == name {
			return value
		}
	}
	return ""
}

// CSPNonce is the nonce the page was served with, read from the meta tag the
// server writes into it. The wasm bundle injects a style and a couple of
// scripts of its own once it starts, and a policy that allows exactly one
// inline script needs those to be named as well; the page is where both sides
// agree on the value.
func CSPNonce() string {
	meta := js.Global().Get("document").Call("querySelector", `meta[name="csp-nonce"]`)
	if !meta.Truthy() {
		return ""
	}
	return meta.Call("getAttribute", "content").String()
}

// AssetPath is the path to fetch for path: the one the page published when it
// carries the asset's version - "/font/NotoSansSC-Regular.otf?v=<hash>" - and
// path itself when it names none, as the page "fyne package" writes and a
// development build do.
//
// The server answers a versioned path with a year-long immutable cache, because
// the bytes behind it cannot change without the URL changing. Without the
// version a CJK browser would revalidate 15 MB of faces on every page load,
// which is what this exists to avoid; see internal/frontend.
func AssetPath(path string) string {
	metas := js.Global().Get("document").Call("querySelectorAll", `meta[name="asset-version"]`)
	for i := 0; i < metas.Length(); i++ {
		content := metas.Index(i).Call("getAttribute", "content").String()
		if strings.HasPrefix(content, path+"?") {
			return content
		}
	}
	return path
}

// OpenURL asks the browser to follow a link in a new tab. Used for the
// download endpoints, which reply with a Content-Disposition header.
func OpenURL(url string) {
	js.Global().Call("open", url, "_blank")
}

// Navigate sends the whole document to url.
//
// It is how the page leaves itself: logging out follows /logout, the backend
// clears the session cookie and answers with the login page, and the browser
// replaces what is on screen. A new tab - what OpenURL does - would be wrong
// here, because the tab that would be left behind is the logged-in one.
func Navigate(url string) {
	js.Global().Get("location").Set("href", url)
}

// CopyText puts text on the system clipboard and reports through done whether
// that worked.
//
// Fyne's own Clipboard() is unusable here: on wasm it reaches straight into
// navigator.clipboard, which the browser only exposes in a secure context. A
// panel served over plain HTTP on a LAN address is not one, so the property is
// undefined there and the call panics the whole application instead of
// failing. Hence the direct implementation, with the legacy execCommand path
// as the fallback for exactly that case.
func CopyText(text string, done func(ok bool)) {
	clipboard := js.Global().Get("navigator").Get("clipboard")
	if !clipboard.Truthy() || !clipboard.Get("writeText").Truthy() {
		done(copyViaTextArea(text))
		return
	}

	promise := clipboard.Call("writeText", text)
	if !promise.Truthy() || !promise.Get("then").Truthy() {
		done(true)
		return
	}

	// Writing can still be refused - the page may have lost the user
	// activation the browser wants to see - so the text area is the second
	// chance rather than an alternative.
	var onDone, onFail js.Func
	release := func() {
		onDone.Release()
		onFail.Release()
	}
	onDone = js.FuncOf(func(js.Value, []js.Value) any {
		defer release()
		done(true)
		return nil
	})
	onFail = js.FuncOf(func(js.Value, []js.Value) any {
		defer release()
		done(copyViaTextArea(text))
		return nil
	})

	// Two handlers on one "then" rather than a trailing "catch": exactly one
	// of them ever runs, so releasing both from either is safe.
	promise.Call("then", onDone, onFail)
}

// copyViaTextArea copies through a throwaway off-screen text area, the only
// route left when the asynchronous Clipboard API is missing or refuses.
func copyViaTextArea(text string) bool {
	doc := js.Global().Get("document")
	if !doc.Get("execCommand").Truthy() {
		return false
	}

	area := doc.Call("createElement", "textarea")
	area.Set("value", text)

	// Off-screen but not hidden: a display:none or visibility:hidden element
	// has no selection for the copy command to pick up.
	style := area.Get("style")
	style.Set("position", "fixed")
	style.Set("top", "0")
	style.Set("left", "0")
	style.Set("opacity", "0")

	body := doc.Get("body")
	body.Call("appendChild", area)
	area.Call("focus")
	area.Call("select")
	copied := doc.Call("execCommand", "copy").Truthy()
	body.Call("removeChild", area)

	return copied
}

// SaveBytes hands the viewer a generated file (the QR code image, a download
// bundle, a backup) by clicking a synthetic anchor carrying a data: URL.
//
// A data: URL rather than a blob: the page's CSP allows the one and would need
// a second directive for the other, and a backup is far smaller than the point
// where base64 inflating it matters.
func SaveBytes(name, mime string, data []byte) {
	doc := js.Global().Get("document")
	anchor := doc.Call("createElement", "a")
	anchor.Set("href", "data:"+mime+";base64,"+base64.StdEncoding.EncodeToString(data))
	anchor.Set("download", name)
	doc.Get("body").Call("appendChild", anchor)
	anchor.Call("click")
	doc.Get("body").Call("removeChild", anchor)
}

// PickFile opens the browser's file chooser and hands back what was chosen.
// ok is false when the chooser was dismissed.
//
// A WebAssembly page has no filesystem, so a restore cannot ask fyne for a
// file: it has to read one the way a web form would, through an input element
// and a FileReader.
func PickFile(accept string, done func(name string, data []byte, ok bool)) {
	doc := js.Global().Get("document")
	body := doc.Get("body")

	input := doc.Call("createElement", "input")
	input.Set("type", "file")
	if accept != "" {
		input.Set("accept", accept)
	}
	input.Get("style").Set("display", "none")

	var onChosen js.Func
	onChosen = js.FuncOf(func(js.Value, []js.Value) any {
		defer onChosen.Release()
		defer body.Call("removeChild", input)

		files := input.Get("files")
		if files.Length() == 0 {
			done("", nil, false)
			return nil
		}
		file := files.Index(0)
		name := file.Get("name").String()

		reader := js.Global().Get("FileReader").New()
		var onRead js.Func
		onRead = js.FuncOf(func(js.Value, []js.Value) any {
			defer onRead.Release()
			result := js.Global().Get("Uint8Array").New(reader.Get("result"))
			data := make([]byte, result.Length())
			js.CopyBytesToGo(data, result)
			done(name, data, true)
			return nil
		})
		reader.Set("onload", onRead)
		reader.Call("readAsArrayBuffer", file)
		return nil
	})

	input.Set("onchange", onChosen)
	body.Call("appendChild", input)
	input.Call("click")
}
