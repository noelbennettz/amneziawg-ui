package settings

import (
	"strings"
	"testing"

	"amneziawg-web-ui/web-ui/api"
)

// A client called "phone/1" must not become a directory inside the zip.
func TestSafeNameStripsWhatAFilesystemMinds(t *testing.T) {
	cases := map[string]string{
		"phone":             "phone",
		"phone/one":         "phone-one",
		`back\slash`:        "back-slash",
		"what? *is* <this>": "what- -is- -this",
		"  ..dots..  ":      "dots",
		"":                  "fallback",
		"\t\n":              "fallback",
	}
	for in, want := range cases {
		if got := safeName(in, "fallback"); got != want {
			t.Errorf("safeName(%q) = %q, want %q", in, got, want)
		}
	}
}

// Two clients may share a name; the zip must not.
func TestUniqueNameFallsBackToTheIDs(t *testing.T) {
	used := map[string]bool{}
	first := api.Client{ID: "aaaaaa", Name: "phone"}
	second := api.Client{ID: "bbbbbb", Name: "phone"}

	if got := uniqueName(used, "srv/", first, "s1"); got != "phone" {
		t.Errorf("first = %q, want phone", got)
	}
	if got := uniqueName(used, "srv/", second, "s1"); got != "phone-s1bbbbbb" {
		t.Errorf("second = %q, want the id appended", got)
	}
}

// The CSV is opened in a spreadsheet, so a comma, a quote or a newline in a
// name has to survive as data.
func TestCSVFieldQuotes(t *testing.T) {
	cases := map[string]string{
		"phone":      "phone",
		"a,b":        `"a,b"`,
		`say "hi"`:   `"say ""hi"""`,
		"two\nlines": "\"two\nlines\"",
	}
	for in, want := range cases {
		if got := csvField(in); got != want {
			t.Errorf("csvField(%q) = %q, want %q", in, got, want)
		}
	}
}

// An expiry is a timestamp for the spreadsheet, and an absent one is empty
// rather than a zero time.
func TestExpiryField(t *testing.T) {
	if got := expiryField(nil); got != "" {
		t.Errorf("no expiry = %q, want empty", got)
	}
	at := float64(1796000000)
	if got := expiryField(&at); !strings.HasSuffix(got, "Z") {
		t.Errorf("expiry = %q, want an RFC 3339 stamp", got)
	}
}

// An entry nobody typed leaves the stored value alone; a cleared one removes
// it; anything else replaces it.
func TestAddressAndSecretOverrides(t *testing.T) {
	if got := addressOverride("", false); got != nil {
		t.Errorf("empty entry = %v, want nil (keep)", *got)
	}
	if got := addressOverride("", true); got == nil || *got != "" {
		t.Errorf("cleared = %v, want an empty string", got)
	}
	if got := addressOverride(" https://x/y ", false); got == nil || *got != "https://x/y" {
		t.Errorf("typed = %v, want it trimmed", got)
	}

	if got := secretOverride("", false); got != nil {
		t.Errorf("empty secret = %v, want nil (keep)", *got)
	}
	if got := secretOverride("s3cret", false); got == nil || *got != "s3cret" {
		t.Errorf("typed secret = %v", got)
	}
	if got := secretOverride("", true); got == nil || *got != "" {
		t.Errorf("cleared secret = %v, want an empty string", got)
	}
}

// The delivery line has to say what happened, in the three shapes it can take.
func TestDeliveryLine(t *testing.T) {
	cases := []struct {
		delivery api.Delivery
		want     string
	}{
		{api.Delivery{Status: 200, Millis: 84}, "Delivered: 200 in 84 ms"},
		{api.Delivery{Status: 500, Error: "the receiver answered 500 Internal Server Error"}, "Not delivered: the receiver answered 500 Internal Server Error"},
		{api.Delivery{Status: 403}, "Not delivered: the receiver answered 403"},
	}
	for _, c := range cases {
		if got := deliveryLine(c.delivery); got != c.want {
			t.Errorf("deliveryLine(%+v) = %q, want %q", c.delivery, got, c.want)
		}
	}
}
