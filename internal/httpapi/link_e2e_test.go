package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/controllerlink"
)

// The whole channel, in one process: a link beats, the panel answers with work,
// the work runs through ExecuteCommand and the real handlers, and the result
// comes back on the next beat. The Docker suite cannot prove this everywhere - a
// rootless Docker container cannot reach a listener on the host - so the
// contract is proven here, and the container only has to prove its wiring.
func TestTheCommandChannelRunsEndToEnd(t *testing.T) {
	app, m, _ := newTestAPIWith(t, nil)

	const secret = "in-process-secret"

	var mu sync.Mutex
	var beats []api.ControllerBeat
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading the beat: %v", err)
			return
		}
		var beat api.ControllerBeat
		if err := json.Unmarshal(body, &beat); err != nil {
			t.Errorf("the beat is not JSON: %v", err)
			return
		}
		mu.Lock()
		beats = append(beats, beat)
		first := len(beats) == 1
		mu.Unlock()

		if !first {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// The one piece of work: add a client through the API the panel
		// cannot reach any other way.
		_ = json.NewEncoder(w).Encode(api.ControllerWork{Commands: []api.ControllerCommand{{
			ID:     "c-create",
			Method: http.MethodPost,
			Path:   "/api/servers/s1/clients",
			Body:   base64.StdEncoding.EncodeToString([]byte(`{"name":"chan"}`)),
		}}})
	}))
	defer panel.Close()

	link := controllerlink.New(controllerlink.Config{
		URL:      panel.URL,
		Token:    "0f6a2c1d4e8b7a90c3d5e2f1a4b6c8d0",
		Interval: time.Minute,
		Document: func() api.InstanceInfo {
			return api.InstanceInfo{InstanceID: "e2e", APIVersion: api.ControllerAPIVersion}
		},
		Execute: func(_ context.Context, method, path string, body []byte) (int, []byte, error) {
			return ExecuteCommand(app, secret, method, path, body)
		},
	})
	if link == nil {
		t.Fatal("the link is nil for a configured push installation")
	}
	go link.Run()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := len(beats) >= 2 && len(beats[1].Results) == 1
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// The command ran: the client is in the manager.
	found := false
	for _, client := range m.Clients("s1") {
		if client.Name == "chan" {
			found = true
		}
	}
	if !found {
		t.Fatal("the command never reached the handler: chan is not a client")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(beats) < 2 {
		t.Fatalf("beats = %d, want the command and then the result", len(beats))
	}
	result := beats[1].Results[0]
	if result.ID != "c-create" || result.Status != http.StatusOK {
		t.Errorf("result = %+v, want c-create with 200", result)
	}
	decoded, err := base64.StdEncoding.DecodeString(result.Body)
	if err != nil {
		t.Fatalf("the result body is not base64: %v", err)
	}
	var created api.ClientResult
	if err := json.Unmarshal(decoded, &created); err != nil {
		t.Fatalf("the result body is not the handler's answer: %v (%s)", err, decoded)
	}
	if created.Client == nil || created.Client.Name != "chan" {
		t.Errorf("the answer is %s, want the created client", decoded)
	}
}
