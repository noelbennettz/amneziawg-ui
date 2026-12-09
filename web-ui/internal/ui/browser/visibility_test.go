//go:build !js || !wasm

package browser

import (
	"testing"
	"time"
)

// The hand-over the polling loops rely on: a waiter that took the channel before
// the page came back is woken by it, and one that takes it afterwards waits for
// the next transition instead of being told about a wake-up that already
// happened. A lost wake-up parks a loop for as long as the page stays open.
func TestVisibilitySignalHandsOverTheWakeUp(t *testing.T) {
	signal := &visibilitySignal{visible: make(chan struct{})}

	waiting := signal.wait()
	signal.notify()

	select {
	case <-waiting:
	case <-time.After(time.Second):
		t.Fatal("the waiter that was already waiting did not wake")
	}

	next := signal.wait()
	if next == waiting {
		t.Fatal("the woken channel is still the one waiters get")
	}
	select {
	case <-next:
		t.Fatal("a waiter that arrived after the wake-up was woken by it")
	default:
	}
}

// Every loop waiting on the same transition wakes: the page has three pollers.
func TestVisibilitySignalWakesEveryWaiter(t *testing.T) {
	signal := &visibilitySignal{visible: make(chan struct{})}
	waiters := []<-chan struct{}{signal.wait(), signal.wait(), signal.wait()}

	signal.notify()
	for i, waiter := range waiters {
		select {
		case <-waiter:
		case <-time.After(time.Second):
			t.Fatalf("waiter %d did not wake", i)
		}
	}
}
