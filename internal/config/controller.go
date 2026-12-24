package config

// This file holds the controller settings: the switch that publishes this
// installation for a central control panel to call in, the switch and address
// that make it register itself with one instead, the token both directions use,
// and how often it reports.
//
// The target is a small team's fleet, not a multi-tenant control plane: one
// shared token per installation, one panel. Everything here is deployment
// configuration, so a stolen session cannot change any of it - turning either
// direction on is the operator's act, in the compose file.
//
// The two directions are separate switches, because they are separate
// deployments:
//
//   - Pull (WEB_UI_CONTROLLER): this installation publishes GET /api/instance
//     and makes the token an inbound credential, so a panel that has the
//     address and the token can read it and change it. It has to be reachable
//     from the panel, which for a fleet behind NAT means a published port per
//     machine.
//   - Push (WEB_UI_CONTROLLER_PUSH): this installation calls the panel it was
//     given, enrols with the join key in WEB_UI_CONTROLLER_TOKEN, and then
//     reports. Nothing is published and the token is not accepted on any
//     route, so a batch of them needs no port anywhere. The panel's reply may
//     carry a credential, which is stored and used from then on, and commands,
//     which run against this installation's own API in the token's scope.
//
// The reports are configured apart from both switches: WEB_UI_CONTROLLER_
// HEARTBEAT_SECONDS says how often, and 0 turns them off while leaving the
// switch and the address in place. A pull-mode installation needs no report at
// all; a push-mode one is useless without one, which is why Validate insists on
// the address and the token but not on the interval.

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Controller is how this installation talks to a central control panel.
type Controller struct {
	// Pull is WEB_UI_CONTROLLER: the switch that publishes GET /api/instance
	// and makes the token an inbound credential, so a panel can call in and
	// change things. Off by default - an installation nobody opted in stays
	// invisible to fleet tooling and accepts no token.
	Pull bool

	// Push is WEB_UI_CONTROLLER_PUSH: the switch that sends this installation
	// to the panel at URL to register and report. It publishes nothing, so it
	// needs no reachable address of its own.
	Push bool

	// Token is WEB_UI_CONTROLLER_TOKEN: the credential this installation
	// starts life with. In pull mode a panel sends it instead of the admin
	// password, and it reaches the routes in httpapi.ControllerAllowed. In
	// push mode it is the join key: the panel exchanges it for a credential
	// on the first beat, that credential is stored on the config volume, and
	// it outranks this value from then on - so a used join key stays in the
	// compose file, dead, and changing it is how an installation enrols
	// again. The audit log names either "controller".
	Token string

	// URL is WEB_UI_CONTROLLER_URL: the panel's registration endpoint, as a
	// complete URL. The beat is how a push-mode installation registers: the
	// panel keeps it under its instance_id from the first one on.
	URL string

	// Interval is how often a beat is posted, WEB_UI_CONTROLLER_
	// HEARTBEAT_SECONDS. Zero turns the reporting off and leaves everything
	// else as configured.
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

// controllerFromEnv reads the five variables. A value that cannot be parsed is
// left as it would be unset, and Validate says what is wrong by name.
func controllerFromEnv() Controller {
	return Controller{
		Pull:     parseBool(os.Getenv("WEB_UI_CONTROLLER")),
		Push:     parseBool(os.Getenv("WEB_UI_CONTROLLER_PUSH")),
		Token:    strings.TrimSpace(os.Getenv("WEB_UI_CONTROLLER_TOKEN")),
		URL:      strings.TrimSpace(os.Getenv("WEB_UI_CONTROLLER_URL")),
		Interval: heartbeatInterval(os.Getenv("WEB_UI_CONTROLLER_HEARTBEAT_SECONDS")),
	}
}

// Publishes reports whether this installation answers a panel that calls in:
// the pull switch is on, so GET /api/instance is served and the token, if there
// is one, is accepted as a credential.
func (c Controller) Publishes() bool {
	return c.Pull
}

// Pushes reports whether this installation registers with a panel: the push
// switch is on. It says nothing about the reports themselves, which are the
// interval's business - see HeartbeatEnabled.
func (c Controller) Pushes() bool {
	return c.Push
}

// HeartbeatEnabled reports whether the reports recur: push mode is on, there is
// somewhere to post, and the interval is not zero. It is not the same question
// as "is push mode on" - a push-mode installation posts one beat to register
// whatever the interval says, and with the interval at 0 that registration is
// all the panel ever hears from it.
func (c Controller) HeartbeatEnabled() bool {
	return c.Push && c.URL != "" && c.Interval > 0
}

// Mode names what this configuration amounts to, for the document, the startup
// summary and a receiver's decision about calling back: empty when neither
// switch is on, "pull" when a panel may call in, "push" when this installation
// registers out, and "both" when it does the two.
func (c Controller) Mode() string {
	switch {
	case c.Pull && c.Push:
		return "both"
	case c.Pull:
		return "pull"
	case c.Push:
		return "push"
	}
	return ""
}

// Validate refuses a controller configuration that cannot work, before the
// process starts listening. Each rule answers a mistake somebody will actually
// make: a switch with nothing behind it, a token with no job, a token short
// enough to guess, a receiver that is not a URL.
func (c Controller) Validate() error {
	if c.Token != "" && len(c.Token) < MinTokenLength {
		return fmt.Errorf("WEB_UI_CONTROLLER_TOKEN is %d characters, shorter than the %d a token needs", len(c.Token), MinTokenLength)
	}
	if c.URL != "" {
		parsed, err := url.Parse(c.URL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return fmt.Errorf("WEB_UI_CONTROLLER_URL must be an http:// or https:// URL, not %q", c.URL)
		}
		// The beat carries the panel credential in Authorization and executes
		// commands in the reply; plain HTTP lets an on-path attacker read the
		// credential and inject work. Only loopback HTTP is allowed for local
		// development and tests.
		if parsed.Scheme == "http" {
			host := parsed.Hostname()
			ip := net.ParseIP(host)
			if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
				return fmt.Errorf("WEB_UI_CONTROLLER_URL must use https:// (plain http is only allowed for a loopback address), not %q", c.URL)
			}
		}
	}

	if c.Push {
		// A beat without a token is an unauthenticated POST to someone
		// else's service that tells a stranger what this fleet holds, and a
		// push with nowhere to post is a switch that does nothing.
		if c.URL == "" {
			return errors.New("WEB_UI_CONTROLLER_PUSH is on but WEB_UI_CONTROLLER_URL is not set: push mode needs the panel's registration URL")
		}
		if c.Token == "" {
			return errors.New("WEB_UI_CONTROLLER_PUSH is on but WEB_UI_CONTROLLER_TOKEN is not set: it is the join key the panel exchanges for a credential, and a beat without one is a stranger reading this installation")
		}
		return nil
	}

	// Push off: an address with no switch is a typo, and a token that neither
	// direction uses does nothing.
	if c.URL != "" {
		return errors.New("WEB_UI_CONTROLLER_URL is set but WEB_UI_CONTROLLER_PUSH is not: turn push on, or drop the URL")
	}
	if c.Token != "" && !c.Pull {
		return errors.New("WEB_UI_CONTROLLER_TOKEN is set but neither WEB_UI_CONTROLLER (a panel calls in) nor WEB_UI_CONTROLLER_PUSH (this installation registers out) is: the token has nothing to do")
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
		} else {
			lines = append(lines, "No controller token: a panel calling in needs the admin password")
		}
	}
	if c.Pushes() {
		switch {
		case c.HeartbeatEnabled():
			lines = append(lines, fmt.Sprintf("Push mode: this installation registers with %s and reports every %s (WEB_UI_CONTROLLER_PUSH)", c.URL, c.Interval))
		default:
			lines = append(lines, fmt.Sprintf("Push mode: this installation registers with %s, then stays quiet (WEB_UI_CONTROLLER_HEARTBEAT_SECONDS=0)", c.URL))
		}
		lines = append(lines, "The reply may carry commands: they run against this installation's own API, in the token's scope")
		lines = append(lines, "It may also carry a credential: this installation stores it and stops sending WEB_UI_CONTROLLER_TOKEN, which is the join key")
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
