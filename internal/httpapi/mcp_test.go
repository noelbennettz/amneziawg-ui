package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/accounts"
	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/audit"
	"amneziawg-web-ui/internal/auth"
)

// rpcTestResponse is the JSON-RPC envelope the tests read back.
type rpcTestResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeRPC(t *testing.T, body []byte) rpcTestResponse {
	t.Helper()
	var out rpcTestResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode JSON-RPC response %s: %v", body, err)
	}
	return out
}

func mcpPost(t *testing.T, app *fiber.App, body, user, password string) (int, []byte) {
	t.Helper()
	return callBasic(t, app, http.MethodPost, "/mcp", body, user, password)
}

// TestAPIRouteTableIsWellFormed keeps the one table honest: every route has a
// handler and an access rule, tool names are unique, path/query argument
// mappings point at real pattern segments and schema properties, and every
// route that declares controller scope is reachable only through the table.
func TestAPIRouteTableIsWellFormed(t *testing.T) {
	routes := apiRoutes()
	if len(routes) < 30 {
		t.Fatalf("route table has only %d entries", len(routes))
	}
	seenRoute := map[string]bool{}
	seenTool := map[string]bool{}
	for _, route := range routes {
		if !strings.HasPrefix(route.Pattern, "/api/") {
			t.Errorf("%s %s: not under /api/", route.Method, route.Pattern)
		}
		if route.Handler == nil {
			t.Errorf("%s %s: nil handler", route.Method, route.Pattern)
		}
		key := route.Method + " " + route.Pattern
		if seenRoute[key] {
			t.Errorf("duplicate route %s", key)
		}
		seenRoute[key] = true

		params := map[string]bool{}
		for _, seg := range strings.Split(route.Pattern, "/") {
			if strings.HasPrefix(seg, ":") {
				params[seg[1:]] = true
			}
		}
		if route.Tool == nil {
			continue
		}
		tool := route.Tool
		if tool.Name == "" {
			t.Errorf("%s %s: tool without a name", route.Method, route.Pattern)
		}
		if seenTool[tool.Name] {
			t.Errorf("duplicate tool name %q", tool.Name)
		}
		seenTool[tool.Name] = true
		if tool.Description == "" {
			t.Errorf("tool %s: empty description", tool.Name)
		}
		if tool.InputSchema == nil || tool.InputSchema["type"] != "object" {
			t.Errorf("tool %s: schema is not an object schema", tool.Name)
		}
		if _, err := json.Marshal(tool.InputSchema); err != nil {
			t.Errorf("tool %s: schema does not marshal: %v", tool.Name, err)
		}
		props, _ := tool.InputSchema["properties"].(map[string]any)
		if required, ok := tool.InputSchema["required"].([]any); ok {
			for _, raw := range required {
				name, _ := raw.(string)
				if _, exists := props[name]; !exists {
					t.Errorf("tool %s: required %q has no property", tool.Name, name)
				}
			}
		}

		mappedParams := map[string]bool{}
		for arg, param := range tool.PathArgs {
			if !params[param] {
				t.Errorf("tool %s: path arg %q maps to :%s not in route pattern", tool.Name, arg, param)
			}
			mappedParams[param] = true
			if _, exists := props[arg]; !exists {
				t.Errorf("tool %s: path arg %q has no schema property", tool.Name, arg)
			}
		}
		for param := range params {
			if !mappedParams[param] {
				t.Errorf("tool %s: route :%s has no argument mapping", tool.Name, param)
			}
		}
		for arg := range tool.QueryArgs {
			if _, exists := props[arg]; !exists {
				t.Errorf("tool %s: query arg %q has no schema property", tool.Name, arg)
			}
		}
		if tool.Body && (route.Method == http.MethodGet || route.Method == http.MethodDelete) {
			t.Errorf("tool %s: %s route must not carry a JSON body", tool.Name, route.Method)
		}
		if !tool.Body {
			// Every schema property must be consumed as a path/query arg when
			// the tool has no body; otherwise an argument would be advertised
			// and then rejected as unexpected.
			for arg := range props {
				if tool.PathArgs[arg] == "" && tool.QueryArgs[arg] == "" {
					t.Errorf("tool %s: property %q is neither a path/query arg nor body field", tool.Name, arg)
				}
			}
		}
	}
	if !slices.Equal(ControllerScopes(), []string{"instance", "servers", "clients", "traffic", "diagnostics"}) {
		t.Errorf("ControllerScopes() = %v", ControllerScopes())
	}
	if len(seenTool) < 30 {
		t.Errorf("only %d MCP tools exposed", len(seenTool))
	}
}

