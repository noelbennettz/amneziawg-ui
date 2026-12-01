//go:build js && wasm

package browser

import (
	"syscall/js"

	"fyne.io/fyne/v2"
)

// OnEscape calls handler when Escape is pressed while a widget has focus.
//
// It exists because fyne hands a key to the focused widget and only falls back
// to the canvas handler when nothing is focused (see (*window).processKeyPressed
// in the driver). A dialog is open precisely because somebody is typing in it,
// so the canvas-level Escape that closes dialogs never fires in the one case it
// is wanted. glfw-js calls preventDefault but not stopPropagation, so the event
// still reaches a document listener, which is the same door the non-ASCII
// keyboard fix in this package uses.
//
// Nothing is done while no widget is focused: the canvas path already covers
// that, and handling it twice would close two dialogs on one key.
func OnEscape(handler func()) {
	js.Global().Get("document").Call("addEventListener", "keydown", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 {
			return nil
		}
		event := args[0]
		if event.Get("key").String() != "Escape" {
			return nil
		}
		if event.Get("defaultPrevented").Bool() || !widgetFocused() {
			return nil
		}
		event.Call("preventDefault")
		go fyne.Do(handler)
		return nil
	}))
}
