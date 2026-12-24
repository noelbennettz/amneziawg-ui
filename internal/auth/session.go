package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/accounts"
)

// A session is a token the server can check without keeping anything: the
// payload is the user and the expiry, and the signature is an HMAC over both.
// The value is "<payload>.<signature>", both base64url, so it survives a cookie
// header as it is.

// sessionV2 prefixes a managed account's token payload. The built-in
// administrator's payload keeps its historical shape (user|expiry|nonce) so
// cookies minted before managed accounts existed keep verifying; a managed
// username is base64url-encoded because a username may legitimately contain
// the "|" the fields are separated with.
const sessionV2 = "v2|"

// sessionV1 prefixes a built-in administrator payload whose username contains
// the "|" the legacy user|expiry|nonce format uses as its delimiter. The name is
// base64url-encoded so such a login works instead of producing a cookie the
// parser rejects.
const sessionV1 = "v1|"

// issueFor returns the token a login at now is worth for the principal.
//
// The payload carries a random nonce as well as the user and the expiry: two
// logins in the same second would otherwise produce the same token, which
// makes a session impossible to tell from another one - and impossible to
// revoke on its own. A managed account also carries its session version, so a
// password, role or scope change ends every cookie it had.
func (a *Auth) issueFor(principal accounts.Principal, now time.Time) string {
	expiry := strconv.FormatInt(now.Add(SessionTTL).Unix(), 10)
	nonce := newToken()
	payload := principal.Username + "|" + expiry + "|" + nonce
	if principal.Builtin && !principal.Controller && strings.Contains(principal.Username, "|") {
		payload = sessionV1 + base64.RawURLEncoding.EncodeToString([]byte(principal.Username)) +
			"|" + expiry + "|" + nonce
	}
	if !principal.Builtin && !principal.Controller {
		payload = sessionV2 + base64.RawURLEncoding.EncodeToString([]byte(principal.Username)) +
			"|" + expiry + "|" + nonce + "|" + strconv.FormatUint(principal.SessionVersion, 10) +
			"|" + principal.UserID
	}

	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + a.sign(payload)
}

// sessionPrincipal reports whether token was signed by this guard, names a
// current account, and has not expired at now, and returns the account it
// belongs to. Anything malformed is simply not a session: every early return
// is a rejection, so a truncated or hand-written cookie costs no more than an
// absent one.
func (a *Auth) sessionPrincipal(token string, now time.Time) (accounts.Principal, bool) {
	if token == "" {
		return accounts.Principal{}, false
	}

	encoded, signature, ok := strings.Cut(token, ".")
	if !ok {
		return accounts.Principal{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return accounts.Principal{}, false
	}
	// The comparison is the one thing that must not leak: a token is
	// accepted only when its signature is byte for byte the one this key
	// produces over this payload.
	if !hmac.Equal([]byte(signature), []byte(a.sign(string(payload)))) {
		return accounts.Principal{}, false
	}

	raw := string(payload)
	if strings.HasPrefix(raw, sessionV1) {
		parts := strings.Split(raw, "|")
		if len(parts) == 4 {
			userBytes, userErr := base64.RawURLEncoding.DecodeString(parts[1])
			expires, expiryErr := strconv.ParseInt(parts[2], 10, 64)
			if userErr == nil && expiryErr == nil && now.Before(time.Unix(expires, 0)) && string(userBytes) == a.users.User() {
				return accounts.BuiltinPrincipal(string(userBytes)), true
			}
		}
		return accounts.Principal{}, false
	}
	if strings.HasPrefix(raw, sessionV2) && a.accounts != nil {
		// v2|base64url(user)|expiry|nonce|version|account-id for a managed
		// account. The id binds the cookie to the account itself, so a
		// deleted name recreated later cannot inherit an old cookie even if
		// its version number were ever reused. Only parse it when its shape
		// fits; otherwise a built-in administrator whose own name happens to
		// start with "v2" still has the legacy payload and is read below.
		parts := strings.Split(raw, "|")
		if len(parts) == 6 {
			userBytes, userErr := base64.RawURLEncoding.DecodeString(parts[1])
			expires, expiryErr := strconv.ParseInt(parts[2], 10, 64)
			version, versionErr := strconv.ParseUint(parts[4], 10, 64)
			if userErr == nil && expiryErr == nil && versionErr == nil {
				if !now.Before(time.Unix(expires, 0)) {
					return accounts.Principal{}, false
				}
				account, ok := a.accounts.Find(string(userBytes))
				if !ok || account.ID != parts[5] || account.Disabled || account.SessionVersion != version {
					return accounts.Principal{}, false
				}
				return account.Principal(), true
			}
		}
	}

	// The built-in administrator: user|expiry|nonce, or the user|expiry a
	// release before the nonce wrote, still accepted after an upgrade.
	parts := strings.Split(raw, "|")
	if len(parts) < 2 || len(parts) > 3 {
		return accounts.Principal{}, false
	}
	user, deadline := parts[0], parts[1]
	expires, err := strconv.ParseInt(deadline, 10, 64)
	if err != nil || !now.Before(time.Unix(expires, 0)) {
		return accounts.Principal{}, false
	}
	if user != a.users.User() {
		return accounts.Principal{}, false
	}
	return accounts.BuiltinPrincipal(user), true
}

// sign is the MAC over a payload, in the encoding the token carries it.
func (a *Auth) sign(payload string) string {
	key := a.key()
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte(payload))

	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// setSessionFor hands the browser the cookie a successful login is worth.
func (a *Auth) setSessionFor(c fiber.Ctx, principal accounts.Principal) {
	now := a.now()
	c.Cookie(&fiber.Cookie{
		Name:  CookieName,
		Value: a.issueFor(principal, now),
		Path:  "/",
		// Expires matches the expiry inside the token, so the browser and
		// the server let go of the session at the same moment.
		Expires:  now.Add(SessionTTL),
		HTTPOnly: true,
		// Secure follows WEB_UI_SECURE_COOKIE and, when that is left alone,
		// the request: the panel is normally reached over plain HTTP with a
		// TLS proxy in front of it, and a Secure cookie there is one the
		// browser silently drops.
		Secure: a.cookieSecure(c),
		// Strict: no other site gets to send this cookie, not even by
		// navigating the browser here. The cost is a redirect through
		// /login when someone follows a link from elsewhere, which the
		// login page turns straight back around.
		SameSite: fiber.CookieSameSiteStrictMode,
	})
}

// clearSession deletes the cookie.
func (a *Auth) clearSession(c fiber.Ctx) {
	c.Cookie(&fiber.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HTTPOnly: true,
		Secure:   a.cookieSecure(c),
		SameSite: fiber.CookieSameSiteStrictMode,
	})
}
