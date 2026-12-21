package httpapi

import (
	"fmt"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/api"
)

func (h *Handlers) getServers(c fiber.Ctx) error {
	servers := filterServers(c, h.mgr.Servers())
	for i := range servers {
		servers[i] = redactServer(servers[i])
	}
	return c.JSON(servers)
}

func (h *Handlers) createServer(c fiber.Ctx) error {
	var req api.CreateServerRequest
	if err := decode(c, &req); err != nil {
		return fail(c, err)
	}
	srv, err := h.mgr.CreateServer(req)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(redactServer(*srv))
}

// importServer takes a server .conf from another installation and adds it as a
// server, peers included.
func (h *Handlers) importServer(c fiber.Ctx) error {
	var req api.ImportServerRequest
	if err := decode(c, &req); err != nil {
		return fail(c, err)
	}
	srv, err := h.mgr.ImportServer(req)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(redactServer(*srv))
}

// updateServer changes the settings an existing server can change without
// being recreated: its endpoint, its resolvers, its MTU and its auto-start.
func (h *Handlers) updateServer(c fiber.Ctx) error {
	var req api.UpdateServerRequest
	if err := decode(c, &req); err != nil {
		return fail(c, err)
	}
	srv, err := h.mgr.UpdateServer(c.Params("id"), req)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(redactServer(*srv))
}

func (h *Handlers) deleteServer(c fiber.Ctx) error {
	id := c.Params("id")
	if err := h.mgr.DeleteServer(id); err != nil {
		return fail(c, err)
	}
	return c.JSON(api.ActionResult{Status: "deleted", ServerID: id})
}

func (h *Handlers) startServer(c fiber.Ctx) error {
	id := c.Params("id")
	if err := h.mgr.StartServer(id); err != nil {
		return fail(c, err)
	}
	return c.JSON(api.ActionResult{Status: "started", ServerID: id})
}

func (h *Handlers) stopServer(c fiber.Ctx) error {
	id := c.Params("id")
	if err := h.mgr.StopServer(id); err != nil {
		return fail(c, err)
	}
	return c.JSON(api.ActionResult{Status: "stopped", ServerID: id})
}

func (h *Handlers) getServerConfig(c fiber.Ctx) error {
	cfg, err := h.mgr.ServerConfig(c.Params("id"))
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(cfg)
}

func (h *Handlers) downloadServerConfig(c fiber.Ctx) error {
	cfg, err := h.mgr.ServerConfig(c.Params("id"))
	if err != nil {
		return fail(c, err)
	}
	c.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.conf"`, cfg.Interface))
	c.Set("Content-Type", "text/plain; charset=utf-8")
	return c.SendString(cfg.ConfigContent)
}

func (h *Handlers) getServerInfo(c fiber.Ctx) error {
	info, err := h.mgr.ServerInfo(c.Params("id"))
	if err != nil {
		return fail(c, err)
	}
	info.Clients = redactClients(info.Clients)
	return c.JSON(info)
}

// getTraffic is what the page polls: every counter it shows in one
// response, so a refresh costs one request rather than one per server.
func (h *Handlers) getTraffic(c fiber.Ctx) error {
	return c.JSON(filterTraffic(c, h.mgr.TrafficSnapshot()))
}
