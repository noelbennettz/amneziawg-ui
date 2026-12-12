package manager

import (
	"encoding/base64"
	"errors"
	"testing"

	"amneziawg-web-ui/internal/api"
	"amneziawg-web-ui/internal/wgconf"
)

// The shape of a generated parameter set is the shared generator's business
// and is tested there. What belongs here are the two fields it deliberately
// leaves alone, because only the backend can fill them: the MTU it was asked
// for, and a key from a cryptographic source.
func TestGeneratedObfuscationParamsCarryTheMTUAndAKey(t *testing.T) {
	// 1425 is the last MTU with room for the 12-byte minimum padding under a
	// 1500-byte path; MaxMTU is covered below.
	for _, mtu := range []int{api.MinMTU, 1420, 1425} {
		p := generateObfuscationParams(mtu)

		if p.MTU != mtu {
			t.Errorf("MTU = %d, want %d", p.MTU, mtu)
		}
		key, err := base64.StdEncoding.DecodeString(p.HeaderProtectionKey)
		if err != nil {
			t.Errorf("MTU %d: header protection key %q is not base64: %v", mtu, p.HeaderProtectionKey, err)
			continue
		}
		if len(key) != 32 {
			t.Errorf("MTU %d: header protection key is %d bytes, want 32", mtu, len(key))
		}
		if err := validateObfuscationParams(&p, mtu); err != nil {
			t.Errorf("MTU %d: generated params rejected: %v", mtu, err)
		}
		if !p.RandomTrailers || !p.DisableCookies {
			t.Errorf("generated params should enable the 3.1 switches: %+v", p)
		}
	}
}

// Two servers must not come out with the same header protection key.
func TestGeneratedHeaderProtectionKeysDiffer(t *testing.T) {
	first := generateObfuscationParams(api.MinMTU).HeaderProtectionKey
	second := generateObfuscationParams(api.MinMTU).HeaderProtectionKey
	if first == second {
		t.Fatalf("both servers got the same key %q", first)
	}
}

// A tunnel MTU with no room left for the 12-byte minimum padding cannot carry
// obfuscation: every full-size packet would go past 1500. The generator's
// window collapses onto its floor there, and validation is what refuses it.
func TestMaxMTUHasNoRoomForObfuscation(t *testing.T) {
	p := generateObfuscationParams(api.MaxMTU)
	if err := validateObfuscationParams(&p, api.MaxMTU); err == nil {
		t.Fatalf("obfuscation at MTU %d was accepted", api.MaxMTU)
	}
}

// validateObfuscationParams is a thin wrapper: the rules are the shared ones,
// and its own job is to turn them into one error the handlers can map to a
// 400 - including the MTU-dependent checks, which it used to skip entirely.
func TestValidateObfuscationParamsReportsSharedRules(t *testing.T) {
	p := api.ObfuscationParams{
		Jc: 8, Jmin: 8, Jmax: 80,
		S1: 50, S2: 50, S3: 50, S4: 50,
		H1: 1, H2: 2, H3: 3, H4: 4,
	}
	if err := validateObfuscationParams(&p, api.MinMTU); err != nil {
		t.Fatalf("valid parameters rejected: %v", err)
	}

	p.S1 = api.MinMTU - 147 // one past MTU-148
	if err := validateObfuscationParams(&p, api.MinMTU); err == nil {
		t.Fatal("want the MTU-dependent rule to be enforced, got no error")
	}

	if err := validateObfuscationParams(nil, api.MinMTU); err == nil {
		t.Fatal("want an error for a missing parameter set, got none")
	}
}

