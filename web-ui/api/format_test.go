package api

import "testing"

func TestFormatBytes(t *testing.T) {
	cases := map[float64]string{
		0:                "0 B",
		512:              "512 B",
		1024:             "1.00 KB",
		14060:            "13.73 KB",
		1245540515:       "1.16 GB",
		-5:               "0 B",
		1 << 50 * 3000.0: "3000.00 PB",
	}
	for in, want := range cases {
		if got := FormatBytes(in); got != want {
			t.Errorf("FormatBytes(%v) = %q, want %q", in, got, want)
		}
	}
}

// A limit is typed the way a person writes one, and read back as the binary
// steps FormatBytes uses - a "40 GB" limit has to survive the round trip, or
// the dialog would show one figure and store another.
func TestParseByteSize(t *testing.T) {
	cases := map[string]uint64{
		"":         0,
		"0":        0,
		"1":        1,
		"40 GB":    40 << 30,
		"40gb":     40 << 30,
		"40 gb":    40 << 30,
		"40gib":    40 << 30,
		"500 MB":   500 << 20,
		"500mb":    500 << 20,
		"1.5 TiB":  3 << 39,
		"2.5 GB":   2560 << 20,
		"999 B":    999,
		"12 k":     12 << 10,
		" 7 mb ":   7 << 20,
		"40.00 GB": 40 << 30,
	}
	for in, want := range cases {
		if got, problem := ParseByteSize(in); got != want || problem != "" {
			t.Errorf("ParseByteSize(%q) = %d (%q), want %d", in, got, problem, want)
		}
	}

	for _, in := range []string{"-5", "GB", "40 QB", "1,5 GB", "40 GBs", "unlimited"} {
		if got, problem := ParseByteSize(in); problem == "" {
			t.Errorf("ParseByteSize(%q) = %d with no problem, want a refusal", in, got)
		}
	}
}
