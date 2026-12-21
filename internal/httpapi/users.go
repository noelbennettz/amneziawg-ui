package httpapi

import (
	"fmt"
	"strings"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/accounts"
	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/auth"
	"amneziawg-web-ui/internal/manager"
)

// The account API: who is signed in, changing one's own password, and the
// super-administrator's user table. The handlers keep the built-in first
// administrator read-only here: its name comes from WEB_UI_USER or admin.user
// and its password from WEB_UI_PASSWORD, admin.hash or "reset-password".

// getMe answers the signed-in account's role, permissions and server scope.
func (h *Handlers) getMe(c fiber.Ctx) error {
	principal, ok := auth.Principal(c)
	if !ok {
		return respond(c, fiber.StatusUnauthorized, api.ErrorResponse{Error: "authentication required"})
	}
	return c.JSON(principalView(principal))
}

func principalView(p accounts.Principal) api.PrincipalView {
	permissions := p.Permissions
	if permissions == nil {
		permissions = []string{}
	}
	return api.PrincipalView{
		Username:    p.Username,
		UserID:      p.UserID,
		Role:        p.Role,
		Permissions: permissions,
		ServerIDs:   p.ServerIDs,
		AllServers:  p.AllServers(),
		Builtin:     p.Builtin,
	}
}

func (h *Handlers) accountsReady(c fiber.Ctx) bool {
	return h.accounts != nil && h.guard != nil
}

// listUsers answers the built-in administrator followed by every managed
// account, without password hashes.
func (h *Handlers) listUsers(c fiber.Ctx) error {
	if !h.accountsReady(c) {
		return fail(c, fmt.Errorf("%w: accounts are not configured on this panel", manager.ErrUnavailable))
	}
	out := make([]api.UserView, 0, len(h.accounts.List())+1)
	out = append(out, api.UserView{
		ID:          accounts.PrimaryUserID,
		Username:    h.guard.PrimaryUsername(),
		Role:        accounts.RoleSuperAdmin,
		Permissions: accounts.AllPermissions(),
		AllServers:  true,
		Builtin:     true,
	})
	for _, user := range h.accounts.List() {
		out = append(out, userView(&user))
	}
	return c.JSON(out)
}

func userView(user *accounts.User) api.UserView {
	return api.UserView{
		ID:          user.ID,
		Username:    user.Username,
		Role:        user.Role,
		Permissions: user.EffectivePermissions(),
		ServerIDs:   user.ServerIDs,
		AllServers:  len(user.ServerIDs) == 0,
		Disabled:    user.Disabled,
		CreatedAt:   user.CreatedAt,
		UpdatedAt:   user.UpdatedAt,
	}
}

// validateAccountServers refuses a scope naming a server this panel does not
// hold. The store validates shape (empty, whitespace, duplicates); this adds
// existence, which only the manager knows.
func (h *Handlers) validateAccountServers(role string, ids []string) error {
	if role == accounts.RoleSuperAdmin {
		return nil
	}
	seen := make(map[string]bool, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" || strings.ContainsAny(id, " \t\r\n") {
			return fmt.Errorf("%w: server ids cannot be empty or contain whitespace", accounts.ErrInvalid)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		if _, ok := h.mgr.Server(id); !ok {
			return fmt.Errorf("%w: server %q does not exist", accounts.ErrInvalid, id)
		}
	}
	return nil
}

func (h *Handlers) createUser(c fiber.Ctx) error {
	if !h.accountsReady(c) {
		return fail(c, fmt.Errorf("%w: accounts are not configured on this panel", manager.ErrUnavailable))
	}
	var req api.CreateUserRequest
	if err := decode(c, &req); err != nil {
		return fail(c, err)
	}
	if strings.EqualFold(req.Username, h.guard.PrimaryUsername()) {
		return fail(c, fmt.Errorf("%w: the username %q belongs to the built-in administrator", accounts.ErrConflict, req.Username))
	}
	if err := h.validateAccountServers(req.Role, req.ServerIDs); err != nil {
		return fail(c, err)
	}
	user, err := h.accounts.Create(accounts.CreateInput{
		Username:    req.Username,
		Password:    req.Password,
		Role:        req.Role,
		Permissions: req.Permissions,
		ServerIDs:   req.ServerIDs,
		Disabled:    req.Disabled,
	})
	if err != nil {
		return fail(c, err)
	}
	return c.Status(fiber.StatusCreated).JSON(userView(&user))
}

