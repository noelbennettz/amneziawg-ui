package e2e

import (
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestPushModeDrivesTheThirdInstance drives the instance `make e2e` starts with
// no switch at all: a token and a receiver, which is the whole of push mode. It
// is the wiring no unit test has - main reads the environment, the guard decides
// whether the token is a credential, and the heartbeat goroutine starts or does
// not.
//
// What it is here to prove is the negative: an installation deployed in a batch
// behind NAT publishes nothing, accepts nothing with the token it sends out, and
// still works as a panel for its own operator.
func TestPushModeDrivesTheThirdInstance(t *testing.T) {
	base := strings.TrimRight(os.Getenv("AWG_URL_PUSH"), "/")
	if base == "" {
		t.Skip("AWG_URL_PUSH is not set: `make e2e` starts the instance it names")
	}

	// A normal panel for the operator: the admin credential reaches the API.
	if status, body := controllerCall(t, base, http.MethodGet, "/api/servers", ""); status != http.StatusOK {
		t.Errorf("GET /api/servers as the admin: %d: %s", status, body)
	}

	// Nothing is published, so the instance document is refused - and refused
	// as off rather than as missing, so a panel that enrolled this instance by
	// mistake reads why.
	status, body := controllerCall(t, base, http.MethodGet, "/api/instance", "")
	if status != http.StatusForbidden {
		t.Errorf("GET /api/instance without the switch: %d, want 403: %s", status, body)
	} else if !strings.Contains(string(body), "WEB_UI_CONTROLLER_URL") {
		t.Errorf("the refusal does not mention the outbound alternative: %s", body)
	}

	// The token this instance sends out is not a credential coming in. 401,
	// not 403: the guard never accepted it, so there is no scope to refuse.
	if status, body := controllerCall(t, base, http.MethodGet, "/api/servers", "Bearer "+controllerToken); status != http.StatusUnauthorized {
		t.Errorf("GET /api/servers with the outbound token: %d, want 401: %s", status, body)
	}

	// The beat itself: inside its own container the receiver is a port nothing
	// listens on, so the sender's first beat fails and says so. This is the
	// only place the goroutine is seen running in the real binary.
	name := os.Getenv("AWG_NAME_PUSH")
	if name == "" {
		t.Skip("AWG_NAME_PUSH is not set: cannot read the instance's log")
	}
	out, err := exec.Command("docker", "logs", name).CombinedOutput()
	if err != nil {
		t.Skipf("docker logs %s: %v", name, err)
	}
	if !strings.Contains(string(out), "controller link to http://host.docker.internal:") || !strings.Contains(string(out), "failed") {
		t.Errorf("the container log has no failed beat; push mode did not start a sender:\n%s", tail(string(out), 20))
	}
	if !strings.Contains(string(out), "Push mode: this installation registers with http://host.docker.internal:") {
		t.Errorf("the startup summary does not describe push mode:\n%s", tail(string(out), 20))
	}
}

// tail keeps the last lines of a log, so a failure message stays readable.
func tail(text string, lines int) string {
	split := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(split) > lines {
		split = split[len(split)-lines:]
	}
	return strings.Join(split, "\n")
}
