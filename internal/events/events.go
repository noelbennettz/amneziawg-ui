// Package events is the panel's own record of what happened: the last few
// things worth telling somebody about, kept in memory for the diagnostics page
// and handed to the notifier so they can leave the container.
//
// It is deliberately small. Nothing is persisted and nothing is guaranteed:
// an event exists so the operator can find out that a client expired at 03:12,
// not so that the panel can promise exactly-once delivery. A container that
// restarts loses the ring, and the only trace of what happened before it is
// the audit log.
package events

import (
	"fmt"
	"sync"
	"time"

	"amneziawg-web-ui/internal/api"
)

// Event is the wire type: the ring, the diagnostics page and the webhook all
// carry the same struct, so the JSON is declared once in the shared package.
type Event = api.Event

// The kinds the panel publishes. They are a closed set: the settings page
// offers exactly these, and anything else in a request is refused rather than
// stored as a subscription that can never fire.
const (
	ClientExpired  = "client.expired"
	ClientQuota    = "client.quota_reached"
	ServerStopped  = "server.unexpected_stop"
	LoginBlocked   = "login.bruteforce"
	BackupRestored = "backup.restored"
	PanelStarted   = "panel.started"
)

// Kinds lists every kind, in the order the settings page shows them.
var Kinds = []string{ClientExpired, ClientQuota, ServerStopped, LoginBlocked, BackupRestored, PanelStarted}

// Severity words the payload carries; they are the same three the page uses.
const (
	SeverityInfo    = "info"
	SeverityWarning = "warning"
	SeverityError   = "error"
)

// Known reports whether kind is one the panel publishes.
func Known(kind string) bool {
	for _, k := range Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// Bus keeps the last limit events and passes every new one to one subscriber.
//
// One subscriber is all there is on purpose: the notifier is the single place
// that decides what leaves the container, and a second consumer reading the
// ring would be reading the same thing from the same place anyway.
type Bus struct {
	mu         sync.Mutex
	limit      int
	events     []api.Event // newest first
	seq        int
	now        func() time.Time
	subscriber func(api.Event)
}

// New returns a bus that keeps limit events.
func New(limit int) *Bus {
	if limit <= 0 {
		limit = 50
	}
	return &Bus{limit: limit, now: time.Now}
}

// Subscribe installs the consumer. It replaces any previous one, and is called
// with the bus's lock released: a subscriber that sends HTTP must not be able
// to hold up a publish from the suspender.
func (b *Bus) Subscribe(fn func(api.Event)) {
	b.mu.Lock()
	b.subscriber = fn
	b.mu.Unlock()
}

// Publish records an event and reports it as stored - ID and Time filled in.
// The caller's struct is not modified.
func (b *Bus) Publish(e api.Event) api.Event {
	b.mu.Lock()
	b.seq++
	e.ID = fmt.Sprintf("e%05d", b.seq)
	if e.Time == 0 {
		e.Time = float64(b.now().Unix())
	}
	b.events = append([]api.Event{e}, b.events...)
	if len(b.events) > b.limit {
		b.events = b.events[:b.limit]
	}
	subscriber := b.subscriber
	b.mu.Unlock()

	if subscriber != nil {
		subscriber(e)
	}
	return e
}

// Recent returns up to limit events, newest first.
func (b *Bus) Recent(limit int) []api.Event {
	b.mu.Lock()
	defer b.mu.Unlock()

	if limit <= 0 || limit > len(b.events) {
		limit = len(b.events)
	}
	out := make([]api.Event, limit)
	copy(out, b.events[:limit])
	return out
}
