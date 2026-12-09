package e2e

import (
	"bytes"
	"io"
	"net/http"
	"testing"
)

func TestSmoke(t *testing.T) {
	a := startApp(t)

	visible, err := a.page.Locator("canvas").IsVisible()
	must(t, err)
	if !visible {
		t.Error("the canvas is not visible")
	}
	a.noPageErrors()

	status := getJSON[map[string]any](t, "/api/system/status")
	if _, ok := status["public_ip"]; !ok {
		t.Errorf("/api/system/status has no public_ip: %v", status)
	}

	// Fyne sets the document title from the window title once it is running.
	title, err := a.page.Title()
	must(t, err)
	if title != "AmneziaWG Web UI" {
		t.Errorf("title = %q, want %q", title, "AmneziaWG Web UI")
	}

	a.shot("01-loaded")
}

// The controller surface is off unless the operator opted in, and this suite's
// instance opts in for nothing: the instance document must answer 403, naming
// the variable that would publish it. An installation enrolled by accident is
// the failure mode this switch exists for.
func TestInstanceDocumentIsOffByDefault(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, baseURL+"/api/instance", nil)
	must(t, err)
	req.SetBasicAuth(user, password)
	resp, err := http.DefaultClient.Do(req)
	must(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	must(t, err)

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("GET /api/instance -> %d, want 403: %s", resp.StatusCode, body)
	}
	if !bytes.Contains(body, []byte("WEB_UI_CONTROLLER")) {
		t.Errorf("the refusal does not name the switch: %s", body)
	}
}