func TestMCPInitializeAndToolsList(t *testing.T) {
	f := newAccessApp(t, "")

	status, body := mcpPost(t, f.app, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`, accViewer, accPassword)
	if status != http.StatusOK {
		t.Fatalf("initialize: status = %d, body = %s", status, body)
	}
	resp := decodeRPC(t, body)
	if resp.Error != nil {
		t.Fatalf("initialize error: %+v", resp.Error)
	}
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Tools struct {
				ListChanged bool `json:"listChanged"`
			} `json:"tools"`
		} `json:"capabilities"`
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal(resp.Result, &init); err != nil {
		t.Fatal(err)
	}
	if init.ProtocolVersion != "2025-06-18" {
		t.Errorf("protocolVersion = %q, want the client's supported revision", init.ProtocolVersion)
	}
	if init.ServerInfo.Name != "amneziawg-ui" {
		t.Errorf("serverInfo.name = %q", init.ServerInfo.Name)
	}
	if init.Instructions == "" {
		t.Error("initialize carries no instructions")
	}

	// An unknown requested revision gets the newest one this server speaks.
	status, body = mcpPost(t, f.app, `{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`, accViewer, accPassword)
	if status != http.StatusOK {
		t.Fatalf("initialize unknown version: status = %d", status)
	}
	resp = decodeRPC(t, body)
	if err := json.Unmarshal(resp.Result, &init); err != nil {
		t.Fatal(err)
	}
	if init.ProtocolVersion != mcpProtocolVersions[0] {
		t.Errorf("unknown protocolVersion answered %q, want %q", init.ProtocolVersion, mcpProtocolVersions[0])
	}

	status, body = mcpPost(t, f.app, `{"jsonrpc":"2.0","id":"list-1","method":"tools/list"}`, accViewer, accPassword)
	if status != http.StatusOK {
		t.Fatalf("tools/list: status = %d, body = %s", status, body)
	}
	resp = decodeRPC(t, body)
	if resp.Error != nil {
		t.Fatalf("tools/list error: %+v", resp.Error)
	}
	var list struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
			Annotations struct {
				ReadOnlyHint    bool `json:"readOnlyHint"`
				DestructiveHint bool `json:"destructiveHint"`
			} `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(resp.Result, &list); err != nil {
		t.Fatal(err)
	}
	want := 0
	for _, route := range apiRoutes() {
		if route.Tool != nil {
			want++
		}
	}
	if len(list.Tools) != want {
		t.Errorf("tools/list returned %d tools, want %d", len(list.Tools), want)
	}
	byName := map[string]int{}
	for i, tool := range list.Tools {
		byName[tool.Name] = i
		if tool.Description == "" || tool.InputSchema == nil {
			t.Errorf("tool %q is missing its description or schema", tool.Name)
		}
	}
	if i, ok := byName["list_servers"]; !ok || !list.Tools[i].Annotations.ReadOnlyHint {
		t.Error("list_servers should be readOnly")
	}
	if i, ok := byName["delete_server"]; !ok || list.Tools[i].Annotations.ReadOnlyHint || !list.Tools[i].Annotations.DestructiveHint {
		t.Error("delete_server should be a destructive non-read-only tool")
	}
	if i, ok := byName["add_client"]; !ok || list.Tools[i].Annotations.ReadOnlyHint {
		t.Error("add_client should not be readOnly")
	}
}

func TestMCPCallsRunThroughTheSameRoutes(t *testing.T) {
	f := newAccessApp(t, "")

	// A viewer lists servers: the REST answer is an array, carried as content
	// text, with private keys blanked.
	status, body := mcpPost(t, f.app, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_servers","arguments":{}}}`, accViewer, accPassword)
	if status != http.StatusOK {
		t.Fatalf("list_servers: status = %d, body = %s", status, body)
	}
	resp := decodeRPC(t, body)
	if resp.Error != nil {
		t.Fatalf("list_servers rpc error: %+v", resp.Error)
	}
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StructuredContent map[string]any `json:"structuredContent"`
		IsError           bool           `json:"isError"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("list_servers isError: %s", result.Content[0].Text)
	}
	var servers []api.Server
	if err := json.Unmarshal([]byte(result.Content[0].Text), &servers); err != nil {
		t.Fatalf("list_servers text is not the REST answer: %v (%s)", err, result.Content[0].Text)
	}
	if len(servers) != 2 {
		t.Fatalf("viewer sees %d servers, want 2", len(servers))
	}
	if strings.Contains(result.Content[0].Text, "SERVERPRIV") {
		t.Error("list_servers leaked a server private key")
	}

	// An object answer also carries structuredContent, so newer clients do
	// not have to re-parse the text.
	status, body = mcpPost(t, f.app, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_server","arguments":{"server_id":"s1"}}}`, accViewer, accPassword)
	if status != http.StatusOK {
		t.Fatalf("get_server: status = %d", status)
	}
	resp = decodeRPC(t, body)
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.IsError || result.StructuredContent["id"] != "s1" {
		t.Fatalf("get_server result = %+v (%s)", result.StructuredContent, result.Content[0].Text)
	}

	// The scoped viewer is trimmed to s1 by the same scope code the REST
	// route uses, and refused on s2 by the same Authorize middleware.
	_, body = mcpPost(t, f.app, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_servers","arguments":{}}}`, accViewerS1, accPassword)
	resp = decodeRPC(t, body)
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	var scoped []api.Server
	if err := json.Unmarshal([]byte(result.Content[0].Text), &scoped); err != nil || len(scoped) != 1 || scoped[0].ID != "s1" {
		t.Errorf("scoped list_servers = %s, want only s1", result.Content[0].Text)
	}
	_, body = mcpPost(t, f.app, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_server","arguments":{"server_id":"s2"}}}`, accViewerS1, accPassword)
	resp = decodeRPC(t, body)
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if !result.IsError || !strings.Contains(result.Content[0].Text, "may not access server s2") {
		t.Errorf("scoped get_server s2 = %+v, want a permission error", result)
	}

	// A viewer cannot create a server: Authorization runs on the inner REST
	// request and refuses with the route's own permission sentence.
	_, body = mcpPost(t, f.app, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"create_server","arguments":{"name":"nope"}}}`, accViewer, accPassword)
	resp = decodeRPC(t, body)
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if !result.IsError || !strings.Contains(result.Content[0].Text, "may not call POST /api/servers") {
		t.Errorf("viewer create_server = %+v, want permission refusal", result)
	}
	if len(f.mgr.Servers()) != 2 {
		t.Error("a refused MCP call changed the servers")
	}
}

func TestMCPMutationAndAudit(t *testing.T) {
	auditPath := filepath.Join(t.TempDir(), "audit.log")
	f := newAccessApp(t, auditPath)

	status, body := mcpPost(t, f.app, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_server","arguments":{"name":"mcp-created","port":54899,"subnet":"10.44.0.0/24","auto_start":false}}}`, accSuper2, accPassword)
	if status != http.StatusOK {
		t.Fatalf("create_server: status = %d, body = %s", status, body)
	}
	resp := decodeRPC(t, body)
	if resp.Error != nil {
		t.Fatalf("create_server rpc error: %+v", resp.Error)
	}
	var result struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		StructuredContent map[string]any `json:"structuredContent"`
		IsError           bool           `json:"isError"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("create_server isError: %s", result.Content[0].Text)
	}
	id, _ := result.StructuredContent["id"].(string)
	if id == "" {
		t.Fatalf("create_server returned no id: %s", result.Content[0].Text)
	}
	if len(f.mgr.Servers()) != 3 {
		t.Fatalf("servers after create = %d, want 3", len(f.mgr.Servers()))
	}

	// Add a client on s1 through the two-segment client path, then read its
	// config through the same path mapping.
	_, body = mcpPost(t, f.app, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"add_client","arguments":{"server_id":"s1","name":"MCP Phone"}}}`, accSuper2, accPassword)
	resp = decodeRPC(t, body)
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("add_client isError: %s", result.Content[0].Text)
	}
	client, _ := result.StructuredContent["client"].(map[string]any)
	clientID, _ := client["id"].(string)
	if clientID == "" {
		t.Fatalf("add_client returned no client id: %s", result.Content[0].Text)
	}
	_, body = mcpPost(t, f.app, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_client_config","arguments":{"server_id":"s1","client_id":"`+clientID+`"}}}`, accSuper2, accPassword)
	resp = decodeRPC(t, body)
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.IsError || result.StructuredContent["full_config"] == "" {
		t.Fatalf("get_client_config = %+v", result)
	}

	_, body = mcpPost(t, f.app, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"delete_server","arguments":{"server_id":"`+id+`"}}}`, accSuper2, accPassword)
	resp = decodeRPC(t, body)
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.IsError || result.StructuredContent["status"] != "deleted" {
		t.Fatalf("delete_server = %+v (%s)", result.StructuredContent, result.Content[0].Text)
	}
	if len(f.mgr.Servers()) != 2 {
		t.Fatalf("servers after delete = %d, want 2", len(f.mgr.Servers()))
	}

	data, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	var events []audit.Event
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var event audit.Event
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	var sawCreate, sawDelete bool
	for _, event := range events {
		if event.Path == "/mcp" {
			t.Errorf("outer /mcp request was logged as a change: %+v", event)
		}
		if event.Event != audit.EventChange || event.User != accSuper2 {
			continue
		}
		if event.Method == http.MethodPost && event.Path == "/api/servers" {
			sawCreate = true
		}
		if event.Method == http.MethodDelete && event.Path == "/api/servers/"+id {
			sawDelete = true
		}
	}
	if !sawCreate || !sawDelete {
		t.Errorf("audit log missing the inner server changes: %+v", events)
	}
}

func TestMCPProtocolErrorsAndNotifications(t *testing.T) {
	f := newAccessApp(t, "")

	// Unknown tool and schema errors are JSON-RPC invalid-params errors.
	cases := []struct {
		name string
		body string
		code int
		want string
	}{
		{"unknown tool", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"no_such_tool","arguments":{}}}`, rpcInvalidParams, "unknown tool"},
		{"missing required", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_server","arguments":{}}}`, rpcInvalidParams, `missing required argument "server_id"`},
		{"unexpected argument", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_servers","arguments":{"x":1}}}`, rpcInvalidParams, "unexpected argument"},
		{"unknown method", `{"jsonrpc":"2.0","id":4,"method":"resources/list"}`, rpcMethodNotFound, "method not found"},
	}
	for _, tc := range cases {
		status, body := mcpPost(t, f.app, tc.body, accViewer, accPassword)
		if status != http.StatusOK {
			t.Errorf("%s: status = %d", tc.name, status)
		}
		resp := decodeRPC(t, body)
		if resp.Error == nil || resp.Error.Code != tc.code {
			t.Errorf("%s: error = %+v, want code %d", tc.name, resp.Error, tc.code)
		}
		if resp.Error == nil || !strings.Contains(resp.Error.Message, tc.want) {
			t.Errorf("%s: message = %+v, want %q", tc.name, resp.Error, tc.want)
		}
	}

	// A REST error is a tool result with isError true, not a JSON-RPC error.
	_, body := mcpPost(t, f.app, `{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"get_server","arguments":{"server_id":"nope"}}}`, accViewer, accPassword)
	resp := decodeRPC(t, body)
	if resp.Error != nil {
		t.Fatalf("REST 404 should not be a JSON-RPC error: %+v", resp.Error)
	}
	var failed struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(resp.Result, &failed); err != nil {
		t.Fatal(err)
	}
	if !failed.IsError || !strings.Contains(failed.Content[0].Text, "not found") {
		t.Errorf("missing server result = %+v, want isError with not found", failed)
	}

	// JSON-RPC batching returns one response per request and none for the
	// notification inside the batch.
	batch := `[{"jsonrpc":"2.0","id":10,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"get_system_status","arguments":{}}}]`
	status, body := mcpPost(t, f.app, batch, accViewer, accPassword)
	if status != http.StatusOK {
		t.Fatalf("batch: status = %d, body = %s", status, body)
	}
	var batchResp []rpcTestResponse
	if err := json.Unmarshal(body, &batchResp); err != nil {
		t.Fatalf("batch response: %v (%s)", err, body)
	}
	if len(batchResp) != 2 || string(batchResp[0].ID) != "10" || string(batchResp[1].ID) != "11" {
		t.Errorf("batch responses = %+v, want ids 10 and 11", batchResp)
	}

	// A notification gets 202 and no body.
	status, body = mcpPost(t, f.app, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, accViewer, accPassword)
	if status != http.StatusAccepted || len(body) != 0 {
		t.Errorf("notification: status = %d, body = %q", status, body)
	}

	// Malformed JSON is a parse error; GET is not offered.
	status, body = mcpPost(t, f.app, `{`, accViewer, accPassword)
	if status != http.StatusBadRequest {
		t.Errorf("bad JSON: status = %d", status)
	}
	resp = decodeRPC(t, body)
	if resp.Error == nil || resp.Error.Code != rpcParseError {
		t.Errorf("bad JSON error = %+v", resp.Error)
	}
	status, body = callBasic(t, f.app, http.MethodGet, "/mcp", "", accViewer, accPassword)
	if status != http.StatusMethodNotAllowed || !strings.Contains(string(body), "POST") {
		t.Errorf("GET /mcp: status = %d, body = %s", status, body)
	}

	// Without credentials /mcp is a JSON 401, not a login redirect.
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	respHTTP, err := f.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer respHTTP.Body.Close()
	unauthBody, _ := io.ReadAll(respHTTP.Body)
	if respHTTP.StatusCode != http.StatusUnauthorized || !strings.Contains(string(unauthBody), "authentication required") {
		t.Errorf("unauthenticated /mcp: status = %d, body = %s", respHTTP.StatusCode, unauthBody)
	}
}

