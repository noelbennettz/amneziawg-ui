package controllerlink

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"amneziawg-web-ui/internal/api"
)

const testToken = "0f6a2c1d4e8b7a90c3d5e2f1a4b6c8d0"

func testDocument() api.InstanceInfo {
	return api.InstanceInfo{
		InstanceID:   "6f1c44a2-0000-4000-8000-000000000000",
		APIVersion:   api.ControllerAPIVersion,
		TotalServers: 1,
		Timestamp:    1234,
	}
}

// executor records what it was asked to run and answers with a status and a
// body, which is the whole of what a real command needs.
type executor struct {
	mu     sync.Mutex
	calls  []string
	bodies []string
	status int
	body   []byte
	err    error
}

func (e *executor) run(_ context.Context, method, path string, body []byte) (int, []byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, method+" "+path)
	e.bodies = append(e.bodies, string(body))
	if e.err != nil {
		return 0, nil, e.err
	}
	if e.status == 0 {
		return http.StatusOK, []byte(`{"ok":true}`), nil
	}
	return e.status, e.body, nil
}

func (e *executor) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.calls)
}

func newTestLink(url string, ex *executor) *Link {
	return New(Config{
		URL:      url,
		Token:    testToken,
		Interval: time.Minute,
		Document: testDocument,
		Execute:  ex.run,
	})
}

// command builds the wire form of one request for the installation to make.
func command(id, method, path string) api.ControllerCommand {
	return api.ControllerCommand{ID: id, Method: method, Path: path}
}

// beatOf reads the beat a handler was given.
func beatOf(t *testing.T, r *http.Request) api.ControllerBeat {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("reading the beat: %v", err)
	}
	var beat api.ControllerBeat
	if err := json.Unmarshal(body, &beat); err != nil {
		t.Fatalf("the beat is not JSON: %v (%s)", err, body)
	}
	return beat
}

// One beat is the instance document plus how long the panel may hold it, with
// the token in Authorization: what a receiver needs to recognise, record and
// queue work for this installation.
func TestBeatCarriesTheDocumentAndTakesWork(t *testing.T) {
	var method, authorization, contentType string
	var got api.ControllerBeat

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, authorization = r.Method, r.Header.Get("Authorization")
		contentType = r.Header.Get("Content-Type")
		got = beatOf(t, r)
		_ = json.NewEncoder(w).Encode(api.ControllerWork{Commands: []api.ControllerCommand{
			command("c-1", "POST", "/api/servers/s1/stop"),
		}})
	}))
	defer server.Close()

	ex := &executor{}
	link := newTestLink(server.URL+"/instances/register", ex)
	if link == nil {
		t.Fatal("New returned nil for a configured link")
	}
	delay := link.beat()

	if method != http.MethodPost {
		t.Errorf("method = %s, want POST", method)
	}
	if want := "Bearer " + testToken; authorization != want {
		t.Errorf("Authorization = %q, want %q", authorization, want)
	}
	if contentType != "application/json" {
		t.Errorf("Content-Type = %q", contentType)
	}
	if got.InstanceID != "6f1c44a2-0000-4000-8000-000000000000" || got.APIVersion != api.ControllerAPIVersion {
		t.Errorf("the beat carried %+v", got.InstanceInfo)
	}
	if got.WaitSeconds != WaitSeconds {
		t.Errorf("wait_seconds = %d, want %d: the panel has to know it may hold the request", got.WaitSeconds, WaitSeconds)
	}
	if ex.count() != 1 || ex.calls[0] != "POST /api/servers/s1/stop" {
		t.Errorf("executed %v, want the one command", ex.calls)
	}
	if link.state.pending() != 1 {
		t.Errorf("pending results = %d, want the answer queued", link.state.pending())
	}
	if delay != 0 {
		t.Errorf("delay = %s, want 0: a result is waiting to be delivered", delay)
	}
}