// A create request carries only the fields the operator filled in, so the
// missing ones have to come from the generator rather than arriving as zero:
// the create form's generate button leaves the fields it does not roll blank,
// and a literal reading of that set answered "Jmin (0) must be in [1, 65535]".
func TestCompleteObfuscationParamsFillsWhatARequestLeftOut(t *testing.T) {
	jmin, s1 := 9, 200
	got := completeObfuscationParams(
		&api.ObfuscationRequest{Jmin: &jmin, S1: &s1},
		*api.GenerateObfuscation(api.MinMTU, true), api.MinMTU)

	if got.Jmin != jmin || got.S1 != s1 {
		t.Errorf("a supplied value was replaced: %+v", got)
	}
	if got.Jmax <= got.Jmin || got.Jmax > api.MinMTU {
		t.Errorf("Jmax = %d does not sit above Jmin %d and inside the MTU", got.Jmax, got.Jmin)
	}
	for name, value := range map[string]int{
		"Jc": got.Jc, "S2": got.S2, "S3": got.S3, "S4": got.S4,
		"H1": got.H1, "H2": got.H2, "H3": got.H3, "H4": got.H4,
	} {
		if value == 0 {
			t.Errorf("%s was left at zero", name)
		}
	}
	if problems := got.Validate(api.MinMTU); len(problems) > 0 {
		t.Errorf("the completed set is not legal: %v", problems)
	}
	if !got.RandomTrailers || !got.DisableCookies {
		t.Error("an absent switch did not take its default")
	}
}

// What the request did send is kept, including values a generated set would
// never produce: Jc = 0 is legal, and both switches can be turned off.
func TestCompleteObfuscationParamsKeepsDeliberateValues(t *testing.T) {
	jc, h4, off := 0, 1, false
	got := completeObfuscationParams(
		&api.ObfuscationRequest{Jc: &jc, H4: &h4, RandomTrailers: &off, DisableCookies: &off},
		*api.GenerateObfuscation(api.MinMTU, true), api.MinMTU)

	if got.Jc != 0 {
		t.Errorf("Jc = %d, want the 0 the request sent", got.Jc)
	}
	if got.RandomTrailers || got.DisableCookies {
		t.Errorf("the switches were turned back on: %+v", got)
	}
	// H4 = 1 is taken, so the other three must not reuse it.
	if got.H1 == 1 || got.H2 == 1 || got.H3 == 1 {
		t.Errorf("a filled header duplicates H4: %d/%d/%d/%d", got.H1, got.H2, got.H3, got.H4)
	}
	if problems := got.Validate(api.MinMTU); len(problems) > 0 {
		t.Errorf("the completed set is not legal: %v", problems)
	}
}

// The two bounds are completed as a pair: typing Jmax alone must not leave a
// generated Jmin above it.
func TestCompleteObfuscationParamsKeepsJminBelowJmax(t *testing.T) {
	jmax := 5
	got := completeObfuscationParams(
		&api.ObfuscationRequest{Jmax: &jmax},
		*api.GenerateObfuscation(api.MinMTU, true), api.MinMTU)

	if got.Jmax != 5 || got.Jmin >= got.Jmax {
		t.Errorf("Jmin/Jmax = %d/%d, want a pair below 5", got.Jmin, got.Jmax)
	}
	if problems := got.Validate(api.MinMTU); len(problems) > 0 {
		t.Errorf("the completed pair is not legal: %v", problems)
	}
}

// The set a new client starts from has to satisfy the rules the app enforces
// on everyone else.
func TestDefaultISettingsAreValid(t *testing.T) {
	if err := validateISettings(wgconf.DefaultISettings()); err != nil {
		t.Fatalf("the built-in defaults do not validate: %v", err)
	}
}

// A malformed signature packet is a bad request, not a server error, and it is
// rejected before any client is created.
func TestAddClientRejectsAMalformedSignaturePacket(t *testing.T) {
	m, _ := newTestManager(t)

	_, _, err := m.AddClient("s1", api.AddClientRequest{Name: "alice", ApplyISettings: true, ISettings: map[string]string{"i1": "<b 0xabc>"}})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("want ErrInvalid, got %v", err)
	}
	if got := m.ClientCount(); got != 0 {
		t.Errorf("nothing should have been created, got %d clients", got)
	}
}
