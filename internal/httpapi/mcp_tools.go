package httpapi

// MCP tool metadata and the JSON Schemas of the arguments each tool accepts.
// A tool is attached to its REST route in routes.go; the schema describes the
// union of path parameters, query parameters and JSON body fields that route
// already reads.

type mcpToolSpec struct {
	Name        string
	Description string
	InputSchema map[string]any
	// Body sends the unconsumed arguments as the JSON request body.
	Body bool
	// Destructive feeds the MCP destructiveHint annotation.
	Destructive bool
	// PathArgs maps a tool argument to a ":param" in the route pattern.
	PathArgs map[string]string
	// QueryArgs maps a tool argument to a query-string key.
	QueryArgs map[string]string
}

func mcpTool(name, description string, schema map[string]any, body, destructive bool, pathArgs, queryArgs map[string]string) *mcpToolSpec {
	return &mcpToolSpec{
		Name:        name,
		Description: description,
		InputSchema: schema,
		Body:        body,
		Destructive: destructive,
		PathArgs:    pathArgs,
		QueryArgs:   queryArgs,
	}
}

func mcpPath(pairs ...string) map[string]string {
	return pairMap(pairs)
}

func mcpQuery(pairs ...string) map[string]string {
	return pairMap(pairs)
}

func pairMap(pairs []string) map[string]string {
	if len(pairs) == 0 {
		return nil
	}
	out := make(map[string]string, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out[pairs[i]] = pairs[i+1]
	}
	return out
}

// ── Schema builders ─────────────────────────────────────────────────────────

func schemaEmpty() map[string]any {
	return objectSchema(nil)
}

func objectSchema(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	schema := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		arr := make([]any, len(required))
		for i, r := range required {
			arr[i] = r
		}
		schema["required"] = arr
	}
	return schema
}

func propString(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func propBool(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func propInt(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func propUint(desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": 0, "description": desc}
}

func propStringArray(desc string) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": desc,
		"items":       map[string]any{"type": "string"},
	}
}

func propEnum(desc string, values ...string) map[string]any {
	vals := make([]any, len(values))
	for i, v := range values {
		vals[i] = v
	}
	return map[string]any{"type": "string", "description": desc, "enum": vals}
}

func propStringMap(desc string) map[string]any {
	return map[string]any{
		"type":                 "object",
		"description":          desc,
		"additionalProperties": map[string]any{"type": "string"},
	}
}

func propServerID() map[string]any {
	return propString("Server ID from list_servers.")
}

func propClientID() map[string]any {
	return propString("Client ID from get_server or list_clients.")
}

func propUserID() map[string]any {
	return propString("Managed account ID from list_users.")
}

func propObfuscationParams() map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "Optional full or partial parameter set; omitted fields are generated.",
		"properties": map[string]any{
			"Jc":                     propInt("Junk packet count."),
			"Jmin":                   propInt("Minimum junk packet size."),
			"Jmax":                   propInt("Maximum junk packet size."),
			"S1":                     propInt("Init packet junk size."),
			"S2":                     propInt("Response packet junk size."),
			"S3":                     propInt("Under-load packet junk size."),
			"S4":                     propInt("Transport packet junk size."),
			"H1":                     propInt("Init packet header value."),
			"H2":                     propInt("Response packet header value."),
			"H3":                     propInt("Under-load packet header value."),
			"H4":                     propInt("Transport packet header value."),
			"HeaderProtectionKey":    propString("Base64 32-byte header protection key; generated when omitted."),
			"ContentPaddingAddition": propString("Integer or a-b range."),
			"RekeyAfterTime":         propString("Integer or a-b range."),
			"RekeyTimeout":           propString("Integer or a-b range."),
			"RejectAfterTime":        propString("Integer or a-b range."),
			"KeepaliveTimeout":       propString("Integer or a-b range."),
			"MaxHandshakeAttempts":   propString("Integer or a-b range."),
			"PersistentKeepalive":    propString("Integer or a-b range."),
			"RandomTrailers":         propBool("Append random trailer bytes to packets; defaults to true."),
			"DisableCookies":         propBool("Disable cookie replies; defaults to true."),
		},
	}
}

// ── Concrete input schemas ──────────────────────────────────────────────────

var schemaServerID = objectSchema(map[string]any{
	"server_id": propServerID(),
}, "server_id")

var schemaClientIDs = objectSchema(map[string]any{
	"server_id": propServerID(),
	"client_id": propClientID(),
}, "server_id", "client_id")

var schemaUserID = objectSchema(map[string]any{
	"user_id": propUserID(),
}, "user_id")

var schemaCreateServer = objectSchema(map[string]any{
	"name":      propString("Server display name."),
	"port":      propInt("UDP listen port; omit for DEFAULT_PORT or the first free port."),
	"subnet":    propString("IPv4 CIDR (/8 to /30); omit for the next free default subnet."),
	"subnet_v6": propString("ULA IPv6 CIDR (/48 to /120); omit for a free fd42:.../64."),
	"mtu":       propInt("Tunnel MTU; omit for DEFAULT_MTU."),
	"endpoint":  propString("Host clients dial (name, IPv4 or bracketed IPv6, no port); omit to follow the detected public IP."),
	"dns": map[string]any{
		"description": "Comma-separated resolver list or an array of resolvers.",
		"oneOf": []any{
			map[string]any{"type": "string"},
			map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		},
	},
	"dns_via_server":     propBool("When true (default) clients use the server's own tunnel address as DNS."),
	"obfuscation":        propBool("Obfuscation switch; AmneziaWG 3.1 keeps it on."),
	"obfuscation_params": propObfuscationParams(),
	"auto_start":         propBool("Start with the container; omit for AUTO_START_SERVERS."),
}, "name")

