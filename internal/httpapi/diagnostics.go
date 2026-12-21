package httpapi

import (
	"fmt"
	"os"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/config"
	"amneziawg-web-ui/internal/manager"
)

// The diagnostics page and the two files it lets the operator take away.

// getDiagnostics runs the checks. The forwarded header is passed in rather
// than read by the manager: whether a proxy is really in front is a property
// of the request that arrived, and the manager should not have to guess.
func (h *Handlers) getDiagnostics(c fiber.Ctx) error {
	return c.JSON(filterDiagnostics(c, h.mgr.Diagnostics(c.Get(fiber.HeaderXForwardedFor))))
}

// auditLogLimit is how much of the file a download carries. The log rotates by
// age, but an old one can still be tens of megabytes, and the interesting part
// is the end.
const auditLogLimit = 5 << 20

// downloadAuditLog hands out the security log. It is the one file the
// diagnostics page points at, so it should be reachable from there rather than
// only from a shell.
func (h *Handlers) downloadAuditLog(c fiber.Ctx) error {
	data, err := os.ReadFile(config.AuditFile)
	if err != nil {
		if os.IsNotExist(err) {
			return fail(c, fmt.Errorf("the audit log is off, or nothing has been recorded yet: %w", manager.ErrNotFound))
		}
		return fail(c, err)
	}
	if len(data) > auditLogLimit {
		data = data[len(data)-auditLogLimit:]
	}

	c.Set("Content-Disposition", `attachment; filename="audit.log"`)
	c.Set("Content-Type", "text/plain; charset=utf-8")
	return c.Send(data)
}
