package widgets

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"amneziawg-web-ui/web-ui/internal/ui/style"
)

// newDialogCanvas is a window of the given size to hang a dialog over.
func newDialogCanvas(t *testing.T, width, height float32) fyne.Window {
	t.Helper()

	// The open-dialog stack is package state; a test starts with none rather
	// than with the cards an earlier test left on its own window.
	openDialogs = nil
	dialogCanvas = nil

	test.NewApp()
	win := test.NewWindow(container.NewVBox())
	win.Resize(fyne.NewSize(width, height))

	return win
}

// layoutCard resizes the card's content to the card, which is the pass the
// popup's renderer runs when it is drawn: the card's own children - the title,
// the scrolled content and the action row - are placed then, and not before.
func layoutCard(d *Dialog) {
	d.popup.Content.Resize(d.popup.Size())
}

// The width a caller asks for is the card's width - a form reads better wide -
// but the height is the content's: a short message in a tall box gets a short
// card, so it does not read as a half-empty page.
func TestDialogTakesTheWidthItWasAskedForAndTheHeightItNeeds(t *testing.T) {
	win := newDialogCanvas(t, 1500, 950)
	c := win.Canvas()
	content := widget.NewLabel("S1-S4 must be at least 12.")

	requested := fyne.NewSize(900, 700)
	d := NewDialog(c, "Obfuscation", content, requested)

	got := d.popup.Size()
	if got.Height >= requested.Height {
		t.Errorf("card is %.0f tall for a one-line message, want less than the %.0f allowed",
			got.Height, requested.Height)
	}
	if got.Width != requested.Width {
		t.Errorf("card is %.0f wide, want the %.0f asked for", got.Width, requested.Width)
	}
}

// A form that needs more height than the caller preferred gets it, up to the
// window: fields behind a scroll bar in a window that had the room is exactly
// what "the dialog cannot show the fields" meant.
func TestDialogGrowsToFitItsContent(t *testing.T) {
	for _, canvas := range []fyne.Size{
		{Width: 1500, Height: 950},
		{Width: 390, Height: 844},
	} {
		win := newDialogCanvas(t, canvas.Width, canvas.Height)
		form := container.NewVBox()
		for i := 0; i < 14; i++ {
			form.Add(widget.NewLabel("a field with its hint"))
		}

		preferred := fyne.NewSize(600, 300)
		d := NewDialog(win.Canvas(), "Edit client", form, preferred)
		got := d.popup.Size()

		if got.Height <= preferred.Height {
			t.Errorf("on a %.0fx%.0f canvas the card is %.0f tall, want more than the %.0f preferred",
				canvas.Width, canvas.Height, got.Height, preferred.Height)
		}
		if got.Height > canvas.Height {
			t.Errorf("on a %.0f-tall canvas the card is %.0f tall", canvas.Height, got.Height)
		}
	}
}

// Show measures the card again: the window may have been resized or rotated
// since the dialog was built, and a card that kept its old size hangs off it.
func TestDialogFitsAgainWhenShown(t *testing.T) {
	win := newDialogCanvas(t, 1500, 950)
	d := NewDialog(win.Canvas(), "Edit client", widget.NewLabel("a field"), fyne.NewSize(900, 0))
	if got := d.popup.Size(); got.Width != 900 {
		t.Fatalf("card is %.0f wide before the resize, want 900", got.Width)
	}

	win.Resize(fyne.NewSize(390, 844))
	d.Show()

	if got := d.popup.Size(); got.Width > 390 {
		t.Errorf("after the window shrank the card is still %.0f wide", got.Width)
	}
}

// A card never grows past the canvas it is drawn on: that is what keeps a
// desktop-sized form usable on a phone.
func TestDialogStaysInsideTheCanvas(t *testing.T) {
	for _, canvas := range []fyne.Size{
		{Width: 1500, Height: 950},
		{Width: 390, Height: 844}, // the narrow layout's test phone
	} {
		win := newDialogCanvas(t, canvas.Width, canvas.Height)
		c := win.Canvas()
		long := widget.NewLabel("A line long enough to want more room than a phone has, " +
			"repeated so the content's minimum width is well past the screen.")
		long.Wrapping = fyne.TextWrapWord

		d := NewDialog(c, "Client config", long, fyne.NewSize(900, 700))
		got := d.popup.Size()

		margin := float32(80)
		if canvas.Width < style.Breakpoint {
			margin = style.Space6
		}
		if want := canvas.Width - margin; got.Width > want+0.5 {
			t.Errorf("on a %.0f-wide canvas the card is %.0f wide, want at most %.0f",
				canvas.Width, got.Width, want)
		}
		if got.Height > canvas.Height {
			t.Errorf("on a %.0f-tall canvas the card is %.0f tall", canvas.Height, got.Height)
		}
	}
}

