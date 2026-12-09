package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"amneziawg-web-ui/web-ui/api"
)

// controllerToken is the value `make e2e` starts the second instance with; it
// matches E2E_CONTROLLER_TOKEN there.
const controllerToken = "0f6a2c1d4e8b7a90c3d5e2f1a4b6c8d0"

// TestControllerToken drives the second instance, which `make e2e` starts with
// WEB_UI_CONTROLLER=true and that token. This is the wiring no unit test has:
// main reads the environment, the guard checks the secret, and the route table
// decides the scope.
//
// A checkout that does not run the second instance skips rather than failing:
// the instance is the suite's own, not the operator's.
func TestControllerToken(t *testing.T) {
	base := strings.TrimRight(os.Getenv("AWG_URL_NOAUTOSTART"), "/")
	if base == "" {
		t.Skip("AWG_URL_NOAUTOSTART is not set: `make e2e` starts the instance it names")
	}

	status, body := controllerCall(t, base, http.MethodGet, "/api/instance", "Bearer "+controllerToken)
	if status != http.StatusOK {
		t.Fatalf("GET /api/instance with the token: %d: %s", status, body)
	}
	var document api.InstanceInfo
	must(t, json.Unmarshal(body, &document))
	if document.InstanceID == "" {
		t.Error("the instance document carries no instance_id")
	}
	if !document.Controller.TokenAuth {
		t.Error("token_auth is false on an instance started with a token")
	}
	if !slices.Contains(document.Controller.Scopes, "servers") {
		t.Errorf("scopes = %v, want the tunnel's areas among them", document.Controller.Scopes)
	}

	// A route inside the scope, with the token: no password involved.
	if status, body := controllerCall(t, base, http.MethodGet, "/api/servers", "Bearer "+controllerToken); status != http.StatusOK {
		t.Errorf("GET /api/servers with the token: %d: %s", status, body)
	}

	// A route outside it: the credential is right and the answer is 403, with a
	// scope-rejected line in the audit log when auditing is on.
	if status, body := controllerCall(t, base, http.MethodGet, "/api/settings", "Bearer "+controllerToken); status != http.StatusForbidden {
		t.Errorf("GET /api/settings with the token: %d, want 403: %s", status, body)
	}

	// The admin credential still reaches everything, token or no token.
	if status, body := controllerCall(t, base, http.MethodGet, "/api/settings", ""); status != http.StatusOK {
		t.Errorf("GET /api/settings as the admin: %d: %s", status, body)
	}
}

// controllerCall sends one request, with the Authorization header given or the
// admin's Basic credential when it is empty.
func controllerCall(t *testing.T, base, method, path, authorization string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, base+path, nil)
	must(t, err)
	if authorization == "" {
		req.SetBasicAuth(user, password)
	} else {
		req.Header.Set("Authorization", authorization)
	}
	resp, err := http.DefaultClient.Do(req)
	must(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	must(t, err)
	return resp.StatusCode, body
}
