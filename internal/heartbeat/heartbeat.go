// Package heartbeat posts this installation's instance document, and the
// inventory that goes with it, to the central control panel that asked for it,
// so the panel knows which installations are alive and what each holds without
// polling every one of them.
//
// It sends and never receives: one POST per interval to the receiver the
// operator configured. The document is the same JSON that GET /api/instance
// answers, with the server and client list added, because a panel fed by beats
// has no call-in to ask for that list itself. A failed beat is a line in the
// container log and nothing more - the next one is the retry, and a receiver
// that is down must not take the panel down with it.
package heartbeat

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"time"

	"amneziawg-web-ui/internal/config"
	"amneziawg-web-ui/web-ui/api"
)

const (
	// requestTimeout bounds one beat: a receiver that does not answer in ten
	// seconds is not going to, and a hung connection would hold the loop.
	requestTimeout = 10 * time.Second
	// errorBodyLimit is how much of a refusal is quoted in the log. Receivers
	// are someone else's code; a page of HTML in the container log is noise.
	errorBodyLimit = 200
)

// Document is the state one beat carries: the same composition the API answers
// with, so the two can never drift.
type Document func() api.InstanceInfo

// Sender posts one beat per interval until the process ends.
type Sender struct {
	url      string
	token    string
	interval time.Duration
	document Document
	client   *http.Client
}

// New returns a Sender for cfg, or nil when there is no panel to register with:
// push mode off, or no URL. The interval is not part of this decision - the
// switch means "register", and the interval only says how often to report
// afterwards, so 0 is a registration and then silence rather than a sender that
// never runs. Nil is what main tests before it starts a goroutine.
func New(cfg config.Controller, document Document) *Sender {
	if !cfg.Pushes() || cfg.URL == "" || document == nil {
		return nil
	}
	return &Sender{
		url:      cfg.URL,
		token:    cfg.Token,
		interval: cfg.Interval,
		document: document,
		client:   &http.Client{Timeout: requestTimeout},
	}
}

// Run posts the beat that registers this installation and then, when the
// interval is not zero, one more per interval. With the reports switched off it
// returns after that first beat: the panel knows the installation exists and
// hears nothing more from it. main starts it as the last thing it does, and the
// process ending is what stops the loop.
func (s *Sender) Run() {
	if s == nil {
		return
	}
	s.beat()
	if s.interval <= 0 {
		return
	}

	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for range ticker.C {
		s.beat()
	}
}

// beat is one POST. Every failure is logged and swallowed: the panel is the
// thing that must stay up.
func (s *Sender) beat() {
	body, err := json.Marshal(s.document())
	if err != nil {
		log.Printf("heartbeat: could not encode the instance document: %v", err)
		return
	}

	req, err := http.NewRequest(http.MethodPost, s.url, bytes.NewReader(body))
	if err != nil {
		log.Printf("heartbeat: %v", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if s.token != "" {
		// The same secret the controller uses to call us, sent the other
		// way: one shared string for a small team, documented as such. A
		// receiver that does not check it is a receiver that trusts its
		// network, which is the deployment's choice, not ours.
		req.Header.Set("Authorization", "Bearer "+s.token)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		log.Printf("heartbeat to %s failed: %v", s.url, err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		// Only a refusal is worth quoting: a 200 body is the receiver's
		// answer to something this end never asks about.
		text, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyLimit))
		log.Printf("heartbeat to %s refused: %s: %s", s.url, resp.Status, bytes.TrimSpace(text))
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body)
}
