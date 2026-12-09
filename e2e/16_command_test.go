package e2e

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"amneziawg-web-ui/web-ui/api"
)

// mintedToken is what this panel issues at enrolment. It is fixed rather than
// random so a second run against the same volume still recognises the beat that
// carries it - the node stores it, and a rerun must be able to say so.
const mintedToken = "awgn_e2e9d2c7e4f1a8b5c3d6e0f2a4b7c9d1e3f5a7b9c1d"

// TestPushModeRunsCommandsFromThePanel drives the third instance with a panel
// the test process serves: the node registers, the panel hands back a command,
// and the command runs against the node's own API - a write and a read, over a
// channel that has no inbound port on the node's side at all.
func TestPushModeRunsCommandsFromThePanel(t *testing.T) {
	base := strings.TrimRight(os.Getenv("AWG_URL_PUSH"), "/")
	port := os.Getenv("AWG_CONTROLLER_PORT")
	if base == "" || port == "" {
		t.Skip("AWG_URL_PUSH and AWG_CONTROLLER_PORT are not set: `make e2e` starts the instance and the port")
	}

	panel := newFakePanel(controllerToken)
	server := panel.start(t, port)
	defer server.Close()

	// The registration: a beat with the token, a stable id, and the promise
	// that work handed back will be run. A container that cannot reach this
	// process at all is a rootless Docker host, where the bridge gateway does
	// not reach a listener on the host; the channel itself is proven by
	// httpapi.TestTheCommandChannelRunsEndToEnd, so this test says so and
	// moves on rather than failing a checkout it cannot exercise.
	beat, arrived := panel.await(20 * time.Second)
	if !arrived {
		t.Skip("the container never reached this process: on a rootless Docker host the bridge gateway does not reach a host listener")
	}
	if beat.InstanceID == "" {
		t.Fatalf("the beat carries no instance_id: %+v", beat.InstanceInfo)
	}
	if !beat.Controller.RPC {
		t.Errorf("controller.rpc is false on a push-mode installation: %+v", beat.Controller)
	}

	// Enrolment: the join key from the compose file is exchanged for a
	// credential, and every beat after that carries the credential instead -
	// the state file on the container's volume is what makes the swap stick.
	// A second run against the same volume starts already enrolled, which is
	// the same property seen from the other side.
	if !panel.waitFor(mintedToken, 25*time.Second) {
		t.Fatalf("no beat carried the credential the panel issued: %v", panel.presented())
	}
	creds := panel.presented()
	if panel.didEnrol() {
		if creds[0] != controllerToken {
			t.Errorf("the first beat carried %q, want the join key", creds[0])
		}
	} else if creds[0] != mintedToken {
		t.Errorf("no enrolment this run and the first beat carried %q, want the stored credential", creds[0])
	}

	// A write the panel could not make any other way: the node has no port
	// to call, so the request travels back with the beat.
	created := panel.run(t, command("c-create", http.MethodPost, "/api/servers",
		`{"name":"pushed","port":51888,"subnet":"10.44.0.0/24","mtu":1280}`), 40*time.Second)
	if created.Status != http.StatusOK {
		t.Fatalf("creating a server over the channel: %d %s", created.Status, errText(t, created))
	}

	// A read proves it landed, and proves reads work the same way.
	listed := panel.run(t, command("c-list", http.MethodGet, "/api/servers", ""), 40*time.Second)
	if listed.Status != http.StatusOK {
		t.Fatalf("listing servers over the channel: %d %s", listed.Status, errText(t, listed))
	}
	var servers []api.Server
	must(t, json.Unmarshal(bodyOf(t, listed), &servers))
	found := false
	for _, server := range servers {
		if server.Name == "pushed" {
			found = true
		}
	}
	if !found {
		t.Errorf("the server the panel created is not there: %+v", servers)
	}

	// The scope is the token's scope: settings are not a thing the channel
	// reaches, and the refusal says which call it was.
	refused := panel.run(t, command("c-settings", http.MethodGet, "/api/settings", ""), 40*time.Second)
	if refused.Status != http.StatusForbidden {
		t.Errorf("GET /api/settings over the channel: %d, want 403", refused.Status)
	}
	if text := errText(t, refused); !strings.Contains(text, "may not call") {
		t.Errorf("refusal = %s", text)
	}

	// And none of this made the token an inbound credential: the port the
	// node does publish is still closed to it.
	if status, body := controllerCall(t, base, http.MethodGet, "/api/servers", "Bearer "+controllerToken); status != http.StatusUnauthorized {
		t.Errorf("GET /api/servers with the outbound token: %d, want 401: %s", status, body)
	}
}

