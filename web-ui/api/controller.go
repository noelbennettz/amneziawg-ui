package api

// This file is the wire protocol between a push-mode installation and the
// panel it reports to. The beat is the instance document plus two fields, and
// the reply is work: scoped requests the installation executes and reports on
// the next beat.
//
// It exists so a batch behind NAT is not read-only. A panel that cannot call in
// cannot change anything either - unless the installation is willing to execute
// what comes back - and "willing" is the push switch. The commands are ordinary
// API requests, so the allow list that decides what a controller token reaches
// (httpapi.ControllerAllowed) decides what a command may touch: one table, not
// two vocabularies that drift.

// ControllerBeat is the body of the POST a push-mode installation makes: the
// instance document, flattened, plus the results of the last round and how long
// the panel may hold the request open.
type ControllerBeat struct {
	InstanceInfo
	// WaitSeconds is how long the installation will wait for work. The panel
	// answers as soon as it has something, or with an empty reply when the
	// wait runs out - which is what turns the beat into a long poll and keeps
	// a remote write from waiting a whole interval.
	WaitSeconds int `json:"wait_seconds,omitempty"`
	// Results are the answers to the commands of the previous reply, in the
	// order they were executed. They are sent until the panel has taken them:
	// a beat that fails carries them again.
	Results []ControllerResult `json:"results,omitempty"`
}

// ControllerResult is what one command amounted to. Body is the response body
// of the request, base64 because it may be a .conf or a PNG; Truncated says the
// installation capped it, and Error is set when the request never ran (an
// expired or unparseable command) rather than when it ran and failed - that is
// a status.
type ControllerResult struct {
	ID        string `json:"id"`
	Status    int    `json:"status"`
	Body      string `json:"body,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Error     string `json:"error,omitempty"`
}

// ControllerWork is what the panel answers a beat with: nothing, or a
// credential for this installation, and commands.
type ControllerWork struct {
	// Token is a credential the panel issued: the join key that was sent has
	// done its job, and this is what the installation must send from now on.
	// It is stored on the config volume and outranks the value in the
	// environment, which is how one join key enrols a whole batch without
	// every box keeping a working secret for the rest of its life.
	Token string `json:"token,omitempty"`
	// Commands is the work to run, in order.
	Commands []ControllerCommand `json:"commands,omitempty"`
	// RetryAfterSeconds overrides the installation's interval for the next
	// beat, so a panel with a queue can ask for a faster loop and one with
	// nothing to say can slow it down. The installation clamps it.
	RetryAfterSeconds int `json:"retry_after_seconds,omitempty"`
}

// ControllerCommand is one request for the installation to make against
// itself: the method and path of its own API, the JSON body base64-encoded, and
// when it stops being worth doing. ID is chosen by the panel and is what makes
// a repeated delivery harmless - the installation runs an ID once.
type ControllerCommand struct {
	ID      string  `json:"id"`
	Method  string  `json:"method"`
	Path    string  `json:"path"`
	Body    string  `json:"body,omitempty"`
	Expires float64 `json:"expires,omitempty"`
}
