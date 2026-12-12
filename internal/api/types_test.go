package api

import (
	"encoding/json"
	"testing"
)

// A timing knob accepts the two shapes the parameter reference names: the text
// a range needs, and a bare number for a single value. Anything else is the
// decoder's error, not a silent empty value.
func TestUintRangeTakesANumberOrText(t *testing.T) {
	var req struct {
		Knob UintRange `json:"PersistentKeepalive"`
	}

	for input, want := range map[string]string{
		`25`:      "25",
		`"22-30"`: "22-30",
		`""`:      "",
	} {
		req.Knob = "stale"
		if err := json.Unmarshal([]byte(`{"PersistentKeepalive":`+input+`}`), &req); err != nil {
			t.Fatalf("%s: %v", input, err)
		}
		if string(req.Knob) != want {
			t.Errorf("%s decoded to %q, want %q", input, req.Knob, want)
		}
	}

	if err := json.Unmarshal([]byte(`{"PersistentKeepalive":true}`), &req); err == nil {
		t.Error("a boolean was accepted as a timing knob")
	}
}
