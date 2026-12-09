package auth

import (
	"crypto/subtle"
	"strings"

	"github.com/gofiber/fiber/v3"
)

// ControllerUser is the name a token-authenticated request carries into the
// audit log, so a change a central control panel made is told apart from the
// operator's own.
const ControllerUser = "controller"

// WithControllerToken accepts "Authorization: Bearer <token>" as a credential
// for the requests allow answers true for. In production allow is
// httpapi.ControllerAllowed, which is where the route table lives: the guard
// checks the secret, the API decides the scope.
//
// The token is a second credential, not a second account. It reaches the same
// manager through the same handlers, the audit log names it "controller", and
// it cannot change the panel's own settings or read its backup. An empty token,
// or a nil allow, leaves the panel exactly as it was.
func WithControllerToken(token string, allow func(method, path string) bool) Option {
	return func(a *Auth) {
		a.token = strings.TrimSpace(token)
		a.tokenAllow = allow
	}
}

// tokenAttempt is what the Authorization header says about the controller
// token. Four answers, because they lead to three different responses and only
// one of them is a credential.
type tokenAttempt int

const (
	// notControllerToken is every request that did not offer a Bearer
	// credential: no token configured, or another scheme.
	notControllerToken tokenAttempt = iota
	// controllerTokenWrong is a Bearer credential that is not the token. It
	// is refused like any other failed credential, and it deliberately does
	// not reach the login limiter: the limiter makes guessing a password
	// expensive, and a mistyped token must not lock an operator out of the
	// address it shares with the panel.
	controllerTokenWrong
	// controllerTokenOutOfScope is the right token asking for a route the
	// route table does not give it. That is a 403 naming the call, not a
	// 401: the credential was fine and the question was wrong.
	controllerTokenOutOfScope
	// controllerTokenAccepted is the credential and the route both.
	controllerTokenAccepted
)

// tokenAttempt reports what the request's Authorization header is worth.
//
// The comparison is constant time. The route check runs only after the secret
// matched, so a stranger cannot map the token's scope by watching timing.
func (a *Auth) tokenAttempt(c fiber.Ctx) tokenAttempt {
	if a.token == "" || a.tokenAllow == nil {
		return notControllerToken
	}

	const prefix = "bearer "
	header := c.Get(fiber.HeaderAuthorization)
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return notControllerToken
	}
	offered := strings.TrimSpace(header[len(prefix):])
	if subtle.ConstantTimeCompare([]byte(offered), []byte(a.token)) != 1 {
		return controllerTokenWrong
	}
	if !a.tokenAllow(c.Method(), c.Path()) {
		return controllerTokenOutOfScope
	}
	return controllerTokenAccepted
}
