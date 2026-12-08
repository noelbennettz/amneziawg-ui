// Package settings holds the panel's own pages: the webhook, the download
// bundle, backup and restore, the diagnostics page and About. They are opened
// from the app bar rather than from a server card because they are about the
// installation, not about a tunnel.
package settings

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"

	"amneziawg-web-ui/web-ui/internal/ui/dialogs"
	"amneziawg-web-ui/web-ui/internal/ui/env"
	"amneziawg-web-ui/web-ui/internal/ui/style"
	"amneziawg-web-ui/web-ui/internal/ui/widgets"
)

// showPage puts one page in the panel's dialog.
//
// No scroll of its own: the dialog already wraps its content in one, and a
// second one reports no height to the size calculation - which is how a page
// came back as a two-line card with everything below the first row invisible.
func showPage(e *env.Env, title string, body fyne.CanvasObject, width float32) *widgets.Dialog {
	// The floor is what makes the card as wide as it was asked to be: a stack
	// of cards full of wrapping text reports the width of a phone column, and
	// a page that is one narrow column reads as a stack of text messages.
	return dialogs.Show(e.Win, title, lang.L("Close"), widgets.AtLeast(width-120, body), dialogs.Size(e.Win, width))
}

// note is a muted paragraph the page can rewrite after it is on screen: the
// outcome of a test, a backup or a set of checks arrives later.
func note(text string) *widgets.Paragraph {
	return widgets.NewParagraph(text, style.SizeLabel, style.Muted, fyne.TextStyle{}, 220)
}

// section is one titled block of a settings page, on the same card the rest of
// the panel uses.
func section(title string, rows ...fyne.CanvasObject) fyne.CanvasObject {
	parts := append([]fyne.CanvasObject{
		container.NewVBox(widgets.SectionTitle(title), widgets.Gap(4)),
	}, rows...)
	return widgets.Card(container.NewVBox(parts...))
}
