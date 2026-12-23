package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/audit"
	"amneziawg-web-ui/internal/auth"
)

// MCP tool dispatch: turn tool arguments into the route's HTTP request and
// run it through the same Fiber app as the signed-in account.

// buildMCPRequest maps tool arguments onto the route pattern and query string
// and, when the tool carries a body, passes the remaining arguments as JSON.
func buildMCPRequest(route apiRoute, tool *mcpToolSpec, args json.RawMessage) (method, path string, body []byte, err error) {
	trimmed := strings.TrimSpace(string(args))
	if trimmed == "" || trimmed == "null" {
		trimmed = "{}"
	}
	var input map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &input); err != nil || input == nil {
		return "", "", nil, errors.New("invalid params: arguments must be a JSON object")
	}
	// The schema's required list is the tool contract: an argument the schema
	// marks required must be present before the route sees the request. The
	// REST endpoint keeps its own behavior for direct callers.
	if required, ok := tool.InputSchema["required"].([]any); ok {
		for _, raw := range required {
			name, _ := raw.(string)
			if name == "" {
				continue
			}
			if _, exists := input[name]; !exists {
				return "", "", nil, fmt.Errorf("invalid params: missing required argument %q", name)
			}
		}
	}
	consumed := make(map[string]bool, len(input))

	segmentValue := func(arg string) (string, error) {
		raw, ok := input[arg]
		if !ok {
			return "", fmt.Errorf("invalid params: missing required argument %q", arg)
		}
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return "", fmt.Errorf("invalid params: argument %q must be a string", arg)
		}
		if value == "" {
			return "", fmt.Errorf("invalid params: argument %q must not be empty", arg)
		}
		consumed[arg] = true
		return value, nil
	}

	paramToArg := make(map[string]string, len(tool.PathArgs))
	for arg, param := range tool.PathArgs {
		paramToArg[param] = arg
	}
	segments := strings.Split(route.Pattern, "/")
	for i, segment := range segments {
		if !strings.HasPrefix(segment, ":") {
			continue
		}
		param := segment[1:]
		arg, ok := paramToArg[param]
		if !ok {
			return "", "", nil, fmt.Errorf("route %s %s has no argument mapping for :%s", route.Method, route.Pattern, param)
		}
		value, err := segmentValue(arg)
		if err != nil {
			return "", "", nil, err
		}
		segments[i] = url.PathEscape(value)
	}
	path = strings.Join(segments, "/")

	query := url.Values{}
	for arg, key := range tool.QueryArgs {
		raw, ok := input[arg]
		if !ok || string(raw) == "null" {
			continue
		}
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			text = strings.TrimSpace(string(raw))
		}
		query.Set(key, text)
		consumed[arg] = true
	}
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}

	if tool.Body {
		remaining := make(map[string]json.RawMessage)
		for key, raw := range input {
			if !consumed[key] {
				remaining[key] = raw
			}
		}
		if len(remaining) > 0 {
			body, err = json.Marshal(remaining)
			if err != nil {
				return "", "", nil, fmt.Errorf("invalid params: %v", err)
			}
		}
	} else {
		var unknown []string
		for key := range input {
			if !consumed[key] {
				unknown = append(unknown, key)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			return "", "", nil, fmt.Errorf("invalid params: unexpected argument(s): %s", strings.Join(unknown, ", "))
		}
	}
	return route.Method, path, body, nil
}

// dispatchAs runs one REST request against h.app with the outer MCP
// request's account principal signed into the account-link header. The
// request traverses the full middleware chain: guard, CSRF exemption,
// Authorize, audit and the same handler the panel calls.
func (h *Handlers) dispatchAs(c fiber.Ctx, method, path string, body []byte) (int, []byte, error) {
	if h.app == nil || h.accountLinkSecret == "" {
		return 0, nil, errors.New("MCP dispatch is not configured: the handler needs WithApp and WithAccountLink")
	}
	principal, ok := auth.Principal(c)
	if !ok {
		return fiber.StatusUnauthorized, encodeError("authentication required"), nil
	}
	token, err := auth.SignAccountLink(h.accountLinkSecret, principal, audit.IPLocal(c))
	if err != nil {
		return 0, nil, err
	}
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if len(body) > 0 {
		req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	}
	req.Header.Set(auth.AccountLinkHeader, token)

	resp, err := h.app.Test(req, fiber.TestConfig{Timeout: commandTimeout})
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
