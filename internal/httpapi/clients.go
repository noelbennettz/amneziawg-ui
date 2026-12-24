package httpapi

import (
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/accounts"
	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/auth"
	"amneziawg-web-ui/internal/manager"
	"amneziawg-web-ui/internal/panel"
	"amneziawg-web-ui/internal/wgconf"
)

// includeClientConfig says whether a response may hand out the rendered
// client .conf (and therefore its private key). That is a read permission of
// its own: a write permission alone must not become a way around it. Controller
// token/link requests have no account principal and keep their route-table
// scope, and unrestricted accounts with client_config.view keep the old shape.
func includeClientConfig(c fiber.Ctx) bool {
	principal, ok := auth.Principal(c)
	if !ok {
		return true
	}
	return principal.Has(accounts.PermClientConfigView)
}

func (h *Handlers) getServerClients(c fiber.Ctx) error {
	id := c.Params("id")
	// A client list is the one place an unknown server used to answer 200
	// with an empty list. Every other route names the missing server; a
	// stale ID should not read as "this server has no clients".
	if _, ok := h.mgr.Server(id); !ok {
		return fail(c, fmt.Errorf("server %s: %w", id, manager.ErrNotFound))
	}
	return c.JSON(redactClients(h.mgr.Clients(id)))
}

func (h *Handlers) getAllClients(c fiber.Ctx) error {
	return c.JSON(filterClients(c, redactClients(h.mgr.Clients(""))))
}

func (h *Handlers) addClient(c fiber.Ctx) error {
	id := c.Params("id")
	var req api.AddClientRequest
	if err := decode(c, &req); err != nil {
		return fail(c, err)
	}
	if req.Name == "" {
		req.Name = "New Client"
	}

	client, configContent, err := h.mgr.AddClient(id, req)
	if err != nil {
		return fail(c, err)
	}
	if !includeClientConfig(c) {
		configContent = ""
	}
	return c.JSON(api.ClientResult{Client: redactClientPtr(client), Config: configContent})
}

func (h *Handlers) deleteClient(c fiber.Ctx) error {
	id := c.Params("id")
	clientID := c.Params("clientId")
	if err := h.mgr.DeleteClient(id, clientID); err != nil {
		return fail(c, err)
	}
	return c.JSON(api.ActionResult{Status: "deleted", ServerID: id, ClientID: clientID})
}

func (h *Handlers) updateClientAllowedIPs(c fiber.Ctx) error {
	id := c.Params("id")
	clientID := c.Params("clientId")
	var req api.UpdateAllowedIPsRequest
	if err := decode(c, &req); err != nil {
		return fail(c, err)
	}
	client, cfg, err := h.mgr.UpdateClientAllowedIPs(id, clientID, req.AllowedIPs)
	if err != nil {
		return fail(c, err)
	}
	if !includeClientConfig(c) {
		cfg = ""
	}
	return c.JSON(api.ClientResult{Client: redactClientPtr(client), Config: cfg})
}

func (h *Handlers) updateClientISettings(c fiber.Ctx) error {
	id := c.Params("id")
	clientID := c.Params("clientId")
	var req api.UpdateISettingsRequest
	if err := decode(c, &req); err != nil {
		return fail(c, err)
	}
	client, cfg, err := h.mgr.UpdateClientISettings(id, clientID, req.ApplyISettings, req.ISettings)
	if err != nil {
		return fail(c, err)
	}
	if !includeClientConfig(c) {
		cfg = ""
	}
	return c.JSON(api.ClientResult{Client: redactClientPtr(client), Config: cfg})
}

func (h *Handlers) downloadClientConfig(c fiber.Ctx) error {
	id := c.Params("id")
	clientID := c.Params("clientId")

	client, ok := h.mgr.Client(id, clientID)
	if !ok {
		return fail(c, fmt.Errorf("client %s: %w", clientID, manager.ErrNotFound))
	}
	configContent, err := h.mgr.ClientConfig(id, clientID, true)
	if err != nil {
		return fail(c, err)
	}

	// Both names are sanitised on the way in, but this one goes into a
	// quoted header value, so it is not left to that alone.
	filename := fmt.Sprintf("%s_%s.conf", wgconf.SanitizeName(client.Name, "client"), wgconf.SanitizeName(client.ServerName, "server"))
	c.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Set("Content-Type", "text/plain; charset=utf-8")
	return c.SendString(configContent)
}