// Show puts the card on the canvas, Hide takes it off: the overlay stack is
// where a modal lives.
func TestDialogShowAndHide(t *testing.T) {
	win := newDialogCanvas(t, 1500, 950)
	c := win.Canvas()
	d := NewDialog(c, "Delete server", widget.NewLabel("Sure?"), fyne.NewSize(400, 240))

	if d.popup.Visible() {
		t.Error("the card is visible before Show")
	}
	d.Show()
	if !d.popup.Visible() {
		t.Fatal("Show left the card hidden")
	}
	if top := c.Overlays().Top(); top == nil {
		t.Fatal("Show put nothing on the overlay stack")
	}
	d.Hide()
	if d.popup.Visible() {
		t.Error("Hide left the card on the canvas")
	}
}

// The actions are a row in the bottom right corner, under the content: the
// WhatsApp-style order a person expects, whatever the card's size.
func TestDialogActionsSitBottomRight(t *testing.T) {
	win := newDialogCanvas(t, 1500, 950)
	c := win.Canvas()
	d := NewDialog(c, "Delete server", widget.NewLabel("Sure?"), fyne.NewSize(600, 400))

	cancel := NewButton("Cancel", nil, nil)
	confirm := NewButton("Delete", nil, nil)
	d.SetActions(cancel, confirm)
	d.Show()
	// The test canvas lays a popup out when it draws it; capturing the canvas
	// forces that pass, which is what makes the positions readable without a
	// frame loop.
	layoutCard(d)

	card := d.popup.Size()
	at := fyne.CurrentApp().Driver().AbsolutePositionForObject
	cancelAt, confirmAt := at(cancel), at(confirm)

	if confirmAt.Y+cancel.Size().Height <= card.Height/2 {
		t.Errorf("the action row is at %.0f of a %.0f-tall card, want it in the lower half",
			confirmAt.Y, card.Height)
	}
	if confirmAt.X+confirm.Size().Width <= card.Width/2 {
		t.Errorf("the actions end at %.0f of a %.0f-wide card, want them on the right",
			confirmAt.X+confirm.Size().Width, card.Width)
	}
	if cancelAt.X >= confirmAt.X {
		t.Errorf("cancel starts at %.0f, confirm at %.0f: want cancel first", cancelAt.X, confirmAt.X)
	}

	// SetActions replaces rather than appends.
	d.SetActions(confirm)
	if got := len(d.actions.Objects); got != 1 {
		t.Errorf("after SetActions one button the row holds %d", got)
	}
}

// Escape closes the topmost card, and the one below it stays open until its
// own turn. Opening a dialog from a dialog used to overwrite the canvas key
// handler, and closing the inner one cleared it for good: the outer card was
// then reachable only with the mouse.
func TestEscapeClosesOnlyTheTopDialog(t *testing.T) {
	win := newDialogCanvas(t, 1200, 800)
	c := win.Canvas()

	first := NewDialog(c, "Overview", widget.NewLabel("first"), fyne.NewSize(500, 300))
	second := NewDialog(c, "Raw config", widget.NewLabel("second"), fyne.NewSize(500, 300))
	first.Show()
	second.Show()

	closeTopDialog(&fyne.KeyEvent{Name: fyne.KeyEscape})
	if second.popup.Visible() {
		t.Error("Escape left the top dialog open")
	}
	if !first.popup.Visible() {
		t.Error("Escape closed the dialog underneath as well")
	}

	closeTopDialog(&fyne.KeyEvent{Name: fyne.KeyEscape})
	if first.popup.Visible() {
		t.Error("the second Escape left the remaining dialog open")
	}

	// A card dismissed with a click outside hides itself without going
	// through Hide; the stack drops it instead of spending the next Escape on
	// a card that is already gone.
	third := NewDialog(c, "Third", widget.NewLabel("third"), fyne.NewSize(500, 300))
	fourth := NewDialog(c, "Fourth", widget.NewLabel("fourth"), fyne.NewSize(500, 300))
	third.Show()
	fourth.Show()
	fourth.popup.Hide() // what the popup's own dismiss overlay does

	closeTopDialog(&fyne.KeyEvent{Name: fyne.KeyEscape})
	if third.popup.Visible() {
		t.Error("Escape did not close the visible card after one was dismissed outside it")
	}
}
