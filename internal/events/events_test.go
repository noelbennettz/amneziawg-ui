package events

import (
	"sync"
	"testing"
	"time"

	"amneziawg-web-ui/internal/api"
)

func TestBusKeepsTheNewestAndDropsTheRest(t *testing.T) {
	bus := New(3)
	for i := 0; i < 5; i++ {
		bus.Publish(api.Event{Kind: ClientExpired, Title: "c"})
	}

	recent := bus.Recent(10)
	if len(recent) != 3 {
		t.Fatalf("kept %d events, want the ring of 3", len(recent))
	}
	// Newest first: the ids count up, so the first entry carries the highest.
	if recent[0].ID <= recent[1].ID || recent[1].ID <= recent[2].ID {
		t.Errorf("order = %s, %s, %s; want newest first", recent[0].ID, recent[1].ID, recent[2].ID)
	}
	if recent[0].Time == 0 {
		t.Error("the bus did not stamp a time on the event")
	}
}

func TestBusHandsEveryEventToTheSubscriber(t *testing.T) {
	bus := New(10)
	var mu sync.Mutex
	var seen []string
	bus.Subscribe(func(e api.Event) {
		mu.Lock()
		seen = append(seen, e.Kind)
		mu.Unlock()
	})

	bus.Publish(api.Event{Kind: ClientQuota})
	bus.Publish(api.Event{Kind: PanelStarted})

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen[0] != ClientQuota || seen[1] != PanelStarted {
		t.Errorf("subscriber saw %v", seen)
	}
}

// The event a caller hands in is not modified: the suspender publishes fields
// it still owns afterwards.
func TestBusLeavesTheCallersEventAlone(t *testing.T) {
	bus := New(4)
	original := api.Event{Kind: ClientExpired, Time: 1234}
	stored := bus.Publish(original)

	if original.ID != "" || original.Time != 1234 {
		t.Errorf("the caller's event was written to: %+v", original)
	}
	if stored.ID == "" || stored.Time != 1234 {
		t.Errorf("stored = %+v, want an id and the caller's time", stored)
	}
}

// Recent(0) is "everything held", which is what the diagnostics page asks for.
func TestRecentWithoutALimitReturnsTheRing(t *testing.T) {
	bus := New(5)
	bus.Publish(api.Event{Kind: PanelStarted})
	if got := bus.Recent(0); len(got) != 1 {
		t.Errorf("Recent(0) = %d events, want 1", len(got))
	}
}

// A bus with nobody subscribed is the normal state of a panel without a
// webhook, and publishing to it must stay a no-op rather than a nil panic.
func TestPublishWithoutASubscriberIsFine(t *testing.T) {
	bus := New(2)
	bus.Publish(api.Event{Kind: ServerStopped, Time: float64(time.Now().Unix())})
	if len(bus.Recent(0)) != 1 {
		t.Error("the ring did not record the event")
	}
}

func TestKnownKinds(t *testing.T) {
	for _, kind := range Kinds {
		if !Known(kind) {
			t.Errorf("%q is listed but not known", kind)
		}
	}
	if Known("client.something") {
		t.Error("an unknown kind was accepted")
	}
}