// The answer to a command travels on the next beat, base64-encoded, with the
// status the handler gave.
func TestTheResultGoesOutWithTheNextBeat(t *testing.T) {
	var beats []api.ControllerBeat
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		beats = append(beats, beatOf(t, r))
		if len(beats) == 1 {
			_ = json.NewEncoder(w).Encode(api.ControllerWork{Commands: []api.ControllerCommand{
				command("c-1", "POST", "/api/servers/s1/start"),
			}})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	ex := &executor{status: http.StatusAccepted, body: []byte(`{"accepted":true}`)}
	link := newTestLink(server.URL, ex)
	link.beat()
	link.beat()

	if len(beats) != 2 {
		t.Fatalf("beats = %d, want 2", len(beats))
	}
	if len(beats[0].Results) != 0 {
		t.Errorf("the first beat carried results: %+v", beats[0].Results)
	}
	if len(beats[1].Results) != 1 {
		t.Fatalf("the second beat carried %+v, want the one result", beats[1].Results)
	}
	result := beats[1].Results[0]
	if result.ID != "c-1" || result.Status != http.StatusAccepted {
		t.Errorf("result = %+v, want c-1 with 202", result)
	}
	decoded, err := base64.StdEncoding.DecodeString(result.Body)
	if err != nil {
		t.Fatalf("the body is not base64: %v", err)
	}
	if string(decoded) != `{"accepted":true}` {
		t.Errorf("body = %s", decoded)
	}
	if link.state.pending() != 0 {
		t.Errorf("pending = %d, want 0 once the panel took the result", link.state.pending())
	}
}

// At-least-once delivery means the panel will ask again for a command it has
// not seen answered. The installation runs an id once and answers the repeat
// from what it already knows.
func TestARepeatedCommandRunsOnce(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(api.ControllerWork{Commands: []api.ControllerCommand{
			command("c-1", "POST", "/api/servers/s1/stop"),
			command("c-1", "POST", "/api/servers/s1/stop"),
		}})
	}))
	defer server.Close()

	ex := &executor{}
	link := newTestLink(server.URL, ex)
	link.beat()

	if ex.count() != 1 {
		t.Errorf("executed %d times, want once", ex.count())
	}
	if link.state.pending() != 2 {
		t.Errorf("pending = %d, want an answer for each delivery", link.state.pending())
	}
}

// A command whose expiry has passed is not run: a panel that was offline for an
// hour must not have yesterday's "stop" executed when the installation comes
// back.
func TestAnExpiredCommandIsNotRun(t *testing.T) {
	expired := command("c-old", "POST", "/api/servers/s1/stop")
	expired.Expires = float64(time.Now().Add(-time.Minute).Unix())

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(api.ControllerWork{Commands: []api.ControllerCommand{expired}})
	}))
	defer server.Close()

	ex := &executor{}
	link := newTestLink(server.URL, ex)
	link.beat()

	if ex.count() != 0 {
		t.Errorf("an expired command was executed: %v", ex.calls)
	}
	if link.state.pending() != 1 {
		t.Fatalf("pending = %d, want the refusal queued", link.state.pending())
	}
	result := link.state.pendingResults()[0]
	if result.Error != "expired" || result.Status != 0 {
		t.Errorf("result = %+v, want an error rather than a status", result)
	}
}

// A beat the panel refuses is a log line and a retry: the answers it was
// carrying stay queued, or the panel would never learn what happened.
func TestARefusedBeatKeepsTheResults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not today", http.StatusForbidden)
	}))
	defer server.Close()

	ex := &executor{}
	link := newTestLink(server.URL, ex)
	link.state.queue(api.ControllerResult{ID: "c-1", Status: 200})

	if delay := link.beat(); delay <= 0 {
		t.Errorf("delay = %s, want a wait after a refusal", delay)
	}
	if link.state.pending() != 1 {
		t.Errorf("pending = %d, want the result kept", link.state.pending())
	}
}

// The loop's spacing: deliver now when something is waiting, hold to the
// interval when the receiver answers at once with nothing to say, and poll
// again at once when the receiver held the request.
func TestNextDelay(t *testing.T) {
	ex := &executor{}
	link := newTestLink("https://panel.example.com/beat", ex)

	cases := []struct {
		name     string
		retry    int
		elapsed  time.Duration
		commands int
		queued   bool
		want     time.Duration
	}{
		{"work was handed over", 0, 20 * time.Millisecond, 2, false, 0},
		{"a result is waiting", 0, 20 * time.Millisecond, 0, true, 0},
		{"held open, nothing to say", 0, WaitSeconds * time.Second, 0, false, 0},
		{"answered at once", 0, 20 * time.Millisecond, 0, false, time.Minute},
		{"the panel asks for a faster loop", 10, 20 * time.Millisecond, 0, false, 10 * time.Second},
		{"the panel asks for something absurd", 86400, 20 * time.Millisecond, 0, false, maxRetry},
		{"the panel asks for too much speed", 1, 20 * time.Millisecond, 0, false, minRetry},
	}
	for _, tc := range cases {
		link.state.results = nil
		if tc.queued {
			link.state.queue(api.ControllerResult{ID: "c-1", Status: 200})
		}
		if got := link.nextDelay(tc.retry, tc.elapsed, tc.commands); got != tc.want {
			t.Errorf("%s: delay = %s, want %s", tc.name, got, tc.want)
		}
	}
}

