package dashboard

import "testing"

func TestFormatRate(t *testing.T) {
	if got := formatRate(14060); got != "13.73 KB/s" {
		t.Errorf("formatRate = %q", got)
	}
}
