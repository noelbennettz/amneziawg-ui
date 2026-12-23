package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/accounts"
	"amneziawg-web-ui/internal/audit"
)

// In-process account link: how the MCP endpoint runs a tool against this
// panel's own REST routes without copying a handler or re-checking a password.
//
// The outer /mcp request is authenticated normally by the guard. The MCP
// handler then signs the already-known account principal (plus the client
// address) with a secret generated once per process and sends the request
// back through the same Fiber app. The guard accepts that header only when
// the HMAC matches, and attaches the principal exactly as a session or Basic
// credential would: Authorize, the handlers, scope trimming and the audit
// middleware all see an ordinary account request. Nothing outside the process
// knows the secret, and the header never crosses a network.

// AccountLinkHeader carries the signed payload of an in-process tool call.
const AccountLinkHeader = "X-Amnezia-Account-Link"

// AccountLinkIP is the audit address when a payload carries none.
const AccountLinkIP = "mcp"

// accountLinkLocalKey marks a request already verified by the account link so
// CSRF can exempt it without verifying the HMAC a second time.
const accountLinkLocalKey = "auth.accountLink"

type accountLinkPayload struct {
	Principal accounts.Principal `json:"principal"`
	IP        string             `json:"ip,omitempty"`
}

// WithAccountLink enables the in-process account link for the MCP dispatcher.
// An empty secret leaves the panel exactly as it was.
func WithAccountLink(secret string) Option {
	return func(a *Auth) { a.accountLinkSecret = strings.TrimSpace(secret) }
}

// SignAccountLink builds the header value httpapi's MCP dispatcher sends.
// The principal's permissions and scope are carried as they are; the REST
// access rule still decides whether the route accepts them.
func SignAccountLink(secret string, principal accounts.Principal, ip string) (string, error) {
	if secret == "" {
		return "", fiber.ErrInternalServerError
	}
	raw, err := json.Marshal(accountLinkPayload{Principal: principal, IP: ip})
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	signature := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + signature, nil
}

// accountLink verifies the header and returns its payload.
func (a *Auth) accountLink(c fiber.Ctx) (accountLinkPayload, bool) {
	if a.accountLinkSecret == "" {
		return accountLinkPayload{}, false
	}
	token := c.Get(AccountLinkHeader)
	if token == "" {
		return accountLinkPayload{}, false
	}
	payloadText, signatureText, ok := strings.Cut(token, ".")
	if !ok || payloadText == "" || signatureText == "" {
		return accountLinkPayload{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(payloadText)
	if err != nil {
		return accountLinkPayload{}, false
	}
	signature, err := base64.RawURLEncoding.DecodeString(signatureText)
	if err != nil {
		return accountLinkPayload{}, false
	}
	mac := hmac.New(sha256.New, []byte(a.accountLinkSecret))
	mac.Write([]byte(payloadText))
	if subtle.ConstantTimeCompare(signature, mac.Sum(nil)) != 1 {
		return accountLinkPayload{}, false
	}
	var p accountLinkPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return accountLinkPayload{}, false
	}
	if p.Principal.Username == "" || p.Principal.Controller {
		return accountLinkPayload{}, false
	}
	return p, true
}

// accountLinkGranted attaches the signed-in account and continues, with the
// same locals the normal authentication branch sets.
func (a *Auth) accountLinkGranted(c fiber.Ctx, p accountLinkPayload) error {
	c.Locals(accountLinkLocalKey, true)
	c.Locals(UserLocalKey, p.Principal.Username)
	ip := p.IP
	if ip == "" {
		ip = AccountLinkIP
	}
	c.Locals(audit.IPLocalKey, ip)
	c.Locals(PrincipalLocalKey, p.Principal)
	return c.Next()
}
