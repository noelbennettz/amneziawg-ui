package e2e

// What the dialogs promise about what they generate. The create dialog says
// which values it fills in and rolls the obfuscation numbers on request; the
// DNS list is out of reach while the server answers DNS itself, in both
// dialogs, and an edit saved in that state keeps the stored list; the client
// dialog names the signature-packet default an empty field falls back to and
// can write it in.

import (
	"strings"
	"testing"
	"time"
)

func TestTheDialogsSayWhatTheyGenerate(t *testing.T) {
	app := newApp(t)
	app.login()

	// The overview reads: creating a server belongs to the Servers page.
	app.open("/panel")
	actions, err := app.page.Locator(".page-head .actions button").Count()
	must(t, err)
	if actions != 1 {
		t.Errorf("the overview head offers %d actions, want the refresh alone", actions)
	}

	// The create dialog.
	app.open("/panel/servers")
	app.click(".page-head .actions .btn.filled")
	app.waitFor(".dialog", 10*time.Second)
	if !strings.Contains(app.text(".dialog"), "generated automatically") {
		t.Error("the create dialog does not say what it generates")
	}
	app.click(".dialog details:first-of-type summary")

	dnsDisabled := func() bool {
		value, err := app.page.Evaluate(`() => {
			const field = [...document.querySelectorAll(".dialog .field")]
				.find((f) => f.querySelector(":scope > label")?.textContent.trim() === "DNS servers");
			return field ? field.querySelector("input").disabled : null;
		}`, nil)
		must(t, err)
		return value == true
	}
	if !dnsDisabled() {
		t.Error("the DNS field is editable while the server answers DNS itself")
	}
	resolver := `.dialog label.switch:has-text("Use this server as the clients' DNS resolver") input`
	app.click(resolver)
	if dnsDisabled() {
		t.Error("the DNS field stays disabled with the resolver switched off")
	}
	app.click(resolver)
	if !dnsDisabled() {
		t.Error("the DNS field came back editable with the resolver on")
	}

	app.click(".dialog button:has-text('Generate random parameters')")
	rolled := map[string]string{}
	deadline := time.Now().Add(10 * time.Second)
	for {
		value, err := app.page.Evaluate(`() => {
			const wanted = ["Jc", "S1", "S2", "S3", "S4", "H1", "H2", "H3", "H4"];
			const out = {};
			for (const field of document.querySelectorAll(".dialog .field")) {
				const label = field.querySelector(":scope > label")?.textContent.trim() || "";
				const name = wanted.find((word) => label.startsWith(word + " "));
				if (name) out[name] = field.querySelector("input").value;
			}
			return out;
		}`, nil)
		must(t, err)
		for name, raw := range value.(map[string]any) {
			rolled[name], _ = raw.(string)
		}
		if rolled["Jc"] != "" && rolled["S4"] != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the generate button left the numbers empty: %v", rolled)
		}
		time.Sleep(100 * time.Millisecond)
	}
	paddings := map[string]bool{}
	for _, param := range []string{"S1", "S2", "S3", "S4"} {
		if rolled[param] == "" {
			t.Errorf("%s is still empty after the roll", param)
		}
		paddings[rolled[param]] = true
	}
	if len(paddings) != 4 {
		t.Errorf("the four paddings are not distinct: %v", rolled)
	}
	if rolled["H1"] == "" || rolled["H4"] == "" {
		t.Errorf("the header values are empty: %v", rolled)
	}
	app.click(".dialog-head button[aria-label='Close']")

	// The edit dialog: the list is out of reach, and saving in that state keeps
	// the stored list instead of writing the tunnel address over it.
	serverID := seedServer(t, "e2e-dns-list")
	if status := apiPut(t, "/api/servers/"+serverID, map[string]any{
		"dns": []string{"9.9.9.9", "1.1.1.1"},
	}); status != 200 {
		t.Fatalf("storing the resolver list: %d", status)
	}
	app.open("/panel/servers/" + serverID)
	app.click(".page-head button[aria-haspopup='menu']")
	app.clickMenu("Edit server")
	app.waitFor(".dialog", 10*time.Second)
	if !dnsDisabled() {
		t.Error("the edit dialog leaves the DNS list editable while the resolver is on")
	}
	app.click(".dialog-foot button.filled")
	app.waitFor(".snackbar.show", 10*time.Second)

	apiPut(t, "/api/servers/"+serverID, map[string]any{"dns_via_server": false})
	info := getJSON[struct {
		DNS []string `json:"dns"`
	}](t, "/api/servers/"+serverID+"/info")
	if strings.Join(info.DNS, ",") != "9.9.9.9,1.1.1.1" {
		t.Errorf("the stored resolver list became %v after an edit with the switch on", info.DNS)
	}

	// The client dialog: the default each empty field falls back to, and the
	// button that writes it in.
	app.open("/panel/servers/" + serverID)
	app.click(".page-head .actions button.tonal")
	app.waitFor(".dialog", 10*time.Second)
	app.click(".dialog details.advanced summary")

	i1 := func(property string) string {
		value, err := app.page.Evaluate(`(property) => {
			const field = [...document.querySelectorAll(".dialog .field")]
				.find((f) => (f.querySelector(":scope > label")?.textContent.trim() || "") === "I1");
			return field ? field.querySelector("input")[property] : null;
		}`, property)
		must(t, err)
		text, _ := value.(string)
		return text
	}
	if got := i1("placeholder"); !strings.HasPrefix(got, "server default: <b 0x") {
		t.Errorf("the I1 field says %q instead of the default it falls back to", got)
	}
	app.click(".dialog button:has-text('Use the server defaults')")
	if got := i1("value"); !strings.HasPrefix(got, "<b 0x") || len(got) < 100 {
		t.Errorf("the defaults button wrote %q", got)
	}

	app.noPageErrors()
}
