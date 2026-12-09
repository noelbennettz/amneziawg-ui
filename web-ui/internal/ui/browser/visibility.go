package browser

import "sync"

// visibilitySignal is the hand-over the polling loops wait on: they read the
// channel, and the page's visibility listener closes it.
//
// The loops skip a round while the page is hidden, and they have always
// returned early when it came back. The way they did that was a step of 500 ms
// with a visibility read in between: three loops, six document reads a second,
// for as long as the tab was open - and in the background, timers a browser
// throttles but does not stop, so a hidden tab kept waking the wasm scheduler.
//
// One channel instead: a loop that has nothing to do waits on it, which in
// WebAssembly is a parked goroutine with no timer behind it, and the listener
// in visibility_wasm.go closes it when the page is visible again. Sleeping
// between rounds is a single timer per interval - the interval the poll asks
// for, not a fifth of it. Closing and replacing the channel under the lock is
// what keeps a wake-up from landing between a loop's visibility check and its
// wait.
//
// The type carries no build tag so visibility_test.go exercises that hand-over
// natively: a lost wake-up parks a poll loop for as long as the page stays
// open, which no test on this machine would otherwise catch.
type visibilitySignal struct {
	mu      sync.Mutex
	visible chan struct{}
}

// wait returns the channel that closes when the page next becomes visible.
func (v *visibilitySignal) wait() <-chan struct{} {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.visible
}

// notify wakes every waiter and arms a fresh channel for the next transition.
func (v *visibilitySignal) notify() {
	v.mu.Lock()
	defer v.mu.Unlock()
	close(v.visible)
	v.visible = make(chan struct{})
}
