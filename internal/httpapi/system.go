package httpapi

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/version"
	"amneziawg-web-ui/internal/wgconf"
)

// containerUptime is the open health check. PID 1's /proc entry was created
// when the container started, so its modification time is the boot time.
func (h *Handlers) containerUptime(c fiber.Ctx) error {
	info, err := os.Stat("/proc/1/cmdline")
	if err != nil {
		return c.SendString("Container Uptime: unknown")
	}
	uptime := int64(time.Since(info.ModTime()).Seconds())
	d := uptime / 86400
	h2 := (uptime % 86400) / 3600
	m2 := (uptime % 3600) / 60
	s2 := uptime % 60
	return c.SendString(fmt.Sprintf("Container Uptime: %dd %dh %dm %ds", d, h2, m2, s2))
}

func (h *Handlers) getDefaultISettings(c fiber.Ctx) error {
	return c.JSON(wgconf.DefaultISettings())
}

// obfuscationParams rolls one legal parameter set for the create form's
// generate button, at the MTU that form holds at that moment. It is a read: no
// server is created and nothing is stored, so a click that is never submitted
// leaves no trace.
func (h *Handlers) obfuscationParams(c fiber.Ctx) error {
	mtu, _ := strconv.Atoi(c.Query("mtu"))
	return c.JSON(h.mgr.RollObfuscationParams(mtu))
}

func (h *Handlers) systemStatus(c fiber.Ctx) error {
	return c.JSON(h.scopedStatus(c, h.mgr.SystemStatus()))
}

// buildInfo answers the running build's identity: the release, the commit it
// was made from, when, and with which Go. It sits behind the login with the
// rest of the API - the answer is the first thing a bug report asks for, and
// nothing on a public port needs to know which commit is running.
func (h *Handlers) buildInfo(c fiber.Ctx) error {
	return c.JSON(version.Current())
}

func (h *Handlers) refreshIP(c fiber.Ctx) error {
	address, err := h.mgr.RefreshPublicIP()
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(api.PublicIP{Address: address})
}

func (h *Handlers) iptablesTest(c fiber.Ctx) error {
	serverID := c.Query("server_id")
	if serverID == "" {
		return respond(c, fiber.StatusBadRequest,
			api.ErrorResponse{Error: "server_id parameter required"})
	}
	result, err := h.mgr.IPTablesCheck(serverID)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(result)
}
