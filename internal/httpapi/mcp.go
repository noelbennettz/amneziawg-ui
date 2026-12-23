package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/audit"
	"amneziawg-web-ui/internal/version"
)

// MCP over Streamable HTTP: POST /mcp with JSON-RPC 2.0.
//
// The endpoint is stateless and has no separate tool implementation. Every
// tool in tools/list is attached to a route in apiRoutes; tools/call turns the
// arguments into that route's method, path, query and JSON body and dispatches
// it back into the same Fiber app as the signed-in account (see
// mcp_dispatch.go). Authorization, scope filtering, redaction, validation and
// the audit log are therefore the REST API's own, and a route changed in
// routes.go changes the tool with it.

// mcpProtocolVersions lists the MCP revisions this server speaks, newest
// first. initialize echoes the client's revision when it is on the list and
// the newest one otherwise.
var mcpProtocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

const (
	mcpName         = "amneziawg-ui"
	mcpInstructions = "Tools call the panel's REST API under /api as the signed-in account: permissions and server scope apply exactly as they do in the panel. Config and link tools return private keys or connection secrets; treat their output as sensitive. Backup/restore, the audit log download, own-password change and download-only routes stay on REST."
)

// JSON-RPC error codes.
const (
	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
	rpcInternalError  = -32603
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpToolAnnotations struct {
	ReadOnlyHint    bool `json:"readOnlyHint"`
	DestructiveHint bool `json:"destructiveHint"`
	IdempotentHint  bool `json:"idempotentHint"`
	OpenWorldHint   bool `json:"openWorldHint"`
}

type mcpToolDescriptor struct {
	Name        string             `json:"name"`
	Description string             `json:"description"`
	InputSchema map[string]any     `json:"inputSchema"`
	Annotations mcpToolAnnotations `json:"annotations"`
}

type mcpContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type mcpCallResult struct {
	Content           []mcpContent `json:"content"`
	StructuredContent any          `json:"structuredContent,omitempty"`
	IsError           bool         `json:"isError"`
}

// mcpToolRoute is a route paired with its MCP tool projection.
type mcpToolRoute struct {
	route apiRoute
	tool  *mcpToolSpec
}

// The route table is fixed once the process starts, so the MCP name lookup and
// the tools/list descriptors are built once as well: tools/list is called on
// every agent connection and most of its cost was reconstructing immutable
// descriptors.
var (
	mcpIndexOnce       sync.Once
	mcpToolByName      map[string]mcpToolRoute
	mcpToolDescriptors []mcpToolDescriptor
)

func buildMCPIndex() {
	routes := apiRoutes()
	mcpToolByName = make(map[string]mcpToolRoute, len(routes))
	mcpToolDescriptors = make([]mcpToolDescriptor, 0, len(routes))
	for _, route := range routes {
		if route.Tool == nil {
			continue
		}
		mcpToolByName[route.Tool.Name] = mcpToolRoute{route: route, tool: route.Tool}
		readOnly := route.Method == http.MethodGet
		mcpToolDescriptors = append(mcpToolDescriptors, mcpToolDescriptor{
			Name:        route.Tool.Name,
			Description: route.Tool.Description,
			InputSchema: route.Tool.InputSchema,
			Annotations: mcpToolAnnotations{
				ReadOnlyHint:    readOnly,
				DestructiveHint: route.Tool.Destructive,
				IdempotentHint:  readOnly,
				OpenWorldHint:   false,
			},
		})
	}
}

// findMCPTool looks a tool up by name in the cached index.
func findMCPTool(name string) (mcpToolRoute, bool) {
	mcpIndexOnce.Do(buildMCPIndex)
	route, ok := mcpToolByName[name]
	return route, ok
}

// mcpTools returns the cached tools/list projection. The slice and its
// descriptors are immutable; handleRPC marshals them into each response.
func mcpTools() []mcpToolDescriptor {
	mcpIndexOnce.Do(buildMCPIndex)
	return mcpToolDescriptors
}

// mcp answers POST /mcp.
func (h *Handlers) mcp(c fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	// The outer protocol request is not an API change; each inner tool call
	// reaches the real REST route and is audited there (or not, for a GET).
	c.Locals(audit.SkipLocalKey, true)

	body := c.Body()
	if !json.Valid(body) {
		return c.Status(fiber.StatusBadRequest).JSON(rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &rpcError{Code: rpcParseError, Message: "parse error: body is not valid JSON"},
		})
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return c.Status(fiber.StatusBadRequest).JSON(rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &rpcError{Code: rpcParseError, Message: "parse error: empty body"},
		})
	}

	if trimmed[0] == '[' {
		var rawItems []json.RawMessage
		if err := json.Unmarshal([]byte(trimmed), &rawItems); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(rpcResponse{
				JSONRPC: "2.0", ID: json.RawMessage("null"),
				Error: &rpcError{Code: rpcParseError, Message: "parse error: " + err.Error()},
			})
		}
		if len(rawItems) == 0 {
			return c.Status(fiber.StatusOK).JSON(rpcResponse{
				JSONRPC: "2.0", ID: json.RawMessage("null"),
				Error: &rpcError{Code: rpcInvalidRequest, Message: "invalid request: empty batch"},
			})
		}
		responses := make([]rpcResponse, 0, len(rawItems))
		for _, item := range rawItems {
			resp, notification := h.handleRPC(c, item)
			if !notification {
				responses = append(responses, resp)
			}
		}
		if len(responses) == 0 {
			return c.Status(fiber.StatusAccepted).Send(nil)
		}
		return c.Status(fiber.StatusOK).JSON(responses)
	}

	resp, notification := h.handleRPC(c, json.RawMessage(trimmed))
	if notification {
		return c.Status(fiber.StatusAccepted).Send(nil)
	}
	return c.Status(fiber.StatusOK).JSON(resp)
}

