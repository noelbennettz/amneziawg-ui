package auth

import (
	"bytes"
	_ "embed"
	"html/template"
	"net/url"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/adminpw"
	"amneziawg-web-ui/internal/audit"
)

// loginPage is the whole of the page: one form, its stylesheet and nothing
// external, so it renders on a host with no route to the internet and without
// a byte of javascript.
//
//go:embed login.html
var loginPage string

// loginTemplate is parsed once at startup. A failure here is a programming
// error - the template is a constant - so it panics rather than leaving the
// panel with no way in.
var loginTemplate = template.Must(template.New("login").Parse(loginPage))

// pageData is what the template is given.
type pageData struct {
	// Next is where the browser goes after a successful login: the path it
	// asked for before it was sent here.
	Next string
	// CSRF is the double-submit token the form carries back.
	CSRF string
	// Failed is set after a wrong credential, and puts the error above the
	// form.
	Failed bool
	// RateLimited is set when the address has failed too often, and shows the
	// wait instead of the wrong-password message.
	RateLimited bool
	// TOTP draws the authentication-code field, and selects the failure
	// message that mentions it. Set from the guard, not by the handler: the
	// form is only offered a second field when there is a second factor.
	TOTP bool
	// Text is the page's wording, in the language the browser asked for.
	Text loginText
	// Setup marks the first-run page: the form asks for a new password twice
	// and posts it with the token, instead of asking for a login.
	Setup *setupText
	// ChooseUser draws the login-name field on that page. It is set when the
	// deployment configured no name, so the page is where one is chosen; a
	// panel started with WEB_UI_USER already has it.
	ChooseUser bool
	// UserValue is what was typed in that field, so a rejected password does
	// not also throw the name away.
	UserValue string
	// Token is the first-run token the form carries back.
	Token string
	// Expired marks a setup link that is missing, wrong or past its window:
	// the page says so and offers no form.
	Expired bool
	// Problem is what was wrong with the password that was submitted.
	Problem string
	// Nonce is the CSP nonce the page's inline theme blocks carry. Empty
	// leaves them out, which keeps the form working without a script.
	Nonce string
}

// showLogin renders the form. Someone who is already logged in is sent on
// rather than offered a second login, and a blocked address is told to wait:
// the form would only invite another guess that costs the server a hash.
func (a *Auth) showLogin(c fiber.Ctx) error {
	if a.setupPending() {
		// There is no password to log in with yet: the first-run page is
		// the only thing that can finish this installation.
		return c.Redirect().To(SetupPath)
	}
	if _, result := a.authenticate(c); result == granted {
		return c.Redirect().To(safeNext(c.Query("next")))
	}
	if wait := a.limiter.retryAfter(a.clientIP(c)); wait > 0 {
		c.Set(fiber.HeaderRetryAfter, strconv.Itoa(int(wait.Seconds())+1))
		return a.render(c, fiber.StatusTooManyRequests, pageData{
			Next:        safeNext(c.Query("next")),
			CSRF:        a.csrfToken(c),
			RateLimited: true,
		})
	}
	return a.render(c, fiber.StatusOK, pageData{
		Next: safeNext(c.Query("next")),
		CSRF: a.csrfToken(c),
	})
}

