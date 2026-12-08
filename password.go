package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"amneziawg-web-ui/internal/adminpw"
	"amneziawg-web-ui/internal/auth"
)

// programName is how the banner and the usage line spell the binary. The image
// installs it as "api", a development build is "server.bin", and the operator
// copies whichever one is on the command line in front of them.
func programName() string {
	if len(os.Args) == 0 {
		return "api"
	}
	return filepath.Base(os.Args[0])
}

// hashPassword prints the argon2id hash of the password read from r. The
// password comes from stdin and never from an argument: an argument is in the
// shell history and in the process list of every machine the command ran on.
func hashPassword(r io.Reader, w io.Writer) error {
	password, err := adminpw.ReadPassword(r)
	if err != nil {
		return err
	}
	encoded, err := adminpw.HashPassword(password)
	if err != nil {
		return err
	}
	fmt.Fprintln(w, encoded)

	return nil
}

// resetPassword writes a new random password's hash to path and prints the
// password itself. A panel already running against that file picks it up
// without a restart, and every session it issued stops being accepted.
func resetPassword(path, setupPath, userPath string, envSet bool, w io.Writer) error {
	password, err := adminpw.Reset(path)
	if err != nil {
		return err
	}

	// A hash has just been written, so a first run that nobody finished is
	// over: the pending setup link would otherwise keep the panel on the page
	// that sets a password it now already has.
	if err := adminpw.NewSetup(setupPath, path).Clear(); err != nil {
		return err
	}
	// That page is also where a deployment without WEB_UI_USER would have
	// chosen its login name. Closing it must not leave a panel with a
	// password and no name, so the default one is written down now.
	name, err := adminpw.EnsureUser(userPath)
	if err != nil {
		return err
	}

	fmt.Fprintf(w, "New admin password: %s\n", password)
	fmt.Fprintf(w, "Stored as an argon2id hash in %s (0600).\n", path)
	fmt.Fprintf(w, "Login name: %s (stored in %s when WEB_UI_USER is unset).\n", name, userPath)
	fmt.Fprintln(w, "A running panel adopts it within a second and ends every existing session.")
	if envSet {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Note: WEB_UI_PASSWORD is set, and an environment variable beats the stored")
		fmt.Fprintln(w, "hash. Remove it from the container's environment for the new password to")
		fmt.Fprintln(w, "take effect.")
	}

	return nil
}

// usage lists the two subcommands and what they are for.
func usage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s [command]\n", programName())
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Without a command it starts the panel and serves the web UI.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  hash-password    read a password from stdin, print its argon2id hash")
	fmt.Fprintf(w, "                   (for WEB_UI_PASSWORD; in a compose file $ is written as $$)\n")
	fmt.Fprintln(w, "  reset-password   generate a password, store its hash in /etc/amnezia/admin.hash,")
	fmt.Fprintln(w, "                   print it, and end every session the running panel issued")
	fmt.Fprintln(w, "  healthcheck      ask this panel's /status over loopback; exit 1 when it does not answer")
	fmt.Fprintln(w, "  help             print this")
}

// announceSetupToken tells the operator how to finish a first start: the panel
// has no password, and the setup page is the only way in. The token is printed
// once, expires an hour later, and is replaced - never extended - by the next
// start, so a log that outlives the process holds a link that has stopped
// working rather than a password that has not.
//
// The login name is printed when it is known. A deployment that never set
// WEB_UI_USER has none yet: the page asks for one, and saying so here is what
// tells the operator the form will have that field.
func announceSetupToken(w io.Writer, users *adminpw.UserStore, token string, expires time.Time) {
	line := "================================================================"
	named := users.Chosen()

	fmt.Fprintln(w)
	fmt.Fprintln(w, line)
	fmt.Fprintln(w, "  AmneziaWG Web UI: first start, no admin password yet")
	fmt.Fprintln(w, line)
	if named {
		fmt.Fprintf(w, "  User:  %s\n", users.User())
	} else {
		fmt.Fprintln(w, "  User:  none configured - choose one on the page below")
	}
	fmt.Fprintln(w, "")
	if named {
		fmt.Fprintln(w, "  Open this on the panel's own address and choose a password:")
	} else {
		// One line, not two: the documented way to find the link is
		// "grep -A5 'first start'", and a second line of instructions
		// pushes the token past the fifth.
		fmt.Fprintln(w, "  Open this on the panel's own address and choose a name and password:")
	}
	fmt.Fprintf(w, "    %s?token=%s\n", auth.SetupPath, token)
	fmt.Fprintln(w, "")
	fmt.Fprintf(w, "  The link works once and expires at %s.\n", expires.Local().Format("2006-01-02 15:04 MST"))
	fmt.Fprintln(w, "  Restarting the container prints a new one; nothing is stored")
	fmt.Fprintln(w, "  in the clear, and only the argon2id hash of the password you")
	fmt.Fprintln(w, "  choose is kept, in admin.hash on the config volume.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "  To set the password without the page, hash one and start the")
	fmt.Fprintln(w, "  container with WEB_UI_PASSWORD=<that hash>.")
	fmt.Fprintln(w, line)
	fmt.Fprintln(w)
}

// explainDefaultPassword is what a deployment that still carries the old
// default password is started with: a refusal, and the two ways out of it.
func explainDefaultPassword(w io.Writer, path string) {
	fmt.Fprintln(w, "Refusing to start: the configured password is \"changeme\".")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "The image used to ship that password, and anyone who reaches the port can")
	fmt.Fprintln(w, "type it. Pick one of these:")
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  * remove WEB_UI_PASSWORD, delete %s if the volume has one, and restart:\n", path)
	fmt.Fprintln(w, "    the panel then has no password of its own and prints a one-time link,")
	fmt.Fprintln(w, "    /setup?token=…, where you choose one:")
	fmt.Fprintln(w, "      docker compose up -d")
	fmt.Fprintln(w, "      docker compose logs app | grep -A5 'first start'")
	fmt.Fprintln(w, "  * or, when the stored file is what holds the old password, replace it in")
	fmt.Fprintln(w, "    place - a running panel adopts it within a second:")
	fmt.Fprintf(w, "      docker compose exec app %s reset-password\n", programName())
	fmt.Fprintln(w, "  * or set your own hash, keeping in mind that compose needs a literal $ as $$:")
	fmt.Fprintf(w, "      printf '%%s' 'your-password' | docker run --rm -i <image> %s hash-password\n", programName())
	fmt.Fprintln(w, "      # then WEB_UI_PASSWORD: \"<the hash, with $ written as $$>\" in the compose file")
	fmt.Fprintln(w)
}
