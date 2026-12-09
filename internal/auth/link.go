package auth

import (
	"crypto/subtle"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/audit"
)

// The command channel of a push-mode installation has no socket. The panel
// hands work back with the beat, the installation executes it against itself,
// and the token that authenticated the beat is deliberately not an inbound
// credential - that is the whole reason a push node can sit behind NAT without
// publishing a port. So the executor carries a secret this process generated at
// startup and nothing outside it can know, and the guard treats a request
// bearing it as the controller, with the same scope table as the token.
//
// It is not a second authentication scheme: the header never crosses a network,
// the secret is written nowhere, and a command cannot set a header - so the
// only thing that can produce it is the code that just read the command.

// LinkHeader is where the in-process executor puts the shared secret. The name
// says what it is rather than looking like a credential a client would have.
const LinkHeader = "X-Amnezia-Controller-Link"

// LinkIP is the address the audit log records for a request the link made: it
// came from inside the process, and pretending it came from an address would be
// a lie the log does not need.
const LinkIP = "controller-link"

// WithControllerLink lets the process authenticate its own requests on behalf
// of a push-mode panel, with the same scope the controller token has. An empty
// secret, or a nil allow, leaves the guard exactly as it was.
func WithControllerLink(secret string, allow func(method, path string) bool) Option {
	return func(a *Auth) {
		a.linkSecret = secret
		a.linkAllow = allow
	}
}

// linkValid reports whether the request carries the link secret. The comparison
// is constant time for the same reason the token's is: a comparator that stops
// early tells the caller how much of the guess was right.
func (a *Auth) linkValid(c fiber.Ctx) bool {
	if a.linkSecret == "" {
		return false
	}
	offered := c.Get(LinkHeader)
	if offered == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(offered), []byte(a.linkSecret)) == 1
}

// linkGranted is the branch the middleware takes for a link request: the scope
// table decides, the audit log names the controller, and identity is set so the
// handlers downstream behave exactly as they do for a token call.
func (a *Auth) linkGranted(c fiber.Ctx) error {
	if a.linkAllow == nil || !a.linkAllow(c.Method(), c.Path()) {
		// The executor checks the table before it asks, so this is the
		// second line rather than the first: a command that somehow got
		// past it still cannot reach settings, the audit log or backup.
		a.audit.Record(audit.Event{
			Event:  audit.EventScopeRejected,
			User:   ControllerUser,
			IP:     LinkIP,
			Method: c.Method(),
			Path:   c.Path(),
			Status: fiber.StatusForbidden,
		})
		return c.Status(fiber.StatusForbidden).JSON(api.ErrorResponse{
			Error: "a controller command may not call " + c.Method() + " " + c.Path(),
		})
	}
	c.Locals(UserLocalKey, ControllerUser)
	c.Locals(audit.IPLocalKey, LinkIP)
	return c.Next()
}
