package widgets

import (
	"image/color"
	"math"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/widget"

	"amneziawg-web-ui/web-ui/internal/ui/style"
)

// Meter is the M3 linear progress indicator: a rounded track with a shorter,
// rounded fill on top of it.
//
// It exists because a quota written as "12.0 GB of 50.0 GB" has to be read to
// the end before it says anything, while a bar of the same width answers the
// only question the row is asked - how much is left - before the eye has moved
// on to the words. The two are always shown together: the bar is the shape of
// the number, not a replacement for it.
type Meter struct {
	widget.BaseWidget

	width  float32
	height float32
	ratio  float64
	fill   color.NRGBA
	track  canvas.Rectangle
	bar    canvas.Rectangle
}

// NewMeter builds a meter of the given size, filled to ratio (clamped to
// [0, 1]) in c.
func NewMeter(width, height float32, ratio float64, c color.NRGBA) *Meter {
	m := &Meter{
		width:  width,
		height: height,
		ratio:  clampRatio(ratio),
		fill:   c,
	}
	m.track.FillColor = style.WithAlpha(c, 0x33)
	m.track.CornerRadius = height / 2
	m.bar.FillColor = c
	m.bar.CornerRadius = height / 2
	m.ExtendBaseWidget(m)
	return m
}

// SetRatio moves the fill, and takes a new colour with it: the same meter turns
// from the accent to the error colour when an allowance is nearly gone.
func (m *Meter) SetRatio(ratio float64, c color.NRGBA) {
	ratio = clampRatio(ratio)
	if ratio == m.ratio && c == m.fill {
		return
	}
	m.ratio, m.fill = ratio, c
	m.bar.FillColor = c
	m.track.FillColor = style.WithAlpha(c, 0x33)
	m.Refresh()
}

func clampRatio(r float64) float64 {
	if math.IsNaN(r) || r < 0 {
		return 0
	}
	return math.Min(r, 1)
}

// CreateRenderer lays the fill over the track at the ratio's share of the
// width. A ratio above zero always draws at least the height's worth of fill:
// a bar that vanishes at 0.4% would read as a quota nobody has touched.
func (m *Meter) CreateRenderer() fyne.WidgetRenderer {
	return &meterRenderer{m: m, objects: []fyne.CanvasObject{&m.track, &m.bar}}
}

type meterRenderer struct {
	m       *Meter
	objects []fyne.CanvasObject
}

func (r *meterRenderer) Layout(size fyne.Size) {
	r.m.track.Resize(size)
	r.m.track.Move(fyne.NewPos(0, 0))

	width := float32(r.m.ratio) * size.Width
	if r.m.ratio > 0 {
		width = max(width, size.Height)
	}
	r.m.bar.Resize(fyne.NewSize(width, size.Height))
	r.m.bar.Move(fyne.NewPos(0, 0))
}

func (r *meterRenderer) MinSize() fyne.Size {
	return fyne.NewSize(r.m.width, r.m.height)
}

func (r *meterRenderer) Refresh() {
	r.Layout(r.m.Size())
	canvas.Refresh(&r.m.track)
	canvas.Refresh(&r.m.bar)
}

func (r *meterRenderer) Objects() []fyne.CanvasObject { return r.objects }

func (r *meterRenderer) Destroy() {}
