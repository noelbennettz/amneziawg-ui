// Package notify posts the panel's events to one webhook.
//
// One, and generic: a single POST of JSON to an address the operator typed
// covers ntfy, Slack, Discord, a Home Assistant automation or a script of
// their own, while a list of per-service integrations would be a list of
// services to keep up with. The payload carries the human sentence in "text",
// which is the field most of those read.
//
// Delivery is honest about being best effort: the queue lives in memory, an
// event that arrives with the queue full is dropped and recorded as such, and
// one retry covers a receiver that was restarting. What actually happened is
// visible in the delivery log - a 500 from the receiver is a line with a status
// on it, not silence.
package notify

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"amneziawg-web-ui/internal/api"
)

const (
	// queueSize is how many events may wait for the sender. The suspender
	// publishes at most a handful a minute, so this is a backlog of hours.
	queueSize = 64
	// deliveryLimit is how many attempts the panel remembers.
	deliveryLimit = 50
	// cooldown is how long the same subject stays quiet after one event: a
	// client that flips between states must not page the operator twice.
	cooldown = 10 * time.Minute
	timeout  = 5 * time.Second
	// bodyLimit caps what is read of a failing response.
	bodyLimit = 2 << 10
)

// Config is the webhook as stored. Kinds is the set the operator subscribed
// to; empty means every kind.
type Config struct {
	Enabled bool
	URL     string
	Secret  string
	Kinds   []string
}

