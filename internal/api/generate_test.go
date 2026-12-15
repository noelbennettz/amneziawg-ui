package api

import (
	"strings"
	"testing"
)

// Both sides generate through this: the create form's simple mode sends what
// it produces without ever showing the user a field to fix, and the backend
// falls back to it for an API caller that sends no parameters. So whatever it
// rolls has to already satisfy Validate, at every MTU where obfuscation can
// fit and on every roll - a set that is invalid one time in a thousand
// surfaces as a create that fails for no visible reason.
func TestGenerateObfuscationAlwaysValidates(t *testing.T) {
	// 1425 is the last MTU with room for the 12-byte minimum padding under a
	// 1500-byte path.
	for _, mtu := range []int{MinMTU, 1330, 1420, 1425} {
		for _, distinct := range []bool{false, true} {
			for range 500 {
				p := GenerateObfuscation(mtu, distinct)

				if problems := p.Validate(mtu); len(problems) > 0 {
					t.Fatalf("MTU %d, distinct %v: generated %+v, rejected by its own validation:\n%s",
						mtu, distinct, p, strings.Join(problems, "\n"))
				}
				if !p.RandomTrailers || !p.DisableCookies {
					t.Fatalf("MTU %d: the 3.1 switches should default to on, got %+v", mtu, p)
				}
				if p.H1 != 1 || p.H2 != 2 || p.H3 != 3 || p.H4 != 4 {
					t.Fatalf("MTU %d: headers should stay at the standard types, got %d/%d/%d/%d",
						mtu, p.H1, p.H2, p.H3, p.H4)
				}
				// The junk burst is client-only and precedes the handshake:
				// the generator keeps its count short.
				if p.Jc < 1 || p.Jc > MaxGeneratedJc {
					t.Fatalf("MTU %d: generated Jc %d outside 1-%d", mtu, p.Jc, MaxGeneratedJc)
				}
				// The key is the backend's to generate, from a cryptographic
				// source; the generator must not hand one out.
				if p.HeaderProtectionKey != "" {
					t.Fatalf("MTU %d: generated a header protection key %q", mtu, p.HeaderProtectionKey)
				}
				// A full transport packet - tunnel MTU plus the WireGuard
				// transport overhead plus the padding plus IPv4/UDP - should
				// stay under a standard 1500-byte path, or every one of them
				// is sent as fragments. Past a tunnel MTU of about 1425 that
				// is not reachable at all, and all the generator can do is not
				// make it worse than the floor.
				if wire := mtu + TransportPacketBytes + p.S4; wire > AssumedPathMTU && p.S4 != MinRecommendedPadding {
					t.Fatalf("MTU %d: a full transport packet would be %d bytes on the wire (S4 %d)", mtu, wire, p.S4)
				}
			}
		}
	}
}

// The opt-in shape, for anyone who wants to follow the vendor's advice for
// header protection with random trailers: one padding for all four message
// types.
func TestGenerateObfuscationRepeatsOnePadding(t *testing.T) {
	for range 100 {
		p := GenerateObfuscation(MinMTU, false)
		if !(p.S1 == p.S2 && p.S2 == p.S3 && p.S3 == p.S4) {
			t.Fatalf("want all four paddings equal, got %d/%d/%d/%d", p.S1, p.S2, p.S3, p.S4)
		}
	}
}

// The shape the app ships - the simple mode, the backend fallback and the
// form's switch all ask for it - has to actually produce four different
// numbers, and has to keep the padded sizes of the three handshake messages
// apart. A draw that happened to repeat itself, or that landed on
// S1+56 = S2, would be a silent no-op or a handshake one side cannot read.
func TestGenerateObfuscationRollsFourDifferentPaddings(t *testing.T) {
	for range 200 {
		p := GenerateObfuscation(MinMTU, true)
		s := []int{p.S1, p.S2, p.S3, p.S4}

		for i := range s {
			for j := i + 1; j < len(s); j++ {
				if s[i] == s[j] {
					t.Fatalf("paddings %v are not all different", s)
				}
			}
		}
		if p.S1+56 == p.S2 || p.S1+84 == p.S3 || p.S2+28 == p.S3 {
			t.Fatalf("padded handshake sizes collide: S1..S4 = %v", s)
		}
	}
}

// A window too narrow for four values still has to produce four legal ones -
// the MTU, not the switch, is what limits the choice there.
func TestGenerateObfuscationFillsACrampedWindow(t *testing.T) {
	// 16 is the ceiling at MTU 1424: two values, 15 and 16.
	for range 100 {
		p := GenerateObfuscation(1424, true)
		for _, value := range []int{p.S1, p.S2, p.S3, p.S4} {
			if value < MinRecommendedPadding || value > 16 {
				t.Fatalf("MTU 1424: padding %d outside the 15-16 window: %+v", value, p)
			}
		}
		if problems := p.Validate(1424); len(problems) > 0 {
			t.Fatalf("MTU 1424: generated a set its own validation rejects:\n%s", strings.Join(problems, "\n"))
		}
	}
}

// At an MTU that leaves no room the window collapses onto its floor, and
// "separately" cannot mean anything - the four still have to be legal.
func TestPaddingsCollapseOnACrampedMTU(t *testing.T) {
	s1, s2, s3, s4 := RecommendedPaddings(MaxMTU, true)

	if s1 != MinRecommendedPadding || s2 != MinRecommendedPadding ||
		s3 != MinRecommendedPadding || s4 != MinRecommendedPadding {
		t.Fatalf("want all four at the floor %d, got %d/%d/%d/%d", MinRecommendedPadding, s1, s2, s3, s4)
	}
}

// Above the MTU where the padding window closes there is no set that both
// keeps the 12-byte minimum and fits a 1500-byte path. The generator still
// produces its floor, and Validate - which the backend and the form both run -
// is what refuses to hand it out.
func TestGenerateObfuscationIsRefusedPastThePathMTU(t *testing.T) {
	for _, mtu := range []int{1426, MaxMTU} {
		for _, distinct := range []bool{false, true} {
			if problems := GenerateObfuscation(mtu, distinct).Validate(mtu); len(problems) == 0 {
				t.Errorf("MTU %d, distinct %v: generated a set validation accepts", mtu, distinct)
			}
		}
	}
}