// handleRPC dispatches one JSON-RPC message. notification is true when the
// message carried no id and must get no response.
func (h *Handlers) handleRPC(c fiber.Ctx, raw json.RawMessage) (rpcResponse, bool) {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return rpcErrorResponse(json.RawMessage("null"), rpcInvalidRequest, "invalid request: "+err.Error()), false
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		id := req.ID
		if len(id) == 0 {
			id = json.RawMessage("null")
		}
		return rpcErrorResponse(id, rpcInvalidRequest, "invalid request: jsonrpc must be 2.0 and method is required"), false
	}
	if len(req.ID) == 0 {
		// A notification: notifications/initialized and friends need no
		// action, and a request without an id must not get a response.
		return rpcResponse{}, true
	}

	switch req.Method {
	case "initialize":
		result := map[string]any{
			"protocolVersion": negotiateMCPVersion(req.Params),
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    mcpName,
				"version": version.Current().Version,
			},
			"instructions": mcpInstructions,
		}
		return rpcResultResponse(req.ID, result), false

	case "ping":
		return rpcResultResponse(req.ID, map[string]any{}), false

	case "tools/list":
		return rpcResultResponse(req.ID, map[string]any{"tools": mcpTools()}), false

	case "tools/call":
		result, rpcErr := h.mcpToolsCall(c, req.Params)
		if rpcErr != nil {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}, false
		}
		return rpcResultResponse(req.ID, result), false

	default:
		return rpcErrorResponse(req.ID, rpcMethodNotFound, "method not found: "+req.Method), false
	}
}

// mcpToolsCall handles tools/call params. Argument shape errors are
// JSON-RPC invalid-params errors; errors from the REST route are reported as
// a tool result with isError true.
func (h *Handlers) mcpToolsCall(c fiber.Ctx, params json.RawMessage) (mcpCallResult, *rpcError) {
	var in struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &in); err != nil {
		return mcpCallResult{}, &rpcError{Code: rpcInvalidParams, Message: "invalid params: " + err.Error()}
	}
	if in.Name == "" {
		return mcpCallResult{}, &rpcError{Code: rpcInvalidParams, Message: "invalid params: name is required"}
	}
	toolRoute, ok := findMCPTool(in.Name)
	if !ok {
		return mcpCallResult{}, &rpcError{Code: rpcInvalidParams, Message: "unknown tool: " + in.Name}
	}
	method, path, body, err := buildMCPRequest(toolRoute.route, toolRoute.tool, in.Arguments)
	if err != nil {
		return mcpCallResult{}, &rpcError{Code: rpcInvalidParams, Message: err.Error()}
	}
	status, respBody, err := h.dispatchAs(c, method, path, body)
	if err != nil {
		return mcpCallErrorResult("dispatch error: " + err.Error()), nil
	}
	text := string(respBody)
	if text == "" {
		text = fmtStatus(status)
	}
	result := mcpCallResult{
		Content: []mcpContent{{Type: "text", Text: text}},
		IsError: status < 200 || status >= 300,
	}
	if !result.IsError {
		var obj map[string]any
		if json.Unmarshal(respBody, &obj) == nil && obj != nil {
			result.StructuredContent = obj
		}
	}
	return result, nil
}

// negotiateMCPVersion echoes a revision the server knows, or the newest one.
func negotiateMCPVersion(params json.RawMessage) string {
	var in struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &in)
	for _, v := range mcpProtocolVersions {
		if in.ProtocolVersion == v {
			return v
		}
	}
	return mcpProtocolVersions[0]
}

func rpcResultResponse(id json.RawMessage, result any) rpcResponse {
	return rpcResponse{JSONRPC: "2.0", ID: id, Result: result}
}

func rpcErrorResponse(id json.RawMessage, code int, message string) rpcResponse {
	return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}}
}

// mcpMethodNotAllowed answers GET/DELETE /mcp: this server offers no SSE
// stream and no sessions, so POST is the only method.
func (h *Handlers) mcpMethodNotAllowed(c fiber.Ctx) error {
	c.Set("Allow", "POST")
	return c.Status(fiber.StatusMethodNotAllowed).JSON(map[string]string{
		"error": "MCP endpoint accepts POST only (Streamable HTTP, no SSE stream or session)",
	})
}

// mcpCallErrorResult is the tools/call shape for a REST refusal.
func mcpCallErrorResult(message string) mcpCallResult {
	return mcpCallResult{
		Content: []mcpContent{{Type: "text", Text: message}},
		IsError: true,
	}
}

// fmtStatus is a small helper used by dispatch errors.
func fmtStatus(status int) string {
	return fmt.Sprintf("HTTP %d", status)
}