var schemaImportServer = objectSchema(map[string]any{
	"name":       propString("Display name; omit for the config's header comment or Imported server."),
	"config":     propString("The full server .conf text."),
	"auto_start": propBool("Start with the container; omit for AUTO_START_SERVERS."),
}, "config")

var schemaUpdateServer = objectSchema(map[string]any{
	"server_id":      propServerID(),
	"endpoint":       propString("Host clients dial; an empty string clears it so the detected public IP is used."),
	"dns":            propStringArray("Stored resolver list."),
	"dns_via_server": propBool("When true clients use the server's own tunnel address as DNS."),
	"mtu":            propInt("New MTU; only while the interface is stopped."),
	"auto_start":     propBool("Whether the server starts with the container."),
}, "server_id")

var schemaAddClient = objectSchema(map[string]any{
	"server_id":        propServerID(),
	"name":             propString("Client name; defaults to New Client."),
	"apply_i_settings": propBool("Apply the i_settings map instead of the server defaults."),
	"i_settings":       propStringMap("Map of i1..i5 to AmneziaWG signature-packet values."),
	"allowed_ips":      propString("Comma-separated CIDRs; empty means the full-tunnel default."),
	"suspend_at":       propString("Optional expiry as an RFC 3339 time."),
	"traffic_limit":    propUint("Optional traffic allowance in bytes; 0 means unlimited."),
}, "server_id")

var schemaUpdateClient = objectSchema(map[string]any{
	"server_id":        propServerID(),
	"client_id":        propClientID(),
	"allowed_ips":      propString("Comma-separated CIDRs; empty means the full-tunnel default."),
	"apply_i_settings": propBool("Whether to apply the i_settings map."),
	"i_settings":       propStringMap("Map of i1..i5 to AmneziaWG signature-packet values."),
	"suspend_at":       propString("RFC 3339 expiry; an empty string clears it; omit to leave it as is."),
	"traffic_limit":    propUint("Traffic allowance in bytes; 0 removes it; omit to leave it."),
	"traffic_used":     propUint("Counter behind the allowance; 0 restarts it; omit to leave it."),
}, "server_id", "client_id")

var schemaUpdateAllowedIPs = objectSchema(map[string]any{
	"server_id":   propServerID(),
	"client_id":   propClientID(),
	"allowed_ips": propString("Comma-separated CIDRs; empty means the full-tunnel default."),
}, "server_id", "client_id", "allowed_ips")

var schemaUpdateISettings = objectSchema(map[string]any{
	"server_id":        propServerID(),
	"client_id":        propClientID(),
	"apply_i_settings": propBool("Whether to apply the i_settings map."),
	"i_settings":       propStringMap("Map of i1..i5 to AmneziaWG signature-packet values."),
}, "server_id", "client_id")

var schemaSetSuspendTime = objectSchema(map[string]any{
	"server_id":  propServerID(),
	"client_id":  propClientID(),
	"suspend_at": propString("RFC 3339 expiry time, or an empty string to clear the expiry."),
}, "server_id", "client_id", "suspend_at")

var schemaGenerateObfuscation = objectSchema(map[string]any{
	"mtu": propInt("MTU to validate the padding against; omit for the default."),
})

var schemaCreateUser = objectSchema(map[string]any{
	"username":    propString("Unique login name."),
	"password":    propString("Password, at least 8 characters."),
	"role":        propEnum("Account role.", "super_admin", "feature", "server_admin", "server_config", "viewer"),
	"permissions": propStringArray("Custom permissions for the feature role; ignored for other roles."),
	"server_ids":  propStringArray("Server IDs the account may touch; empty means all."),
	"disabled":    propBool("Create the account disabled."),
}, "username", "password", "role")

var schemaUpdateUser = objectSchema(map[string]any{
	"user_id":     propUserID(),
	"username":    propString("New login name."),
	"password":    propString("New password; omitted or empty keeps the current one."),
	"role":        propEnum("Account role.", "super_admin", "feature", "server_admin", "server_config", "viewer"),
	"permissions": propStringArray("Custom permissions for the feature role."),
	"server_ids":  propStringArray("Server IDs the account may touch; empty means all."),
	"disabled":    propBool("Disable or enable the account."),
}, "user_id")

func propWebhook() map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "Webhook changes; every field is optional.",
		"properties": map[string]any{
			"enabled": propBool("Whether the webhook is active."),
			"url":     propString("http/https URL; empty clears it."),
			"secret":  propString("Optional HMAC signing secret; empty removes it; omit to keep it."),
			"events":  propStringArray("Event kinds to subscribe to; empty means all."),
		},
	}
}

var schemaUpdateSettings = objectSchema(map[string]any{
	"webhook": propWebhook(),
}, "webhook")

var schemaTestWebhook = objectSchema(map[string]any{
	"webhook": propWebhook(),
})