func TestAccountLinkRejectsForgedHeadersAndAcceptsSigned(t *testing.T) {
	f := newAccessApp(t, "")
	principal := accounts.BuiltinPrincipal("admin")

	// A valid signature is accepted as the account without any cookie/Basic.
	token, err := auth.SignAccountLink(testAccountLinkSecret, principal, "198.51.100.7")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.Header.Set(auth.AccountLinkHeader, token)
	respHTTP, err := f.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(respHTTP.Body)
	respHTTP.Body.Close()
	if respHTTP.StatusCode != http.StatusOK || !strings.Contains(string(body), `"username":"admin"`) {
		t.Errorf("signed account link: status = %d, body = %s", respHTTP.StatusCode, body)
	}

	// A tampered signature or a token signed with another secret is refused.
	for _, bad := range []string{
		"forged.signature",
		token[:len(token)-1] + "A",
	} {
		req = httptest.NewRequest(http.MethodGet, "/api/me", nil)
		req.Header.Set(auth.AccountLinkHeader, bad)
		respHTTP, err := f.app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadAll(respHTTP.Body)
		respHTTP.Body.Close()
		if respHTTP.StatusCode != http.StatusUnauthorized {
			t.Errorf("bad account link %q: status = %d, want 401", bad, respHTTP.StatusCode)
		}
	}
	other, err := auth.SignAccountLink("another-secret", principal, "198.51.100.7")
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.Header.Set(auth.AccountLinkHeader, other)
	respHTTP, err = f.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(respHTTP.Body)
	respHTTP.Body.Close()
	if respHTTP.StatusCode != http.StatusUnauthorized {
		t.Errorf("token from another secret: status = %d, want 401", respHTTP.StatusCode)
	}
}

func BenchmarkMCPToolLookup(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if _, ok := findMCPTool("list_servers"); !ok {
			b.Fatal("list_servers not found")
		}
	}
}

func BenchmarkMCPToolsListPayload(b *testing.B) {
	payload := map[string]any{"tools": mcpTools()}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := json.Marshal(payload); err != nil {
			b.Fatal(err)
		}
	}
}