// submitLogin checks the form. A wrong pair is answered with the page again and
// a 401: the status is the truth about the request, and the page is what a
// person needs to try once more.
func (a *Auth) submitLogin(c fiber.Ctx) error {
	if a.setupPending() {
		return c.Redirect().To(SetupPath)
	}
	next := safeNext(c.FormValue("next"))

	// A form that does not carry this browser's token was not rendered by
	// this panel - it was posted from somewhere else, or replayed after
	// the tab sat open long enough for the cookie to go. Either way there
	// is nothing to answer: the login page is where a person starts over,
	// and a fresh token comes with it.
	if !a.formTokenValid(c) {
		a.audit.Record(audit.Event{
			Event:  audit.EventCSRFRejected,
			IP:     a.clientIP(c),
			Method: c.Method(),
			Path:   c.Path(),
			Status: fiber.StatusSeeOther,
		})
		return c.Redirect().To(LoginPath + "?next=" + url.QueryEscape(next))
	}

	user := c.FormValue("username")
	if len(user) > adminpw.MaxUserLength {
		// Bound both the verification and the audit entry: the form body can
		// be megabytes, and an unbounded name would grow audit.log without
		// limit on every failed attempt.
		user = user[:adminpw.MaxUserLength]
		a.noteFailure(c)
		a.audit.Record(audit.Event{
			Event:  audit.EventLoginFailed,
			User:   user,
			IP:     a.clientIP(c),
			Method: c.Method(),
			Path:   c.Path(),
			Status: fiber.StatusUnauthorized,
		})
		return a.render(c, fiber.StatusUnauthorized, pageData{
			Next:   next,
			CSRF:   a.csrfToken(c),
			Failed: true,
		})
	}

	// A blocked address is told to wait before the password is looked at.
	// The point of the limit is to make a guess expensive, not to answer one
	// faster. The wait is the same page as a failed login, with the sentence
	// that says so: "incorrect username or password" would be a lie, and the
	// person would go looking for a typo that is not there.
	if wait := a.limiter.retryAfter(a.clientIP(c)); wait > 0 {
		c.Set(fiber.HeaderRetryAfter, strconv.Itoa(int(wait.Seconds())+1))
		return a.render(c, fiber.StatusTooManyRequests, pageData{
			Next:        next,
			CSRF:        a.csrfToken(c),
			RateLimited: true,
		})
	}

	principal, ok := a.verifyUser(user, c.FormValue("password"))
	if !ok {
		a.noteFailure(c)
		a.audit.Record(audit.Event{
			Event:  audit.EventLoginFailed,
			User:   user,
			IP:     a.clientIP(c),
			Method: c.Method(),
			Path:   c.Path(),
			Status: fiber.StatusUnauthorized,
		})
		return a.render(c, fiber.StatusUnauthorized, pageData{
			Next:   next,
			CSRF:   a.csrfToken(c),
			Failed: true,
		})
	}

	// The second factor, when one is configured. A wrong code is a failed
	// login like any other: it counts against the address, is audited, and
	// the page says the credential was wrong without saying which half of it
	// was - the person who mistyped their own code knows, and anybody else
	// learns nothing.
	if !a.secondFactorValid(c.FormValue("totp")) {
		a.noteFailure(c)
		a.audit.Record(audit.Event{
			Event:  audit.EventLoginFailed,
			User:   user,
			IP:     a.clientIP(c),
			Method: c.Method(),
			Path:   c.Path(),
			Status: fiber.StatusUnauthorized,
		})
		return a.render(c, fiber.StatusUnauthorized, pageData{
			Next:   next,
			CSRF:   a.csrfToken(c),
			Failed: true,
		})
	}

	a.audit.Record(audit.Event{
		Event:  audit.EventLogin,
		User:   principal.Username,
		IP:     a.clientIP(c),
		Method: c.Method(),
		Path:   c.Path(),
		Status: fiber.StatusSeeOther,
	})
	a.limiter.succeed(a.clientIP(c))

	// A token handed out before the session existed is one that had a
	// chance to be fixed; the page that loads after the redirect reads the
	// new one from the cookie.
	a.rotateCSRF(c)
	a.setSessionFor(c, principal)
	return c.Redirect().To(next)
}

// logout forgets the cookie. GET is allowed as well as POST: the link is only
// ever handed to the person who is logged in, and SameSite=Strict keeps
// another site from triggering it.
func (a *Auth) logout(c fiber.Ctx) error {
	if principal, ok := a.sessionPrincipal(c.Cookies(CookieName), a.now()); ok {
		a.audit.Record(audit.Event{
			Event:  audit.EventLogout,
			User:   principal.Username,
			IP:     a.clientIP(c),
			Method: c.Method(),
			Path:   c.Path(),
			Status: fiber.StatusSeeOther,
		})
	}
	a.clearSession(c)
	return c.Redirect().To(LoginPath)
}

// render writes the page with an explicit status, in the language the request
// asked for.
func (a *Auth) render(c fiber.Ctx, status int, data pageData) error {
	text := loginTextFor(c.Get(fiber.HeaderAcceptLanguage))
	if data.Setup == nil {
		data.Text = text
		// The second factor is a property of the guard, not of the caller:
		// every render decides it here, so a failure page can never offer a
		// field the panel does not check, or hide one it does.
		if data.TOTP = a.totp != nil; data.TOTP {
			// One message for the pair: saying which half was wrong would
			// tell somebody guessing passwords when they had found the
			// right one.
			data.Text.Error = data.Text.ErrorCode
		}
	} else {
		// The first-run page shares the top bar and the theme switch, so it
		// carries the theme label even though the rest of its wording is
		// setupText's.
		data.Text.Theme = text.Theme
	}
	data.Nonce = a.nonce

	var page bytes.Buffer
	if err := loginTemplate.Execute(&page, data); err != nil {
		return err
	}

	c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
	// The page has no business in a cache: it carries the state of a login
	// attempt and is only reachable while there is none.
	c.Set(fiber.HeaderCacheControl, "no-store")

	return c.Status(status).Send(page.Bytes())
}

// safeNext turns a requested path into one the browser can be redirected to.
// Only a path on this host is accepted - "//elsewhere" and "https://elsewhere"
// are another site, and a login form that forwards to another site is an open
// redirect.
func safeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") {
		return "/"
	}
	if strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\") {
		return "/"
	}
	// A bare "/login" would put the user back where they came from.
	if next == LoginPath || strings.HasPrefix(next, LoginPath+"?") {
		return "/"
	}
	return next
}