func (h *Handlers) updateUser(c fiber.Ctx) error {
	if !h.accountsReady(c) {
		return fail(c, fmt.Errorf("%w: accounts are not configured on this panel", manager.ErrUnavailable))
	}
	id := c.Params("id")
	if id == accounts.PrimaryUserID {
		return fail(c, fmt.Errorf("%w: the built-in administrator is changed with WEB_UI_PASSWORD or admin reset-password", accounts.ErrInvalid))
	}
	var req api.UpdateUserRequest
	if err := decode(c, &req); err != nil {
		return fail(c, err)
	}
	if req.Username != nil && strings.EqualFold(*req.Username, h.guard.PrimaryUsername()) {
		return fail(c, fmt.Errorf("%w: the username %q belongs to the built-in administrator", accounts.ErrConflict, *req.Username))
	}
	role := ""
	if req.Role != nil {
		role = *req.Role
	} else if current, ok := h.accounts.ByID(id); ok {
		role = current.Role
	}
	if req.ServerIDs != nil {
		if err := h.validateAccountServers(role, *req.ServerIDs); err != nil {
			return fail(c, err)
		}
	}
	if principal, ok := auth.Principal(c); ok && principal.UserID == id {
		// Self-protection: an administrator editing their own row must not
		// lock themselves out by accident. Another super administrator can
		// still change the role or delete the account.
		if req.Disabled != nil && *req.Disabled {
			return fail(c, fmt.Errorf("%w: you cannot disable your own account", accounts.ErrInvalid))
		}
		if req.Role != nil && *req.Role != principal.Role {
			return fail(c, fmt.Errorf("%w: you cannot change your own role", accounts.ErrInvalid))
		}
	}
	if req.Password != nil && *req.Password == "" {
		req.Password = nil
	}
	user, err := h.accounts.Update(id, accounts.UpdateInput{
		Username:    req.Username,
		Password:    req.Password,
		Role:        req.Role,
		Permissions: req.Permissions,
		ServerIDs:   req.ServerIDs,
		Disabled:    req.Disabled,
	})
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(userView(&user))
}

func (h *Handlers) deleteUser(c fiber.Ctx) error {
	if h.accounts == nil {
		return fail(c, fmt.Errorf("%w: accounts are not configured on this panel", manager.ErrUnavailable))
	}
	id := c.Params("id")
	if principal, ok := auth.Principal(c); ok && principal.UserID == id {
		return fail(c, fmt.Errorf("%w: you cannot delete your own account", accounts.ErrInvalid))
	}
	if err := h.accounts.Delete(id); err != nil {
		return fail(c, err)
	}
	return c.JSON(api.ActionResult{Status: "deleted", Message: "user " + id + " deleted"})
}

// changeOwnPassword lets a managed account replace its password after proving
// the current one. The store advances the session version, so every cookie the
// account held - including the one making this call - stops working.
func (h *Handlers) changeOwnPassword(c fiber.Ctx) error {
	if !h.accountsReady(c) {
		return fail(c, fmt.Errorf("%w: accounts are not configured on this panel", manager.ErrUnavailable))
	}
	principal, ok := auth.Principal(c)
	if !ok {
		return respond(c, fiber.StatusUnauthorized, api.ErrorResponse{Error: "authentication required"})
	}
	if principal.Builtin {
		return fail(c, fmt.Errorf("%w: the built-in administrator password is changed with WEB_UI_PASSWORD or admin reset-password", accounts.ErrInvalid))
	}
	var req api.ChangePasswordRequest
	if err := decode(c, &req); err != nil {
		return fail(c, err)
	}
	if !h.guard.Check(principal.Username, req.CurrentPassword) {
		return respond(c, fiber.StatusForbidden, api.ErrorResponse{Error: "the current password is incorrect"})
	}
	if _, err := h.accounts.Update(principal.UserID, accounts.UpdateInput{Password: &req.NewPassword}); err != nil {
		return fail(c, err)
	}
	return c.JSON(api.ActionResult{Status: "password-changed", Message: "sign in again with the new password"})
}
