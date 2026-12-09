package config

// This file holds the controller settings: the switch that publishes this
// installation to a central control panel, the token such a panel uses instead
// of the admin password, and the heartbeat it receives.
//
// The target is a small team's fleet, not a multi-tenant control plane: one
// shared token per installation, one receiver, one beat a minute. Everything
// here is deployment configuration, so a stolen session cannot change any of
// it - turning the controller on is the operator's act, in the compose file.
//
// There are two ways to be managed, and which one an installation uses is read
// off the same variables rather than set by a fifth switch:
//
//   - Pull: WEB_UI_CONTROLLER publishes GET /api/instance and makes the token an
//     inbound credential, so a panel calls in. The installation has to be
//     reachable from the panel, which for a fleet behind NAT means a published
//     port per machine.
//   - Push: WEB_UI_CONTROLLER_URL and WEB_UI_CONTROLLER_TOKEN with no switch.
//     Nothing is published and the token is not accepted on any route - the
//     installation only calls out, and a batch of them needs no port anywhere.
//     The beat carries the server and client inventory, because a panel that
//     cannot call in has no other way to see it.
//
// Both at once is a panel that is fed by beats and may also call in for the
// writes a beat cannot carry.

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
	// the token below a credential, so a panel can call in. Off by default -
	// an installation nobody opted in stays invisible to fleet tooling.
	//
	// It is the pull mode's switch and only that: with a receiver configured
	// and no switch, this installation still posts heartbeats, and the token
	// is only ever sent, never accepted.
	Enabled bool

	// Token is WEB_UI_CONTROLLER_TOKEN: the bearer credential a central
	// control panel issued for this installation. In pull mode a panel sends
	// it instead of the admin password, and it reaches the routes in
	// httpapi.ControllerAllowed; in push mode this installation sends it with
	// every beat and no route accepts it. It reaches the audit log as the
	// user "controller".
	Token string

	// URL is WEB_UI_CONTROLLER_URL: the receiver to post heartbeats to, as a
	// complete endpoint. Empty means the panel never calls out, which leaves
	// pull mode as the only way to be managed.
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

// Publishes reports whether this installation answers a panel that calls in:
// the switch is on, so GET /api/instance is served and the token, if there is
// one, is accepted as a credential.
func (c Controller) Publishes() bool {
	return c.Enabled
}

// Pushes reports whether this installation posts heartbeats: somewhere to post
// to and an interval that is not zero. It needs no switch, because calling out
// exposes nothing - that is the whole point of the mode.
func (c Controller) Pushes() bool {
	return c.URL != "" && c.Interval > 0
}

// HeartbeatEnabled is Pushes, under the name the sender was built with.
func (c Controller) HeartbeatEnabled() bool {
	return c.Pushes()
}

// Mode names what this configuration amounts to, for the log line, the instance
// document and the startup summary: empty when nothing is configured, "pull"
// when a panel calls in, "push" when this installation only calls out, and
// "both" when it does the two.
func (c Controller) Mode() string {
	switch {
	case c.Publishes() && c.Pushes():
		return "both"
	case c.Publishes():
		return "pull"
	case c.Pushes():
		return "push"
	}
	return ""
}

// Validate refuses a controller configuration that cannot work, before the
// process starts listening. Each rule answers a mistake somebody will actually
// make: a token with nothing to do, a receiver with no token or no interval, a
// token short enough to guess, a receiver that is not a URL.
//
// A token without the switch used to be refused; with push mode it is the
// ordinary configuration, so the rule is now "a token needs somewhere to go".
func (c Controller) Validate() error {
	if c.Token != "" && len(c.Token) < MinTokenLength {
		return fmt.Errorf("WEB_UI_CONTROLLER_TOKEN is %d characters, shorter than the %d a token needs", len(c.Token), MinTokenLength)
	}
	if c.URL != "" {
		parsed, err := url.Parse(c.URL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return fmt.Errorf("WEB_UI_CONTROLLER_URL must be an http:// or https:// URL, not %q", c.URL)
		}
		// A beat without a token is an unauthenticated POST to someone
		// else's service that tells a stranger what this fleet holds. The
		// panel issues the token, so the operator has one to paste.
		if c.Token == "" {
			return errors.New("WEB_UI_CONTROLLER_URL needs WEB_UI_CONTROLLER_TOKEN: a panel issues one, and a beat without one is a stranger reading this installation")
		}
		if c.Interval <= 0 && !c.Enabled {
			return errors.New("WEB_UI_CONTROLLER_URL is set with WEB_UI_CONTROLLER_HEARTBEAT_SECONDS=0 and WEB_UI_CONTROLLER is off: nothing is left to do with either")
		}
	}
	if c.Token != "" && !c.Publishes() && c.URL == "" {
		return errors.New("WEB_UI_CONTROLLER_TOKEN is set but neither WEB_UI_CONTROLLER (publish, so a panel can call in) nor WEB_UI_CONTROLLER_URL (post beats out) is: the token has nothing to do")
	}
	return nil
}

// Describe is the line the panel prints at startup, one per thing that is on,
// and nothing at all when the controller is off.
func (c Controller) Describe() []string {
	var lines []string
	if c.Publishes() {
		lines = append(lines, "Pull mode: GET /api/instance is published (WEB_UI_CONTROLLER)")
		if c.Token != "" {
			lines = append(lines, "Controller token accepted on the instance, server and client routes")
		}
	}
	if c.URL != "" {
		if c.Pushes() {
			lines = append(lines, fmt.Sprintf("Push mode: the instance document and its inventory go to %s every %s", c.URL, c.Interval))
		} else {
			lines = append(lines, fmt.Sprintf("Heartbeat to %s is off (WEB_UI_CONTROLLER_HEARTBEAT_SECONDS=0)", c.URL))
		}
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
