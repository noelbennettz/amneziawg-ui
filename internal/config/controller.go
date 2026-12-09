package config

// This file holds the controller settings: the switch that publishes this
// installation to a central control panel, the token such a panel uses instead
// of the admin password, and the heartbeat it receives.
//
// The target is a small team's fleet, not a multi-tenant control plane: one
// shared token per installation, one receiver, one beat a minute. Everything
// here is deployment configuration, so a stolen session cannot change any of
// it - turning the controller on is the operator's act, in the compose file.

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Controller is how this installation talks to a central control panel.
type Controller struct {
	// Enabled is WEB_UI_CONTROLLER: it publishes GET /api/instance and makes
	// the token below a credential. Off by default - an installation nobody
	// opted in stays invisible to fleet tooling.
	Enabled bool

	// Token is WEB_UI_CONTROLLER_TOKEN: the bearer credential a central
	// control panel sends instead of the admin password. It is accepted only
	// on the routes in httpapi.ControllerAllowed, and it reaches the audit
	// log as the user "controller". Empty means only the admin credentials
	// reach the API.
	Token string

	// URL is WEB_UI_CONTROLLER_URL: the receiver to post heartbeats to, as a
	// complete endpoint. Empty means the panel never calls out.
	URL string

	// Interval is how often a heartbeat is posted, WEB_UI_CONTROLLER_
	// HEARTBEAT_SECONDS. Zero turns the beat off while leaving the rest of
	// the controller on.
	Interval time.Duration
}

const (
	// MinTokenLength is the shortest token accepted. A shorter one is a
	// password with a nicer name, and it is not rate limited the way the
	// login form is - the token is compared and nothing else happens, so
	// guessing it costs the guesser nothing to arrange.
	MinTokenLength = 32
	// MinHeartbeat is the shortest interval. A beat is a request to another
	// machine: faster than this and a fleet of panels is a load test.
	MinHeartbeat = 10 * time.Second
	// MaxHeartbeat caps the interval at a day: the point of a beat is that
	// the panel can tell which installations are alive.
	MaxHeartbeat = 24 * time.Hour
	// DefaultHeartbeat is one minute: fresh enough for a dashboard, far
	// enough apart that a hundred panels are nothing to the receiver.
	DefaultHeartbeat = 60 * time.Second
)

// controllerFromEnv reads the four variables. A value that cannot be parsed is
// left as it would be unset, and Validate says what is wrong by name.
func controllerFromEnv() Controller {
	return Controller{
		Enabled:  parseBool(os.Getenv("WEB_UI_CONTROLLER")),
		Token:    strings.TrimSpace(os.Getenv("WEB_UI_CONTROLLER_TOKEN")),
		URL:      strings.TrimSpace(os.Getenv("WEB_UI_CONTROLLER_URL")),
		Interval: heartbeatInterval(os.Getenv("WEB_UI_CONTROLLER_HEARTBEAT_SECONDS")),
	}
}

// HeartbeatEnabled reports whether this installation posts heartbeats: the
// switch, somewhere to post to, and an interval that is not zero.
func (c Controller) HeartbeatEnabled() bool {
	return c.Enabled && c.URL != "" && c.Interval > 0
}

// Validate refuses a controller configuration that cannot work, before the
// process starts listening. Each rule answers a mistake somebody will actually
// make: a token or a URL without the switch, a token short enough to guess, a
// receiver that is not a URL.
func (c Controller) Validate() error {
	if !c.Enabled {
		switch {
		case c.Token != "":
			return errors.New("WEB_UI_CONTROLLER_TOKEN is set but WEB_UI_CONTROLLER is not: turn the controller on, or drop the token")
		case c.URL != "":
			return errors.New("WEB_UI_CONTROLLER_URL is set but WEB_UI_CONTROLLER is not: turn the controller on, or drop the URL")
		}
		return nil
	}

	if c.Token != "" && len(c.Token) < MinTokenLength {
		return fmt.Errorf("WEB_UI_CONTROLLER_TOKEN is %d characters, shorter than the %d a token needs", len(c.Token), MinTokenLength)
	}
	if c.URL != "" {
		parsed, err := url.Parse(c.URL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return fmt.Errorf("WEB_UI_CONTROLLER_URL must be an http:// or https:// URL, not %q", c.URL)
		}
	}
	return nil
}

// Describe is the line the panel prints at startup, one per thing that is on,
// and nothing at all when the controller is off.
func (c Controller) Describe() []string {
	if !c.Enabled {
		return nil
	}

	lines := []string{"Controller mode: GET /api/instance is published (WEB_UI_CONTROLLER)"}
	if c.Token != "" {
		lines = append(lines, "Controller token accepted on the instance, server and client routes")
	}
	switch {
	case c.HeartbeatEnabled():
		lines = append(lines, fmt.Sprintf("Heartbeat to %s every %s", c.URL, c.Interval))
	case c.URL != "":
		lines = append(lines, fmt.Sprintf("Heartbeat to %s is off (WEB_UI_CONTROLLER_HEARTBEAT_SECONDS=0)", c.URL))
	}
	return lines
}

// heartbeatInterval reads WEB_UI_CONTROLLER_HEARTBEAT_SECONDS. Unset is one
// minute, zero turns the beat off, a number below the floor is raised to it and
// one above the ceiling is lowered, and anything that is not a number falls
// back to the default rather than silently disabling the beat.
func heartbeatInterval(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultHeartbeat
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil {
		return DefaultHeartbeat
	}

	interval := time.Duration(seconds) * time.Second
	switch {
	case seconds <= 0:
		return 0
	case interval < MinHeartbeat:
		return MinHeartbeat
	case interval > MaxHeartbeat:
		return MaxHeartbeat
	}
	return interval
}