// wants reports whether this config asks for kind.
func (c Config) wants(kind string) bool {
	if len(c.Kinds) == 0 {
		return true
	}
	for _, k := range c.Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// payload is the JSON body of one POST. "text" is the sentence the receiver
// shows; "data" is what a script sorts on.
type payload struct {
	Schema   int               `json:"schema"`
	ID       string            `json:"id"`
	Event    string            `json:"event"`
	Severity string            `json:"severity"`
	Title    string            `json:"title"`
	Text     string            `json:"text"`
	Data     map[string]string `json:"data,omitempty"`
	Time     string            `json:"time"`
}

// job is one queued delivery.
type job struct {
	event api.Event
	cfg   Config
}

// Notifier sends events to the webhook the config callback reports, on its own
// goroutine. The callback is read per event, so a URL changed in the panel
// takes effect on the next event without restarting anything.
type Notifier struct {
	client *http.Client
	config func() Config
	queue  chan job

	// retryDelay is the pause before the single retry. A field so the tests
	// do not spend two seconds each.
	retryDelay time.Duration
	now        func() time.Time

	mu         sync.Mutex
	deliveries []api.Delivery
	cooldown   map[string]time.Time
}

// New returns a notifier reading its configuration through config.
func New(config func() Config) *Notifier {
	return &Notifier{
		client:     &http.Client{Timeout: timeout},
		config:     config,
		queue:      make(chan job, queueSize),
		retryDelay: 2 * time.Second,
		now:        time.Now,
		cooldown:   map[string]time.Time{},
	}
}

// Run sends queued events until the process ends.
func (n *Notifier) Run() {
	for j := range n.queue {
		n.deliver(j.event, j.cfg)
	}
}

// Handle is the bus subscriber: it decides whether this event leaves and
// queues it. It never blocks - a webhook that hangs must not hold up the pass
// that suspended a client.
func (n *Notifier) Handle(e api.Event) {
	cfg := n.config()
	if !cfg.Enabled || cfg.URL == "" || !cfg.wants(e.Kind) {
		return
	}
	if n.cooling(e) {
		return
	}

	select {
	case n.queue <- job{event: e, cfg: cfg}:
	default:
		// The queue is a backlog, not a promise; say so in the log rather
		// than dropping it silently.
		n.record(api.Delivery{
			Time:   float64(n.now().Unix()),
			Kind:   e.Kind,
			Error:  "dropped: the delivery queue is full",
			Status: 0,
		})
	}
}

// Send delivers one event now and returns the outcome, which is what the Test
// button shows. The cooldown does not apply: a test is asked for.
func (n *Notifier) Send(cfg Config, e api.Event) api.Delivery {
	return n.deliver(e, cfg)
}

// Deliveries returns the last attempts, newest first.
func (n *Notifier) Deliveries(limit int) []api.Delivery {
	n.mu.Lock()
	defer n.mu.Unlock()

	if limit <= 0 || limit > len(n.deliveries) {
		limit = len(n.deliveries)
	}
	out := make([]api.Delivery, limit)
	copy(out, n.deliveries[:limit])
	return out
}

// cooling reports whether this subject was reported recently, and records the
// event when it was not.
func (n *Notifier) cooling(e api.Event) bool {
	key := e.Kind + "|" + subject(e)
	now := n.now()

	n.mu.Lock()
	defer n.mu.Unlock()
	if at, ok := n.cooldown[key]; ok && now.Sub(at) < cooldown {
		return true
	}
	n.cooldown[key] = now

	// The map only ever holds a handful of subjects; the sweep keeps a panel
	// that has seen thousands of clients from growing a map of every one.
	if len(n.cooldown) > 512 {
		for k, at := range n.cooldown {
			if now.Sub(at) >= cooldown {
				delete(n.cooldown, k)
			}
		}
	}
	return false
}

// subject is what the cooldown is keyed on: the one thing the event is about.
func subject(e api.Event) string {
	for _, key := range []string{"client_id", "server_id", "address", "ip"} {
		if v := e.Data[key]; v != "" {
			return v
		}
	}
	return ""
}

// deliver posts one event, retrying once on a transport failure or a 5xx, and
// records the outcome.
func (n *Notifier) deliver(e api.Event, cfg Config) api.Delivery {
	body, err := json.Marshal(payloadOf(e))
	if err != nil {
		return n.record(api.Delivery{Time: float64(n.now().Unix()), Kind: e.Kind, Error: err.Error()})
	}

	start := n.now()
	status, failure := n.post(e.Kind, cfg, body)
	if failure != "" && (status == 0 || status >= 500) {
		time.Sleep(n.retryDelay)
		status, failure = n.post(e.Kind, cfg, body)
	}
	return n.record(api.Delivery{
		Time:   float64(n.now().Unix()),
		Kind:   e.Kind,
		Status: status,
		Error:  failure,
		Millis: n.now().Sub(start).Milliseconds(),
	})
}

// post is one HTTP attempt. A failure with no status is a transport failure:
// the receiver was not there, which is not the same as refusing.
func (n *Notifier) post(kind string, cfg Config, body []byte) (int, string) {
	req, err := http.NewRequest(http.MethodPost, cfg.URL, bytes.NewReader(body))
	if err != nil {
		return 0, trimError(err.Error())
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "amneziawg-ui")
	req.Header.Set("X-AWG-Event", kind)
	if cfg.Secret != "" {
		mac := hmac.New(sha256.New, []byte(cfg.Secret))
		mac.Write(body)
		req.Header.Set("X-AWG-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}

	resp, err := n.client.Do(req)
	if err != nil {
		return 0, trimError(err.Error())
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, bodyLimit))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp.StatusCode, ""
	}
	return resp.StatusCode, fmt.Sprintf("the receiver answered %s", resp.Status)
}

// payloadOf turns a stored event into the body a receiver parses.
func payloadOf(e api.Event) payload {
	return payload{
		Schema:   1,
		ID:       e.ID,
		Event:    e.Kind,
		Severity: e.Severity,
		Title:    e.Title,
		Text:     e.Text,
		Data:     e.Data,
		Time:     time.Unix(int64(e.Time), 0).UTC().Format(time.RFC3339),
	}
}

// record keeps one attempt in the log the settings page shows.
func (n *Notifier) record(d api.Delivery) api.Delivery {
	if d.Status == 0 && d.Error == "" {
		d.Error = "no response"
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	n.deliveries = append([]api.Delivery{d}, n.deliveries...)
	if len(n.deliveries) > deliveryLimit {
		n.deliveries = n.deliveries[:deliveryLimit]
	}
	return d
}

func trimError(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
