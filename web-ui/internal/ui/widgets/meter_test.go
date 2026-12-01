package widgets

import (
	"testing"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"amneziawg-web-ui/web-ui/internal/ui/style"
)

// A meter never draws outside its track, whatever ratio it is handed.
func TestMeterClampsItsRatio(t *testing.T) {
	test.NewApp()

	for _, ratio := range []float64{-1, 0, 0.5, 1, 2} {
		m := NewMeter(100, 4, ratio, style.Warning)
		if m.ratio < 0 || m.ratio > 1 {
			t.Errorf("ratio %v stored as %v", ratio, m.ratio)
		}
	}

	// A tiny but non-zero share still draws something: a bar of nothing reads
	// as a quota nobody has touched.
	m := NewMeter(100, 4, 0.004, style.Warning)
	m.Resize(m.MinSize())
	m.CreateRenderer().Layout(m.MinSize())
	if got := m.bar.Size().Width; got < m.MinSize().Height {
		t.Errorf("a 0.4%% share drew %v wide, want at least the height", got)
	}
}

// Enter in any single-line field submits the form, and never in a multi-line
// one, where it is a newline.
func TestSubmitOnEnterWalksTheForm(t *testing.T) {
	test.NewApp()

	single := NewEntry()
	multi := &widget.Entry{MultiLine: true}
	row := NewPair(4, 0, single, multi)

	submitted := 0
	SubmitOnEnter(row, func() { submitted++ })

	if single.OnSubmitted == nil {
		t.Fatal("the single-line field has no submit hook")
	}
	single.OnSubmitted(single.Text)
	if submitted != 1 {
		t.Errorf("submit ran %d times, want once", submitted)
	}
	if multi.OnSubmitted != nil {
		t.Error("the multi-line field would submit on Enter")
	}
}
