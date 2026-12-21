package api

// Multi-user account transport shapes. The backend owns the roles and
// permissions in internal/accounts; these structs are what the REST API
// answers and accepts, with password hashes never leaving the server.

// PrincipalView is what GET /api/me answers: the signed-in account's role,
// effective permissions and server scope. The page uses it to hide controls
// the backend would refuse, never as the access check itself.
type PrincipalView struct {
	Username    string   `json:"username"`
	UserID      string   `json:"user_id,omitempty"`
	Role        string   `json:"role"`
	Permissions []string `json:"permissions"`
	ServerIDs   []string `json:"server_ids,omitempty"`
	AllServers  bool     `json:"all_servers"`
	Builtin     bool     `json:"builtin,omitempty"`
}

// UserView is one account as the user-management page sees it: no password
// hash, and the effective permissions rather than only the stored custom list.
type UserView struct {
	ID          string   `json:"id"`
	Username    string   `json:"username"`
	Role        string   `json:"role"`
	Permissions []string `json:"permissions"`
	ServerIDs   []string `json:"server_ids,omitempty"`
	AllServers  bool     `json:"all_servers"`
	Disabled    bool     `json:"disabled,omitempty"`
	Builtin     bool     `json:"builtin,omitempty"`
	CreatedAt   float64  `json:"created_at"`
	UpdatedAt   float64  `json:"updated_at"`
}

// CreateUserRequest is the payload of POST /api/users.
type CreateUserRequest struct {
	Username    string   `json:"username"`
	Password    string   `json:"password"`
	Role        string   `json:"role"`
	Permissions []string `json:"permissions,omitempty"`
	ServerIDs   []string `json:"server_ids,omitempty"`
	Disabled    bool     `json:"disabled,omitempty"`
}

// UpdateUserRequest changes one managed account. Omitted fields stay as they
// are; an omitted password keeps the current hash, and an empty list clears
// the server scope for roles that allow it.
type UpdateUserRequest struct {
	Username    *string   `json:"username,omitempty"`
	Password    *string   `json:"password,omitempty"`
	Role        *string   `json:"role,omitempty"`
	Permissions *[]string `json:"permissions,omitempty"`
	ServerIDs   *[]string `json:"server_ids,omitempty"`
	Disabled    *bool     `json:"disabled,omitempty"`
}

// ChangePasswordRequest is the payload of POST /api/me/password.
type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}
