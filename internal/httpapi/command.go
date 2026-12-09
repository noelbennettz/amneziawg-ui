package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/auth"
)

// commandTimeout bounds one command's trip through the handlers. It is the
// same ceiling the link applies on its side, and it exists because a panel
// pressing "stop" should get an answer, even when the answer is "that took too
// long".
const commandTimeout = 30 * time.Second

// ExecuteCommand runs one command the push-mode panel sent back with a beat,
// against this installation's own API.
//
// The request never touches a socket: it goes into the same fiber app the
// browser talks to, carrying the per-process link secret rather than a
// credential, so the guard, the CSRF exemption, the handlers and the audit
// middleware behave exactly as they do for a controller token call - one route
// table, one scope check, one log. That is the point of carrying HTTP over the
// beat instead of inventing a command vocabulary: a route added tomorrow is
// reachable from the panel, or refused, by the same decision that governs the
// token.
func ExecuteCommand(app *fiber.App, linkSecret, method, path string, body []byte) (int, []byte, error) {
	// The scope is checked here as well as in the guard. This is the check
	// that makes a command naming /api/settings a 403 with a sentence rather
	// than a request that wandered into the wrong handler.
	if !ControllerAllowed(method, path) {
		return http.StatusForbidden, encodeError("a controller command may not call " + method + " " + path), nil
	}

	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(auth.LinkHeader, linkSecret)

	resp, err := app.Test(req, fiber.TestConfig{Timeout: commandTimeout})
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()

	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, out, nil
}

// encodeError is the same JSON shape the API answers with, for the refusals
// that are made before a request is handed to the app.
func encodeError(message string) []byte {
	out, _ := json.Marshal(api.ErrorResponse{Error: message})
	return out
}
