package manager

import (
	"fmt"
	"strings"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/awg"
)

// generateObfuscationParams generates a full set of AmneziaWG 3.1 obfuscation
// parameters, including a header protection key. Obfuscation in this app is
// always AmneziaWG 3.x - there's no more separate 1.0/1.5/2.0 mode.
//
// The parameters themselves come from the shared generator, so an API caller
// that sends none gets the same shape the create form would have sent -
// including the four separate paddings, which is the default on both sides.
// Only the two fields it cannot know are filled in here: the MTU, and a key
// from a cryptographic source.
func generateObfuscationParams(mtu int) api.ObfuscationParams {
	p := api.GenerateObfuscation(mtu, true)
	p.MTU = mtu
	p.HeaderProtectionKey = awg.RandomKey()
	return *p
}

// RollObfuscationParams answers the create form's generate button: a fresh set
// for a server that does not exist yet, rolled at the MTU the form holds. An
// MTU the engine would refuse falls back to the deployment default, which is
// the value the form would have sent anyway.
//
// The header protection key is not part of the answer. It has to be created
// with the server, so the key every client config copies stays the one the
// interface runs with; a preview that carried a key would invite an operator to
// paste a key no interface holds.
func (m *Manager) RollObfuscationParams(mtu int) api.ObfuscationParams {
	if mtu < api.MinMTU || mtu > api.MaxMTU {
		mtu = m.settings.DefaultMTU
	}
	p := api.GenerateObfuscation(mtu, true)
	p.MTU = mtu
	return *p
}

// completeObfuscationParams turns a create request's parameter set into the
// full one the server is written with: every number and switch the request
// left out comes from a freshly generated set, and every value it carries is
// kept exactly as sent.
//
// The create form sends only the fields an operator filled in, so "absent"
// is the normal case - and an absent JSON number would otherwise arrive as
// zero, which awg(8) refuses for Jmin, Jmax, S1-S4 and H1-H4. Treating zero
// as "generate" instead needs a pointer to tell it apart from a deliberate
// Jc = 0, which is why the request has its own type.
//
// Jmin and Jmax are completed as a pair: a supplied bound that the generated
// partner would contradict moves the missing one to the nearest value that
// satisfies Jmin < Jmax <= MTU, so typing one of the two does not require
// typing both. H1-H4 are filled with the first numbers no supplied header
// already uses, which keeps a set with some headers typed legal and distinct
// instead of landing on a duplicate.
func completeObfuscationParams(given *api.ObfuscationRequest, generated api.ObfuscationParams, mtu int) api.ObfuscationParams {
	out := api.ObfuscationParams{
		Jc:                     orDefault(given.Jc, generated.Jc),
		ContentPaddingAddition: string(given.ContentPaddingAddition),
		RekeyAfterTime:         string(given.RekeyAfterTime),
		RekeyTimeout:           string(given.RekeyTimeout),
		RejectAfterTime:        string(given.RejectAfterTime),
		KeepaliveTimeout:       string(given.KeepaliveTimeout),
		MaxHandshakeAttempts:   string(given.MaxHandshakeAttempts),
		PersistentKeepalive:    string(given.PersistentKeepalive),
		HeaderProtectionKey:    given.HeaderProtectionKey,
		RandomTrailers:         orDefault(given.RandomTrailers, true),
		DisableCookies:         orDefault(given.DisableCookies, true),
		MTU:                    mtu,
	}

	switch {
	case given.Jmin == nil && given.Jmax == nil:
		out.Jmin, out.Jmax = generated.Jmin, generated.Jmax
	case given.Jmin == nil:
		out.Jmax = *given.Jmax
		out.Jmin = generated.Jmin
		// Below one is not a value awg(8) accepts: leave a pair that
		// cannot be satisfied (Jmax = 1) for Validate to report, rather
		// than turning it into a different refusal.
		if out.Jmin >= out.Jmax {
			out.Jmin = max(1, out.Jmax-1)
		}
	case given.Jmax == nil:
		out.Jmin = *given.Jmin
		out.Jmax = min(mtu, max(generated.Jmax, out.Jmin+1))
	default:
		out.Jmin, out.Jmax = *given.Jmin, *given.Jmax
	}

	out.S1 = orDefault(given.S1, generated.S1)
	out.S2 = orDefault(given.S2, generated.S2)
	out.S3 = orDefault(given.S3, generated.S3)
	out.S4 = orDefault(given.S4, generated.S4)

	headers := []struct {
		given    *int
		fillInto *int
	}{{given.H1, &out.H1}, {given.H2, &out.H2}, {given.H3, &out.H3}, {given.H4, &out.H4}}
	used := map[int]bool{}
	for _, header := range headers {
		if header.given != nil {
			*header.fillInto = *header.given
			used[*header.given] = true
		}
	}
	next := api.MinHeader
	for _, header := range headers {
		if header.given != nil {
			continue
		}
		for used[next] {
			next++
		}
		*header.fillInto = next
		used[next] = true
	}

	return out
}

// orDefault answers the value a request sent, or the generated one when the
// field was absent.
func orDefault[T any](value *T, fallback T) T {
	if value == nil {
		return fallback
	}
	return *value
}

// validateObfuscationParams rejects a parameter set awg(8) or amneziawg-go
// would refuse later, when the failure would only show up as an interface
// that will not come up. The rules live in the shared api package, next to
// the type they describe, so the create form checks exactly these and the two
// sides cannot drift apart.
func validateObfuscationParams(p *api.ObfuscationParams, mtu int) error {
	if p == nil {
		return fmt.Errorf("obfuscation parameters are required")
	}
	if problems := p.Validate(mtu); len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return nil
}

// validateISettings checks a whole I1-I5 set against the grammar
// amneziawg-go parses in newObfChain. Without it a typo travels all the way
// into a client .conf and surfaces as a tunnel that will not start, on the
// user's machine rather than here. The grammar itself lives in the shared api
// package, so the client dialog rejects exactly the same values.
func validateISettings(settings api.ISettings) error {
	if problems := api.ValidateISettings(settings); len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return nil
}
