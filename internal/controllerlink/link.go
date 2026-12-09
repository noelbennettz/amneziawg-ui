// Package controllerlink keeps a push-mode installation in touch with the panel
// that manages it. The beat carries the instance document and its inventory;
// the reply carries work, which this package executes against the
// installation's own API and reports on the next beat.
//
// The shape is a long poll: the request asks the panel to hold it for a few
// seconds and answer as soon as it has something, so a remote write does not
// wait a whole interval. A receiver that answers at once is treated as what it
// is - a plain endpoint - and the loop falls back to the configured interval
// rather than spinning against it.
//
// It sends and never listens: no port is opened, and the token is only ever put
// on an outbound request. A failed beat costs a log line; the results it was
// carrying stay queued and go out with the next one.
package controllerlink

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log"
	"net/http"
	"time"

	"amneziawg-web-ui/web-ui/api"
)

const (
	// WaitSeconds is how long the panel may hold a beat open. It is under the
	// default timeouts of the proxies that sit in front of an HTTPS receiver,
	// and long enough that work arriving between two beats is handed over in
	// seconds rather than a minute.
	WaitSeconds = 25
	// requestTimeout is that wait plus room for the panel to do its own work:
	// a receiver slower than this is down as far as one beat is concerned.
	requestTimeout = WaitSeconds*time.Second + 15*time.Second
	// fastReply is what counts as "answered at once". A panel that holds the
	// request is polling for us; one that answers immediately has no queue
	// and no way to be told about one, so the loop must not hammer it.
	fastReply = time.Second
	// minSpacing is the shortest gap between two beats that carry nothing:
	// a receiver answering 204 in a millisecond is not a reason to make a
	// hundred requests a second of it.
	minSpacing = 5 * time.Second
	// defaultInterval is used when the configuration has none, which cannot
	// happen through the environment but keeps a caller from spinning.
	defaultInterval = time.Minute
	// minRetry and maxRetry clamp what the panel asks for in
	// retry_after_seconds.
	minRetry = minSpacing
	maxRetry = time.Hour
	// commandTimeout bounds one command: a stop that takes longer than this
	// has failed as far as the panel is concerned, and the result says so.
	commandTimeout = 30 * time.Second
	// resultLimit caps the body of one result. A .conf is a couple of KB and
	// a QR a few more; anything past this is a download the panel should ask
	// for differently, and a truncated body says so.
	resultLimit = 256 << 10
	// errorBodyLimit is how much of a refusal is quoted in the log.
	errorBodyLimit = 200
)

// Config is what the link needs to run.
type Config struct {
	// URL is the panel's endpoint, and Token the credential it issued for
	// this installation. Both are validated at startup.
	URL   string
	Token string
	// Interval is the normal gap between beats when there is nothing to do.
	Interval time.Duration
	// StatePath is where the results that have not been delivered and the
	// commands already executed are kept, so a restart neither loses a
	// confirmation nor runs a command twice.
	StatePath string
	// Document builds the body of a beat: the instance document and its
	// inventory, from the same composer the API answers with.
	Document func() api.InstanceInfo
	// Execute runs one command against this installation's own API and
	// returns the status and the body.
	Execute func(ctx context.Context, method, path string, body []byte) (int, []byte, error)
}

// Link is the beat loop.
type Link struct {
	cfg    Config
	client *http.Client
	state  *state
	now    func() time.Time
	logf   func(string, ...any)
}

// New returns a Link, or nil when the configuration has nothing to run: no
// URL, no token, no document builder or no executor.
func New(cfg Config) *Link {
	if cfg.URL == "" || cfg.Token == "" || cfg.Document == nil || cfg.Execute == nil {
		return nil
	}
	if cfg.Interval <= 0 {
		cfg.Interval = defaultInterval
	}
	return &Link{
		cfg:    cfg,
		client: &http.Client{Timeout: requestTimeout},
		state:  openState(cfg.StatePath),
		now:    time.Now,
		logf:   log.Printf,
	}
}

// NewSecret returns the secret the in-process executor stamps on the requests
// it makes. It is generated per process and written nowhere: the only thing
// that can present it is the code that read the command.
func NewSecret() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand does not fail on any platform this ships on; if it
		// does, a guessable secret is worse than a refusal to start.
		panic("controller link: no randomness: " + err.Error())
	}
	return hex.EncodeToString(buf)
}
