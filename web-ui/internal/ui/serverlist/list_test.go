package serverlist

import (
	"testing"

	"fyne.io/fyne/v2/test"

	"amneziawg-web-ui/web-ui/api"
	"amneziawg-web-ui/web-ui/internal/ui/env"
)

// The empty state is where a first-time operator stands still, so its button
// has to reach the create form: it runs the page's OpenCreate, and it exists
// only while there are no servers.
func TestEmptyStateOpensTheCreateForm(t *testing.T) {
	test.NewApp()

	opened := 0
	l := New(&env.Env{OpenCreate: func() { opened++ }})

	if !l.emptyCard.Visible() {
		t.Fatal("the empty card is hidden while the list holds nothing")
	}

	l.create.OnTapped()
	if opened != 1 {
		t.Errorf("the button ran OpenCreate %d times, want once", opened)
	}

	l.Render([]api.Server{{ID: "s1", Name: "s1"}})
	if l.emptyCard.Visible() {
		t.Error("the empty card stayed after a server arrived")
	}
}

// A list built without a page - a component on its own, or a test - has no
// form to open, and pressing the button must not panic on the nil callback.
func TestEmptyStateButtonWithoutAPage(t *testing.T) {
	test.NewApp()

	l := New(&env.Env{})
	l.create.OnTapped()
}
