package widgets

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"

	"amneziawg-web-ui/web-ui/internal/ui/style"
)

// Dialog is the page's modal card: a rounded surface travelling above the page
// with a title, the content and a right-aligned row of actions.
//
// It exists because fyne's dialog draws its own chrome: a small title, a
// hairline border and an almost-square card, none of which belongs to the M3
// surface the rest of the page is made of. The behaviour fyne's dialog brought
// along - a click outside dismisses, Escape closes - is kept by the popup and
// the key hook below.
type Dialog struct {
	canvas fyne.Canvas
	popup  *widget.PopUp

	// The parts the card is measured from, kept so it can be measured again:
	// a page whose content arrives after the card is on screen (the
	// diagnostics checks come from the network) has to grow into it.
	heading *canvas.Text
	content fyne.CanvasObject
	actions *fyne.Container
	room    fyne.Size
}

// NewDialog builds the card, sized to size and centred over the canvas.
func NewDialog(c fyne.Canvas, title string, content fyne.CanvasObject, size fyne.Size) *Dialog {
	heading := canvas.NewText(title, style.Text)
	heading.TextSize = style.SizeTitle

	actions := container.NewHBox()
	actionRow := container.NewBorder(nil, nil, layout.NewSpacer(), container.NewCenter(actions))

	// The content scrolls instead of pushing the actions off the card. A
	// dialog taller than the window - the client's config page on a phone,
	// with a QR code above a column of config - used to grow past the screen
	// and take its only button with it; the card now keeps the room it was
	// given and the part that does not fit scrolls.
	scroll := container.NewVScroll(Rewrapped(content))
	scroll.SetMinSize(fyne.NewSize(0, 0))

	frame := container.NewBorder(
		container.NewVBox(heading, Spacer(style.Space3)),
		container.NewVBox(Spacer(style.Space5), actionRow),
		nil, nil,
		scroll,
	)

	d := &Dialog{canvas: c, actions: actions, heading: heading, content: content, room: size}
	d.popup = widget.NewPopUp(surface(frame, style.SurfaceAlt, style.RadiusXL), c)

	d.fit()
	d.popup.Hide()
	return d
}

// fit resizes the card to what it holds now, never past the room the caller
// allowed. size is a ceiling, not a target: a short form in a tall box leaves
// the dialog looking half empty. What the card needs is measured from its
// parts rather than from the frame, whose scrolled centre reports no height of
// its own.
func (d *Dialog) fit() {
	need := fyne.NewSize(
		max(d.heading.MinSize().Width, d.content.MinSize().Width, d.actions.MinSize().Width),
		d.heading.MinSize().Height+style.Space3+d.content.MinSize().Height+style.Space5+d.actions.MinSize().Height,
	).Add(fyne.NewSize(cardPadH, cardPadV))

	size := d.room
	if need.Height < size.Height {
		size.Height = need.Height
	}
	if need.Width < size.Width && need.Width > 0 {
		size.Width = need.Width
	}
	d.popup.Resize(size)
}

// The padding surface() puts around a dialog's frame.
const (
	cardPadH = (style.Space5 - style.Space1) * 2
	cardPadV = style.Space4 * 2
)

// SetActions replaces the action row. The caller keeps the widgets, which is
// what lets a button be named for the browser suite.
func (d *Dialog) SetActions(buttons ...fyne.CanvasObject) {
	d.actions.Objects = nil
	for _, button := range buttons {
		d.actions.Add(button)
	}
	d.actions.Refresh()
}

// Show puts the card on the canvas and lets Escape close it.
//
// The dialogs are stacked rather than each owning the canvas's key handler:
// one dialog is opened from another (the raw .conf behind the server overview,
// a confirmation behind a form), and the second Show used to overwrite the
// first's handler while the second Hide cleared it for good - leaving the
// dialog underneath open with no way out but the mouse. Escape always closes
// the topmost card; the one below keeps its turn.
func (d *Dialog) Show() {
	d.popup.Show()
	openDialogs = append(openDialogs, d)
	dialogCanvas = d.canvas
	d.canvas.SetOnTypedKey(closeTopDialog)
}

// Hide takes the card away again.
func (d *Dialog) Hide() {
	d.popup.Hide()
	for i, open := range openDialogs {
		if open == d {
			openDialogs = append(openDialogs[:i], openDialogs[i+1:]...)
			break
		}
	}
	if len(openDialogs) == 0 && dialogCanvas != nil {
		dialogCanvas.SetOnTypedKey(nil)
		dialogCanvas = nil
	}
}

// DismissTopDialog closes the topmost visible card, which is what Escape does
// and what the browser's own key listener calls: while a field has focus fyne
// hands the key to that field and never to the canvas, so the canvas handler
// installed by Show() cannot see it. See the escape listener in the browser
// package.
func DismissTopDialog() {
	closeTopDialog(&fyne.KeyEvent{Name: fyne.KeyEscape})
}

// SubmitOnEnter makes Enter, pressed in any single-line field of content, call
// submit. A form that only accepts the mouse is a form somebody has to reach
// for; Enter is what the same person's hands already do.
//
// Multi-line fields are left alone - Enter is a newline there - and so is every
// widget this cannot see inside of. content is walked through the containers
// this page builds forms from, which is where entries live.
func SubmitOnEnter(content fyne.CanvasObject, submit func()) {
	var walk func(fyne.CanvasObject)
	walk = func(o fyne.CanvasObject) {
		switch v := o.(type) {
		case *widget.Entry:
			if v.MultiLine {
				return
			}
			previous := v.OnSubmitted
			v.OnSubmitted = func(text string) {
				if previous != nil {
					previous(text)
				}
				submit()
			}
		case *fyne.Container:
			for _, child := range v.Objects {
				walk(child)
			}
		case *PairBox:
			walk(v.box)
		case *SplitRowBox:
			walk(v.box)
		}
	}
	walk(content)
}

var (
	openDialogs  []*Dialog
	dialogCanvas fyne.Canvas
)

// closeTopDialog is the canvas handler while any dialog is open.
//
// A card dismissed by a click outside never reaches Hide - the popup hides
// itself - so the stack is pruned of invisible cards as it is walked; the
// next visible one is the top.
func closeTopDialog(event *fyne.KeyEvent) {
	if event.Name != fyne.KeyEscape {
		return
	}
	for len(openDialogs) > 0 {
		top := openDialogs[len(openDialogs)-1]
		if top.popup.Visible() {
			top.Hide()
			return
		}
		openDialogs = openDialogs[:len(openDialogs)-1]
	}
	if dialogCanvas != nil {
		dialogCanvas.SetOnTypedKey(nil)
		dialogCanvas = nil
	}
}
