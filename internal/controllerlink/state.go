package controllerlink

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"time"

	"amneziawg-web-ui/internal/api"
)

const (
	// executedKeep is how many command ids are remembered. A panel resends a
	// command only until it has the result, so the window is small; the cap
	// is there so the file cannot grow without a bound.
	executedKeep = 128
	// executedTTL forgets ids eventually: a command id is never reused by a
	// working panel, and a year of them is a file nobody wants to read.
	executedTTL = time.Hour
)

// state is what has to survive a restart: the results the panel has not taken
// yet, the ids of the commands already executed - so a re-delivery does not run
// a second time - and the credential the panel issued when this installation
// enrolled.
type state struct {
	path     string
	executed map[string]executedCommand
	results  []api.ControllerResult
	now      func() time.Time

	// token is the credential the panel issued at enrolment. It outranks the
	// one in the environment, which is a join key that stops working the
	// moment it has been used.
	token string
	// enrolledAt is when that credential arrived, epoch seconds.
	enrolledAt float64
	// envFingerprint is the hash of the environment credential that was in
	// force when it did. A different value means the operator changed it, and
	// changing it is how an installation enrols again: the environment is the
	// written intent, the state file is what this installation ended up with.
	envFingerprint string
}

// executedCommand remembers one answer, and when it was given.
type executedCommand struct {
	At     float64              `json:"at"`
	Result api.ControllerResult `json:"result"`
}

// snapshot is the file shape. It is flat on purpose: an operator reading it
// should see what is queued, what has been done and which credential this
// installation is using, without a schema.
type snapshot struct {
	Token          string                     `json:"token,omitempty"`
	EnrolledAt     float64                    `json:"enrolled_at,omitempty"`
	EnvFingerprint string                     `json:"env_fingerprint,omitempty"`
	Executed       map[string]executedCommand `json:"executed"`
	Results        []api.ControllerResult     `json:"results"`
}

// openState loads the file, and starts empty when there is none or it cannot be
// read: losing the queue is worse than a panic, but a crashed loop is worse
// than both, and the panel will resend what it has not seen answered.
func openState(path string) *state {
	s := &state{path: path, executed: map[string]executedCommand{}, now: time.Now}
	if path == "" {
		return s
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		log.Printf("controller link: %s is not readable (%v); starting from empty state", path, err)
		return s
	}
	if snap.Executed != nil {
		s.executed = snap.Executed
	}
	s.results = snap.Results
	s.token = snap.Token
	s.enrolledAt = snap.EnrolledAt
	s.envFingerprint = snap.EnvFingerprint
	return s
}

// credential is the token to put on the next beat: the one the panel issued if
// the environment has not changed since, and otherwise the environment's.
//
// That rule is the whole of re-enrolment, and it needs no switch of its own. A
// join key that has been used is dead, so leaving it in the compose file is
// harmless; changing it is the operator saying "use this one now", and the next
// beat carries it. If the panel issues a credential again, it replaces the
// stored one.
func (s *state) credential(env string) string {
	if s.token != "" && s.envFingerprint == fingerprint(env) {
		return s.token
	}
	return env
}

// enrol records the credential the panel issued, together with the environment
// value that got it, so the stored one stays in force until that value changes.
func (s *state) enrol(token, env string) {
	s.token = token
	s.enrolledAt = float64(s.now().Unix())
	s.envFingerprint = fingerprint(env)
	s.save()
}

// enrolled reports whether a credential issued by a panel is in force for this
// environment value.
func (s *state) enrolled(env string) bool {
	return s.token != "" && s.envFingerprint == fingerprint(env)
}

// fingerprint is the hash of the environment credential, so the file names the
// value that enrolled this installation without keeping a second copy of it.
func fingerprint(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// record remembers an answer, and forgets the oldest ones once the window is
// full.
func (s *state) record(id string, result api.ControllerResult) {
	s.executed[id] = executedCommand{At: float64(s.now().Unix()), Result: result}
	s.prune()
}

// executedResult reports the answer an id already has, if it has one.
func (s *state) executedResult(id string) (api.ControllerResult, bool) {
	done, ok := s.executed[id]
	return done.Result, ok
}

// queue adds one answer to what the next beat carries.
func (s *state) queue(result api.ControllerResult) {
	s.results = append(s.results, result)
}

// pending is how many answers are waiting to be delivered.
func (s *state) pending() int {
	return len(s.results)
}

// pendingResults is a copy: the beat is marshalled after this, and the slice
// must not be handed to the encoder while the queue is still being trimmed.
func (s *state) pendingResults() []api.ControllerResult {
	return append([]api.ControllerResult(nil), s.results...)
}

// delivered drops the answers a successful beat carried.
func (s *state) delivered(count int) {
	switch {
	case count <= 0:
		return
	case count >= len(s.results):
		s.results = nil
	default:
		s.results = s.results[count:]
	}
	s.save()
}

// prune trims the remembered ids: by age first, then by count.
func (s *state) prune() {
	cutoff := s.now().Add(-executedTTL).Unix()
	for id, done := range s.executed {
		if int64(done.At) < cutoff {
			delete(s.executed, id)
		}
	}
	if len(s.executed) <= executedKeep {
		return
	}

	type entry struct {
		id string
		at float64
	}
	entries := make([]entry, 0, len(s.executed))
	for id, done := range s.executed {
		entries = append(entries, entry{id: id, at: done.At})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].at < entries[j].at })
	for _, old := range entries[:len(entries)-executedKeep] {
		delete(s.executed, old.id)
	}
}

// save writes the file for the next start. A failure is logged and swallowed:
// the loop must keep beating even when the volume is read-only, which is what a
// misconfigured mount looks like - the alternative is a panel that stops
// answering because it could not remember two command ids.
func (s *state) save() {
	if s.path == "" {
		return
	}
	data, err := json.MarshalIndent(snapshot{
		Token:          s.token,
		EnrolledAt:     s.enrolledAt,
		EnvFingerprint: s.envFingerprint,
		Executed:       s.executed,
		Results:        s.results,
	}, "", "  ")
	if err != nil {
		log.Printf("controller link: could not encode the state: %v", err)
		return
	}

	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".controller-state-*")
	if err != nil {
		log.Printf("controller link: could not write %s: %v", s.path, err)
		return
	}
	name := tmp.Name()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		log.Printf("controller link: could not write %s: %v", s.path, err)
		return
	}
	// The file names the commands this installation ran; nobody else reads
	// it, and 0600 is what the rest of the volume uses.
	_ = tmp.Chmod(0o600)
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		log.Printf("controller link: could not write %s: %v", s.path, err)
		return
	}
	if err := os.Rename(name, s.path); err != nil {
		_ = os.Remove(name)
		log.Printf("controller link: could not replace %s: %v", s.path, err)
	}
}