// The link is nil exactly when there is nothing to run, which is what a
// deployment that does not push pays for the feature.
func TestNewIsNilWithoutAPanel(t *testing.T) {
	ex := &executor{}
	cases := map[string]Config{
		"no URL":      {Token: testToken, Document: testDocument, Execute: ex.run},
		"no token":    {URL: "https://panel.example.com/beat", Document: testDocument, Execute: ex.run},
		"no document": {URL: "https://panel.example.com/beat", Token: testToken, Execute: ex.run},
		"no executor": {URL: "https://panel.example.com/beat", Token: testToken, Document: testDocument},
	}
	for name, cfg := range cases {
		if New(cfg) != nil {
			t.Errorf("%s: New returned a link", name)
		}
	}
}

// The secret is long, random and hex: it is compared in constant time and never
// leaves the process, so its only job is to be unguessable.
func TestNewSecret(t *testing.T) {
	first, second := NewSecret(), NewSecret()
	if len(first) != 64 || strings.Trim(first, "0123456789abcdef") != "" {
		t.Errorf("secret = %q, want 64 hex characters", first)
	}
	if first == second {
		t.Error("two secrets are the same")
	}
}

// testJoinKey is the value an operator puts in WEB_UI_CONTROLLER_TOKEN while a
// batch is being deployed: a join key, not a credential of its own.
const testJoinKey = "awgj_1f4b8c2d6a0e9b7d5c3a1f8e6b4d2c0a9e7f5b3d"

// testMinted is what a panel issues in exchange. The prefix is the one the
// contract names, so a leaked string is recognisable in a log or a scanner.
const testMinted = "awgn_9d2c7e4f1a8b5c3d6e0f2a4b7c9d1e3f5a7b9c1d"

// capture replaces the link's logger and returns a reader for what it wrote.
func capture(link *Link) (*[]string, *sync.Mutex) {
	var mu sync.Mutex
	lines := &[]string{}
	link.logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		*lines = append(*lines, fmt.Sprintf(format, args...))
	}
	return lines, &mu
}

// enrolState writes the state a previous run would have left behind, through
// openState so the file is the one the link reads.
func enrolState(t *testing.T, path, token, env string) {
	t.Helper()
	st := openState(path)
	st.enrol(token, env)
}

