package controllerlink

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"amneziawg-web-ui/internal/api"
)

// Run beats until the process ends. It never returns: main starts it as the
// last thing it does, and the process ending is what stops the loop.
func (l *Link) Run() {
	for {
		if delay := l.beat(); delay > 0 {
			time.Sleep(delay)
		}
	}
}

// beat makes one request and returns how long to wait before the next. Zero
// means "again now": there are results to deliver, or the panel held the
// request, which is what a long poll looks like from this side.
func (l *Link) beat() time.Duration {
	start := l.now()

	beat := api.ControllerBeat{
		InstanceInfo: l.cfg.Document(),
		WaitSeconds:  WaitSeconds,
		Results:      l.state.pendingResults(),
	}
	body, err := json.Marshal(beat)
	if err != nil {
		// The document is this process's own struct: a marshal failure is a
		// bug, not a receiver problem, and hammering would not fix it.
		l.logf("controller link: could not encode the beat: %v", err)
		return l.cfg.Interval
	}

	req, err := http.NewRequest(http.MethodPost, l.cfg.URL, bytes.NewReader(body))
	if err != nil {
		l.failure(fmt.Sprintf("controller link: %v", err))
		return l.cfg.Interval
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+l.credential())

	resp, err := l.client.Do(req)
	if err != nil {
		l.failure(fmt.Sprintf("controller link to %s failed: %v", l.cfg.URL, err))
		return l.cfg.Interval
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyLimit))
		// A credential the panel does not accept is the one refusal an
		// operator has to act on, and the action is not obvious: the
		// installation will keep trying forever, so the fix is a new join
		// key in the environment, or the panel's data restored.
		hint := ""
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			hint = "; it keeps trying with the same credential: put a new join key in WEB_UI_CONTROLLER_TOKEN to enrol again"
		}
		l.failure(fmt.Sprintf("controller link to %s refused: %s: %s%s", l.cfg.URL, resp.Status, bytes.TrimSpace(text), hint))
		return l.cfg.Interval
	}
	// The panel answered: whatever it says next, the failure is over, and
	// that is worth one line because it is the only sign the retrying worked.
	l.answered()

	// The panel has the results now: they do not go out again.
	l.state.delivered(len(beat.Results))

	var work api.ControllerWork
	// A 204 with no body is a receiver that is not a controller. That is not
	// an error, and it is not a reason to stop beating.
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&work); err != nil && err != io.EOF {
		l.logf("controller link: could not read the reply: %v", err)
		return l.cfg.Interval
	}
	_, _ = io.Copy(io.Discard, resp.Body)

	// Enrolment: the reply may carry the credential to use from now on, which
	// retires the join key this installation started with. The stored one
	// outranks the environment from here on, so a join key that has been used
	// is dead and a *changed* one is the way to enrol again.
	if work.Token != "" && work.Token != l.credential() {
		l.state.enrol(work.Token, l.cfg.Token)
		l.logf("controller link: enrolled with %s; the credential from WEB_UI_CONTROLLER_TOKEN is no longer sent", l.cfg.URL)
	}

	l.run(work.Commands)
	return l.nextDelay(work.RetryAfterSeconds, l.now().Sub(start), len(work.Commands))
}

// failure records a beat that failed. The first one is written straight away,
// the same one again only after failureRepeat: an installation whose credential
// the panel no longer accepts fails every beat, and a line every ten seconds for
// the life of the process is a log that hides everything else - while the
// retrying is exactly what lets it recover without a restart.
func (l *Link) failure(message string) {
	now := l.now()
	if message == l.lastFailure && now.Sub(l.lastFailureAt) < failureRepeat {
		return
	}
	l.lastFailure, l.lastFailureAt = message, now
	l.logf("%s", message)
}

// answered clears that memory and says so once.
func (l *Link) answered() {
	if l.lastFailure == "" {
		return
	}
	l.lastFailure = ""
	l.logf("controller link to %s is answering again", l.cfg.URL)
}

// nextDelay is the loop's whole policy in one place.
func (l *Link) nextDelay(retryAfter int, elapsed time.Duration, commands int) time.Duration {
	if commands > 0 || l.state.pending() > 0 {
		// Results are waiting: deliver them now, so the panel learns the
		// outcome in a round trip rather than an interval.
		return 0
	}
	if retryAfter > 0 {
		return clampRetry(time.Duration(retryAfter) * time.Second)
	}
	if elapsed >= fastReply {
		// The panel held the request: it is a long poll with nothing to say
		// yet, and the next one should go out at once.
		return 0
	}
	return l.cfg.Interval
}
