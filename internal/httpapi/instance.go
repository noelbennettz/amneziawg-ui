package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/version"
	"amneziawg-web-ui/web-ui/api"
)

// controllerCapabilities is what GET /api/instance advertises to a central
// control panel: one entry per area of the REST API a controller may drive.
// The list is kept by hand next to RegisterRoutes on purpose - a capability
// that appeared before its routes would make a controller call something this
// build does not serve, and the point of the document is to be believed.
var controllerCapabilities = []string{
	"servers",
	"clients",
	"traffic",
	"settings",
	"diagnostics",
	"backup",
}

// getInstance answers the instance document: the stable ID, the build, the
// counts, and the capabilities a central control panel may plan against.
//
// The surface is reserved and read-only in this release; writes stay on the
// existing REST API, reached with the same credentials. WEB_UI_CONTROLLER is
// the operator's opt-in: without it the route answers 403 rather than
// pretending the installation is not there, because a controller that
// enrolled an instance by mistake should be told why.
func (h *Handlers) getInstance(c fiber.Ctx) error {
	if !h.mgr.ControllerMode() {
		return respond(c, fiber.StatusForbidden, api.ErrorResponse{
			Error: "controller mode is off: start the panel with WEB_UI_CONTROLLER=true to publish this instance",
		})
	}

	status := h.mgr.SystemStatus()
	build := version.Current()

	return c.JSON(api.InstanceInfo{
		InstanceID:    status.InstanceID,
		APIVersion:    api.ControllerAPIVersion,
		Version:       build.Version,
		Commit:        build.Commit,
		TotalServers:  status.TotalServers,
		TotalClients:  status.TotalClients,
		ActiveServers: status.ActiveServers,
		UptimeSeconds: status.UptimeSeconds,
		Capabilities:  append([]string(nil), controllerCapabilities...),
		// The switch is on by definition here; the write routes are the part
		// that a later release adds, and this flag is how a controller knows
		// whether to look for them.
		Controller: api.InstanceController{Enabled: true, ReadOnly: true},
	})
}
