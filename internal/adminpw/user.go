package adminpw

// The login name, which is the other half of the credential this package owns.
//
// WEB_UI_USER is the name a deployment was started with, and while it is set
// nothing here writes or reads a file: an environment variable an operator
// spelled out beats whatever a previous run stored. A deployment that did not
// set it - the compose file says nothing, or says it empty - has no name of its
// own either, which is why the first-run page asks for one and stores it in
// admin.user next to the password hash. Until somebody chooses, and for every
// installation that never had to, the name is DefaultUser.

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"amneziawg-web-ui/internal/atomicfile"
)

const (
	// UserFileName is the file on the config volume that holds the name chosen
	// on the first-run page.
	UserFileName = "admin.user"

	// DefaultUser is the name in force when nobody chose one: the image's
	// historical default, and what a panel started with neither WEB_UI_USER
	// nor a chosen name answers to.
	DefaultUser = "admin"

	// MaxUserLength bounds the login name. It is generous for a name and
	// short enough that a Basic credential stays a header, not a body.
	MaxUserLength = 64

	// userCheckInterval is how often the name file is looked at for a change,
	// the same second the password file gets: a name rewritten from a shell
	// reaches the running panel without a restart.
	userCheckInterval = time.Second
)

// ValidateUserName is what both the setup page and WEB_UI_USER are checked
// against. A name is typed by a person and then used in an HTTP form and in
// "curl -u user:password", so no whitespace (it would be invisible in the
// form), no colon (a Basic credential is split at the first one) and nothing
// that cannot be printed.
func ValidateUserName(name string) error {
	switch {
	case name == "":
		return errors.New("the login name cannot be empty")
	case len(name) > MaxUserLength:
		return fmt.Errorf("the login name is %d bytes, want at most %d", len(name), MaxUserLength)
	case strings.ContainsAny(name, ": \t\r\n"):
		return errors.New("the login name cannot contain a colon or whitespace")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return errors.New("the login name cannot contain control characters")
		}
	}

	return nil
}

// UserStore is the login name in force. Like the password store it re-reads its
// file when it changes, so a name written by the setup page - or by hand -
// takes effect in the running panel.
type UserStore struct {
	path string

	// fromEnv is WEB_UI_USER. When it is set the file is not read at all.
	fromEnv bool

	mu      sync.Mutex
	stored  string
	checked time.Time

	now func() time.Time
}

// OpenUser resolves the name: envUser when it is set, the stored one otherwise,
// and DefaultUser when there is neither. An unparsable WEB_UI_USER stops the
// start - a panel nobody can name is a panel nobody can log in to.
func OpenUser(path, envUser string) (*UserStore, error) {
	s := &UserStore{path: path, now: time.Now}

	if envUser = strings.TrimSpace(envUser); envUser != "" {
		if err := ValidateUserName(envUser); err != nil {
			return nil, fmt.Errorf("WEB_UI_USER: %w", err)
		}
		s.stored, s.fromEnv = envUser, true

		return s, nil
	}

	name, err := readUser(path)
	switch {
	case err == nil:
		s.stored = name
	case !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	return s, nil
}

// User is the name a login is checked against.
func (s *UserStore) User() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()

	if s.stored == "" {
		return DefaultUser
	}

	return s.stored
}

// Chosen reports whether somebody named this panel: WEB_UI_USER, or a name
// written on the first-run page. False is what makes that page ask for one.
func (s *UserStore) Chosen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()

	return s.stored != ""
}

// Set stores the name chosen on the first-run page and adopts it, so the login
// it leads to works without a restart. Nothing is written when WEB_UI_USER is
// set, because that name is not this page's to replace.
func (s *UserStore) Set(name string) error {
	name = strings.TrimSpace(name)
	if err := ValidateUserName(name); err != nil {
		return err
	}
	if s.fromEnv {
		return errors.New("WEB_UI_USER is set: the login name comes from the environment")
	}
	if err := WriteUser(s.path, name); err != nil {
		return err
	}

	s.mu.Lock()
	s.stored = name
	s.checked = s.now()
	s.mu.Unlock()

	return nil
}

// refreshLocked re-reads the name file when it has changed, at most once per
// userCheckInterval. A file that cannot be read keeps the name in force: a
// half-written name must not lock the operator out.
func (s *UserStore) refreshLocked() {
	if s.fromEnv {
		return
	}
	now := s.now()
	if now.Sub(s.checked) < userCheckInterval {
		return
	}
	s.checked = now

	name, err := readUser(s.path)
	if err != nil || name == s.stored {
		return
	}
	s.stored = name
}

// WriteUser stores a name with the permissions the rest of the credential has:
// an operator with a shell in the container can read it anyway, and nothing
// else needs to. A name is not a secret, but it is half of one.
func WriteUser(path, name string) error {
	if err := ValidateUserName(name); err != nil {
		return err
	}

	return atomicfile.Write(path, []byte(name+"\n"), 0o600)
}

// EnsureUser returns the login name in force and makes it explicit: a panel
// that never chose one gets the default written to its name file. The setup
// page is what normally closes that question, and "reset-password" closes the
// setup page - so without this a reset panel answers to a name nobody wrote
// down.
func EnsureUser(path string) (string, error) {
	name, err := readUser(path)
	switch {
	case err == nil:
		return name, nil
	case !errors.Is(err, os.ErrNotExist):
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	if err := WriteUser(path, DefaultUser); err != nil {
		return "", err
	}

	return DefaultUser, nil
}

// readUser loads and checks the name file. There is no modification time to
// compare on purpose: a file rewritten twice inside one tick of a coarse
// filesystem clock keeps its timestamp, so the name itself is what is compared.
// It is a handful of bytes, which cannot lie about having changed.
func readUser(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(string(data))
	if err := ValidateUserName(name); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}

	return name, nil
}