// The first beat carries the join key, the panel answers with a credential, and
// every later beat carries that instead - stored on the volume, so a restart
// keeps it and the join key is never sent again.
func TestTheFirstBeatEnrolsAndTheNextUsesTheIssuedCredential(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sent = append(sent, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Header.Get("Authorization") == "Bearer "+testJoinKey {
			_ = json.NewEncoder(w).Encode(api.ControllerWork{Token: testMinted})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	path := filepath.Join(t.TempDir(), "controller_state.json")
	link := New(Config{
		URL: server.URL, Token: testJoinKey, StatePath: path, Interval: time.Minute,
		Document: testDocument, Execute: (&executor{}).run,
	})
	if link == nil {
		t.Fatal("New returned nil for a configured link")
	}
	lines, logMu := capture(link)

	link.beat()
	link.beat()

	if len(sent) != 2 || sent[0] != "Bearer "+testJoinKey || sent[1] != "Bearer "+testMinted {
		t.Fatalf("credentials sent = %v, want the join key then the issued credential", sent)
	}

	// The credential is on the volume, with the fingerprint of the value that
	// earned it, so the rule "stored unless the environment changed" can be
	// applied again after a restart.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the state: %v", err)
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatalf("the state is not JSON: %v", err)
	}
	if snap.Token != testMinted {
		t.Errorf("stored token = %q, want the issued one", snap.Token)
	}
	if snap.EnvFingerprint != fingerprint(testJoinKey) {
		t.Errorf("env fingerprint = %q, want the hash of the join key", snap.EnvFingerprint)
	}

	// And a credential in a log is a credential leaked: the log says it
	// enrolled, never what it enrolled with.
	logMu.Lock()
	defer logMu.Unlock()
	joined := strings.Join(*lines, "\n")
	if !strings.Contains(joined, "enrolled with") {
		t.Errorf("no enrolment line in %q", joined)
	}
	if strings.Contains(joined, testMinted) || strings.Contains(joined, testJoinKey) {
		t.Errorf("a credential appears in the log: %q", joined)
	}
}

// A credential the panel issued outranks the environment: the join key stays in
// the compose file, dead, and a redeploy must not send it again.
func TestTheStoredCredentialOutranksTheEnvironment(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sent = append(sent, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	path := filepath.Join(t.TempDir(), "controller_state.json")
	enrolState(t, path, testMinted, testJoinKey)

	link := New(Config{
		URL: server.URL, Token: testJoinKey, StatePath: path, Interval: time.Minute,
		Document: testDocument, Execute: (&executor{}).run,
	})
	if link == nil {
		t.Fatal("New returned nil for an enrolled installation")
	}
	capture(link)
	link.beat()

	if len(sent) != 1 || sent[0] != "Bearer "+testMinted {
		t.Fatalf("credentials sent = %v, want the stored one", sent)
	}
}

// Changing the environment value is how an installation enrols again - the join
// key that was used is dead, and a new one is the operator's written intent.
func TestAChangedEnvironmentCredentialEnrolsAgain(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sent = append(sent, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	const freshKey = "awgj_0a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d"
	path := filepath.Join(t.TempDir(), "controller_state.json")
	enrolState(t, path, testMinted, testJoinKey)

	link := New(Config{
		URL: server.URL, Token: freshKey, StatePath: path, Interval: time.Minute,
		Document: testDocument, Execute: (&executor{}).run,
	})
	if link == nil {
		t.Fatal("New returned nil")
	}
	capture(link)
	link.beat()

	if len(sent) != 1 || sent[0] != "Bearer "+freshKey {
		t.Fatalf("credentials sent = %v, want the new join key", sent)
	}
}

// A credential the panel no longer accepts fails every beat. That is one line,
// then silence until the failure changes or failureRepeat passes - and one line
// when the panel comes back, because that is the only sign the retrying worked.
func TestARepeatedFailureIsLoggedOnce(t *testing.T) {
	var status atomic.Int32
	status.Store(http.StatusForbidden)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(int(status.Load()))
	}))
	defer server.Close()

	link := New(Config{
		URL: server.URL, Token: testJoinKey, StatePath: filepath.Join(t.TempDir(), "state.json"),
		Interval: time.Minute, Document: testDocument, Execute: (&executor{}).run,
	})
	if link == nil {
		t.Fatal("New returned nil")
	}
	now := time.Unix(1_800_000_000, 0)
	link.now = func() time.Time { return now }
	lines, logMu := capture(link)

	count := func(needle string) int {
		logMu.Lock()
		defer logMu.Unlock()
		n := 0
		for _, line := range *lines {
			if strings.Contains(line, needle) {
				n++
			}
		}
		return n
	}

	for i := 0; i < 5; i++ {
		link.beat()
	}
	if got := count("refused"); got != 1 {
		t.Errorf("refusals logged = %d, want 1 in five beats", got)
	}

	now = now.Add(failureRepeat + time.Second)
	link.beat()
	if got := count("refused"); got != 2 {
		t.Errorf("refusals logged = %d, want a second line once the interval passed", got)
	}

	status.Store(http.StatusNoContent)
	link.beat()
	if got := count("answering again"); got != 1 {
		t.Errorf("recovery lines = %d, want 1", got)
	}
}

// A push switch with no credential at all is a configuration mistake, and it is
// the kind that looks like a panel that never answers: say why, then run nothing.
func TestNoCredentialSaysSoAndRunsNothing(t *testing.T) {
	var buf bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(previous)

	if link := New(Config{
		URL: "https://panel.example.com/beat", Interval: time.Minute,
		Document: testDocument, Execute: (&executor{}).run,
	}); link != nil {
		t.Fatal("New returned a link with nothing to authenticate with")
	}
	if !strings.Contains(buf.String(), "WEB_UI_CONTROLLER_TOKEN") {
		t.Errorf("the log does not name the variable: %q", buf.String())
	}
}
