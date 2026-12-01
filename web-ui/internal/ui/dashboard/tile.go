package dashboard

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"

	"amneziawg-web-ui/web-ui/internal/ui/style"
	"amneziawg-web-ui/web-ui/internal/ui/widgets"
)

// caption is the small muted line a tile opens with, set the way M3 sets one:
// sentence case, label size, no shouting.
func caption(text string, c color.Color, size float32) *canvas.Text {
	t := canvas.NewText(text, c)
	t.TextSize = size
	return t
}

// hero is the accent card at the top of the dashboard: the headline
// throughput, the two directions under it, and both lines on one chart.
type hero struct {
	title  *canvas.Text
	value  *canvas.Text
	in     *canvas.Text
	out    *canvas.Text
	total  *canvas.Text
	chart  *sparkline
	inIdx  int
	outIdx int

	object fyne.CanvasObject
}

func newHero(capacity int) *hero {
	subtle := style.WithAlpha(style.OnPrimaryContainer, 0xd0)
	h := &hero{
		title: caption("", style.OnPrimaryContainer, style.SizeLabel),
		value: caption("—", style.OnPrimaryContainer, style.SizeDisplay),
		in:    caption("", subtle, style.SizeLabel),
		out:   caption("", subtle, style.SizeLabel),
		total: caption("", subtle, style.SizeLabel),
	}
	h.chart = newSparkline(style.PrimaryContainer, capacity, 0, 92)
	h.inIdx = h.chart.AddSeries(style.OnPrimaryContainer)
	h.outIdx = h.chart.AddSeries(style.WithAlpha(style.OnPrimaryContainer, 0x8c))

	valueRow := container.NewHBox(container.NewCenter(h.value))

	dot := caption("·", subtle, style.SizeLabel)
	stats := container.NewHBox(
		container.NewCenter(h.in), dot,
		container.NewCenter(h.out), caption("·", subtle, style.SizeLabel),
		container.NewCenter(h.total),
	)

	// The figures ride at the top and the chart takes the rest of the card, so
	// the accent card is filled whatever height the row of gauges next to it
	// ends up having.
	h.object = widgets.HeroCard(container.NewBorder(
		container.NewVBox(h.title, valueRow, stats), nil, nil, nil, h.chart,
	))
	return h
}

// set writes the figures and pushes one sample per direction. haveRates is
// false on the first poll, which only seeds the difference the next one takes:
// the headline then shows a dash and the chart stays empty.
func (h *hero) set(inRate, outRate float64, haveRates bool, inTotal, outTotal string) {
	if haveRates {
		h.value.Text = formatRate(inRate + outRate)
		h.in.Text = "in " + formatRate(inRate)
		h.out.Text = "out " + formatRate(outRate)
		h.chart.Push(h.inIdx, inRate)
		h.chart.Push(h.outIdx, outRate)
	} else {
		h.value.Text = "—"
		h.in.Text = "in —"
		h.out.Text = "out —"
	}
	h.total.Text = "total " + inTotal + " / " + outTotal

	for _, t := range []*canvas.Text{h.value, h.in, h.out, h.total} {
		t.Refresh()
	}
}