// downloadClientQR renders the client's clean config as a QR code PNG. The
// client is looked up by ID under client_config.view, so the private key
// stays out of the request URL and out of reverse-proxy access logs.
func (h *Handlers) downloadClientQR(c fiber.Ctx) error {
	configContent, err := h.mgr.ClientConfig(c.Params("id"), c.Params("clientId"), false)
	if err != nil {
		return fail(c, err)
	}
	png, err := panel.QRPNG(configContent)
	if err != nil {
		return err
	}
	c.Set(fiber.HeaderContentType, "image/png")
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.Send(png)
}

func (h *Handlers) getClientAmneziaLink(c fiber.Ctx) error {
	vpnURL, err := h.mgr.ClientLink(c.Params("id"), c.Params("clientId"))
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(api.AmneziaLink{VPNURL: vpnURL})
}

func (h *Handlers) getClientConfigBoth(c fiber.Ctx) error {
	id := c.Params("id")
	clientID := c.Params("clientId")

	client, ok := h.mgr.Client(id, clientID)
	if !ok {
		return fail(c, fmt.Errorf("client %s: %w", clientID, manager.ErrNotFound))
	}
	clean, err := h.mgr.ClientConfig(id, clientID, false)
	if err != nil {
		return fail(c, err)
	}
	full, err := h.mgr.ClientConfig(id, clientID, true)
	if err != nil {
		return fail(c, err)
	}

	suspendAtReadable := ""
	if client.SuspendAt != nil {
		suspendAtReadable = time.Unix(int64(*client.SuspendAt), 0).UTC().String()
	}

	return c.JSON(api.ClientConfigs{
		ServerID:          id,
		ClientID:          clientID,
		ClientName:        client.Name,
		CleanConfig:       clean,
		FullConfig:        full,
		CleanLength:       len(clean),
		FullLength:        len(full),
		CreatedAt:         client.CreatedAt,
		CreatedAtReadable: time.Unix(int64(client.CreatedAt), 0).UTC().String(),
		SuspendAt:         client.SuspendAt,
		SuspendAtReadable: suspendAtReadable,
		TrafficLimit:      client.TrafficLimit,
		TrafficUsed:       client.TrafficUsed,
	})
}

func (h *Handlers) updateClient(c fiber.Ctx) error {
	id := c.Params("id")
	clientID := c.Params("clientId")
	var req api.UpdateClientRequest
	if err := decode(c, &req); err != nil {
		return fail(c, err)
	}
	// Resetting the accounting counter is the clients.state operation
	// (reset-traffic), not a field of an ordinary edit; without this check a
	// clients.update account could zero or inflate traffic_used and suspend
	// or unsuspend a client by quota.
	if req.TrafficUsed != nil {
		if principal, ok := auth.Principal(c); ok && !principal.Has(accounts.PermClientsState) {
			return respond(c, fiber.StatusForbidden, api.ErrorResponse{
				Error: "this account may not change a client's traffic counter without clients.state",
			})
		}
	}
	client, cfg, err := h.mgr.UpdateClient(id, clientID, req)
	if err != nil {
		return fail(c, err)
	}
	if !includeClientConfig(c) {
		cfg = ""
	}
	return c.JSON(api.ClientResult{Client: redactClientPtr(client), Config: cfg})
}

func (h *Handlers) suspendClient(c fiber.Ctx) error {
	id := c.Params("id")
	clientID := c.Params("clientId")
	msg, err := h.mgr.SuspendClient(id, clientID)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(api.ActionResult{Status: "suspended", ServerID: id, ClientID: clientID, Message: msg})
}

func (h *Handlers) activateClient(c fiber.Ctx) error {
	id := c.Params("id")
	clientID := c.Params("clientId")
	msg, err := h.mgr.ActivateClient(id, clientID)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(api.ActionResult{Status: "activated", ServerID: id, ClientID: clientID, Message: msg})
}

func (h *Handlers) resetClientTraffic(c fiber.Ctx) error {
	id := c.Params("id")
	clientID := c.Params("clientId")
	client, msg, err := h.mgr.ResetClientTraffic(id, clientID)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(api.ClientResult{Client: redactClientPtr(client), Message: msg})
}

func (h *Handlers) updateClientSuspendTime(c fiber.Ctx) error {
	id := c.Params("id")
	clientID := c.Params("clientId")

	var req api.UpdateSuspendTimeRequest
	if err := decode(c, &req); err != nil {
		return fail(c, err)
	}

	var ts *float64
	if req.SuspendAt != nil && *req.SuspendAt != "" {
		when, err := manager.ParseSuspendAt(*req.SuspendAt)
		if err != nil {
			return fail(c, err)
		}
		ts = &when
	}

	client, msg, err := h.mgr.UpdateClientSuspendTime(id, clientID, ts)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(api.ClientResult{Client: redactClientPtr(client), Message: msg})
}