// fakePanel is a controller in the smallest form that is real: it checks the
// token, records beats, holds the request open so the node comes straight back,
// and hands out one queued command at a time.
type fakePanel struct {
	t     *testing.T
	token string
	work  chan api.ControllerCommand
	mu    sync.Mutex
	beats []api.ControllerBeat
	got   map[string]api.ControllerResult
	seen  chan struct{}
	// credentials is what each beat presented, in order, and enrolled says
	// whether the join key was among them.
	credentials []string
	enrolled    bool
}

func newFakePanel(token string) *fakePanel {
	return &fakePanel{
		token: token,
		work:  make(chan api.ControllerCommand, 8),
		got:   map[string]api.ControllerResult{},
		seen:  make(chan struct{}, 1),
	}
}

// start serves the panel on the port the push instance was configured with.
func (p *fakePanel) start(t *testing.T, port string) *httptest.Server {
	t.Helper()
	// All interfaces, not loopback: the installation reaches this through
	// the docker bridge, and a listener on 127.0.0.1 is invisible from there.
	listener, err := net.Listen("tcp", ":"+port)
	if err != nil {
		t.Skipf("cannot listen on %s: %v", port, err)
	}
	server := &httptest.Server{Listener: listener, Config: &http.Server{Handler: p}}
	server.Start()
	return server
}

func (p *fakePanel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Two credentials are valid, and which one arrives is the whole point:
	// the join key from the compose file comes first and is answered with a
	// credential of the panel's making, which every later beat carries.
	offered := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	enrolling := offered == p.token
	if !enrolling && offered != mintedToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var beat api.ControllerBeat
	if err := json.NewDecoder(r.Body).Decode(&beat); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	p.mu.Lock()
	p.beats = append(p.beats, beat)
	p.credentials = append(p.credentials, offered)
	if enrolling {
		p.enrolled = true
	}
	for _, result := range beat.Results {
		p.got[result.ID] = result
	}
	p.mu.Unlock()
	select {
	case p.seen <- struct{}{}:
	default:
	}

	work := api.ControllerWork{}
	if enrolling {
		work.Token = mintedToken
	}

	// Hold the request for a moment: that is what makes this a long poll, and
	// it is why a command queued now arrives in seconds.
	select {
	case cmd := <-p.work:
		work.Commands = []api.ControllerCommand{cmd}
	case <-time.After(2 * time.Second):
	}

	if work.Token == "" && len(work.Commands) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(work)
}

// await waits for a beat: the last one, and whether one arrived at all.
func (p *fakePanel) await(within time.Duration) (api.ControllerBeat, bool) {
	deadline := time.After(within)
	for {
		select {
		case <-p.seen:
			p.mu.Lock()
			beat := p.beats[len(p.beats)-1]
			p.mu.Unlock()
			return beat, true
		case <-deadline:
			return api.ControllerBeat{}, false
		}
	}
}

// run hands one command over and waits for its result.
func (p *fakePanel) run(t *testing.T, cmd api.ControllerCommand, within time.Duration) api.ControllerResult {
	t.Helper()
	p.work <- cmd
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		result, ok := p.got[cmd.ID]
		p.mu.Unlock()
		if ok {
			return result
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no result for %s within %s", cmd.ID, within)
	return api.ControllerResult{}
}

// command builds the wire form of one request for the node to make.
func command(id, method, path, body string) api.ControllerCommand {
	cmd := api.ControllerCommand{ID: id, Method: method, Path: path}
	if body != "" {
		cmd.Body = base64.StdEncoding.EncodeToString([]byte(body))
	}
	return cmd
}

func bodyOf(t *testing.T, result api.ControllerResult) []byte {
	t.Helper()
	decoded, err := base64.StdEncoding.DecodeString(result.Body)
	must(t, err)
	return decoded
}

func errText(t *testing.T, result api.ControllerResult) string {
	t.Helper()
	if result.Error != "" {
		return result.Error
	}
	return string(bodyOf(t, result))
}

// presented is the credential each beat carried, in arrival order.
func (p *fakePanel) presented() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.credentials...)
}

// didEnrol reports whether this run saw the join key.
func (p *fakePanel) didEnrol() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.enrolled
}

// waitFor waits for a beat that carried the given credential.
func (p *fakePanel) waitFor(credential string, within time.Duration) bool {
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		for _, offered := range p.presented() {
			if offered == credential {
				return true
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}
