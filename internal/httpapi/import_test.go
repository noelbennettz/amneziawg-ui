package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/awg"
)

// importBody is a JSON request carrying a server .conf of the shape another
// installation writes.
func importBody(t *testing.T, conf string) string {
	t.Helper()

	body, err := json.Marshal(api.ImportServerRequest{Name: "old box", Config: conf})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	return string(body)
}

func importConf3(t *testing.T) string {
	t.Helper()

	return `[Interface]
PrivateKey = ` + awg.RandomKey() + `
Address = 10.20.0.1/24
ListenPort = 54900
MTU = 1420
Jc = 5
Jmin = 50
Jmax = 1000
S1 = 24
S2 = 30
S3 = 40
S4 = 20
H1 = 1000000
H2 = 1000001
H3 = 1000002
H4 = 1000003
HeaderProtectionKey = ` + awg.RandomKey() + `

[Peer]
PublicKey = ` + awg.RandomKey() + `
AllowedIPs = 10.20.0.2/32
`
}

// The route answers with the server it made, and the private key stays behind.
func TestImportServerEndpoint(t *testing.T) {
	app, _, _ := newTestAPI(t)

	status, body := call(t, app, "POST", "/api/servers/import", importBody(t, importConf3(t)))
	if status != 200 {
		t.Fatalf("POST /api/servers/import = %d: %s", status, body)
	}

	var srv api.Server
	if err := json.Unmarshal(body, &srv); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if srv.Name != "old box" || srv.Port != 54900 || srv.ServerIP != "10.20.0.1" {
		t.Errorf("imported server = %s/%d/%s", srv.Name, srv.Port, srv.ServerIP)
	}
	if srv.ServerPrivateKey != "" {
		t.Error("the response carries the server's private key")
	}
	if len(srv.Clients) != 1 || srv.Clients[0].ClientIP != "10.20.0.2" || !srv.Clients[0].Imported {
		t.Errorf("clients = %+v", srv.Clients)
	}
}

// A config the panel cannot keep is a 400; a port that is taken is a 409; and
// asking for an imported peer's own config is a 409 rather than a broken file.
func TestImportServerEndpointErrors(t *testing.T) {
	app, _, _ := newTestAPI(t)

	status, body := call(t, app, "POST", "/api/servers/import", importBody(t, "not a config"))
	if status != 400 {
		t.Errorf("a nonsense config = %d: %s", status, body)
	}

	conflict := strings.Replace(importConf3(t), "ListenPort = 54900", "ListenPort = 54844", 1)
	if status, body := call(t, app, "POST", "/api/servers/import", importBody(t, conflict)); status != 409 {
		t.Errorf("a port another server holds = %d: %s", status, body)
	}

	status, body = call(t, app, "POST", "/api/servers/import", importBody(t, importConf3(t)))
	if status != 200 {
		t.Fatalf("the import itself = %d: %s", status, body)
	}
	var srv api.Server
	if err := json.Unmarshal(body, &srv); err != nil {
		t.Fatalf("decode: %v", err)
	}
	path := "/api/servers/" + srv.ID + "/clients/" + srv.Clients[0].ID + "/config-both"
	if status, body := call(t, app, "GET", path, ""); status != 409 {
		t.Errorf("the config of an imported peer = %d: %s", status, body)
	}
}
