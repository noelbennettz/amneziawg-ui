package controllerlink

import (
	"context"
	"encoding/base64"
	"strings"
	"time"

	"amneziawg-web-ui/internal/api"
)

// run executes the commands of one reply, in order. An id that has been run
// before is not run again: the answer that was given then is queued again
// instead, because a repeated delivery is the panel asking whether the first
// one arrived, not asking for it twice.
func (l *Link) run(commands []api.ControllerCommand) {
	if len(commands) == 0 {
		return
	}
	for _, command := range commands {
		if command.ID != "" {
			if done, ok := l.state.executedResult(command.ID); ok {
				l.state.queue(done)
				continue
			}
		}
		result := l.execute(command)
		if command.ID != "" {
			l.state.record(command.ID, result)
		}
		l.state.queue(result)
	}
	l.state.save()
}

// execute turns one command into one result. A command that never ran - an id
// with nothing behind it, an expiry that has passed, a body that is not base64
// - carries an Error and no status, which is a different answer from a request
// that ran and failed.
func (l *Link) execute(command api.ControllerCommand) api.ControllerResult {
	result := api.ControllerResult{ID: command.ID}
	if command.ID == "" {
		result.Error = "a command with no id cannot be answered twice"
		return result
	}
	if command.Expires > 0 && float64(l.now().Unix()) > command.Expires {
		result.Error = "expired"
		return result
	}
	var body []byte
	if command.Body != "" {
		decoded, err := base64.StdEncoding.DecodeString(command.Body)
		if err != nil {
			result.Error = "the body is not base64"
			return result
		}
		body = decoded
	}

	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	status, out, err := l.cfg.Execute(ctx, strings.ToUpper(command.Method), command.Path, body)
	if err != nil {
		result.Error = err.Error()
		return result
	}

	result.Status = status
	if len(out) > resultLimit {
		out = out[:resultLimit]
		result.Truncated = true
	}
	result.Body = base64.StdEncoding.EncodeToString(out)
	return result
}

// clampRetry keeps a panel's request for a faster loop inside what this
// installation is willing to do.
func clampRetry(want time.Duration) time.Duration {
	switch {
	case want < minRetry:
		return minRetry
	case want > maxRetry:
		return maxRetry
	}
	return want
}
