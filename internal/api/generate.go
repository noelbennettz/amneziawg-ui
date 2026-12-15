package api

import "math/rand"

// The window the amneziawg-linux-kernel-module README recommends for S1 and
// S2, which the generator uses for all four paddings, and what a generated
// padding has to leave room for: S4 rides on every transport packet, so the
// biggest one still has to fit the path the tunnel runs over - tunnel MTU +
// MessageTransportSize (32) + IPv4/UDP headers (28) + S4 <= 1500. Overshooting
// fragments every full-size packet, which is both slow and exactly the
// signature AmneziaWG is trying not to have.
const (
	MinRecommendedPadding = 15
	MaxRecommendedPadding = 150
	AssumedPathMTU        = 1500
	TransportPacketBytes  = 60

	// MaxGeneratedJc is the ceiling the generator puts on Jc. The upstream
	// recommendation is 4-12, but the junk burst is client-only and goes out
	// before the handshake, so the generated set keeps it short. The accepted
	// range stays 0-65535: an explicit value or an imported config is not
	// clamped.
	MaxGeneratedJc = 4
)

// GenerateObfuscation rolls a full AmneziaWG 3.1 parameter set that passes
// Validate at the given MTU.
//
// The shape follows what this app ships for the mode it always runs in -
// header protection on, RandomTrailers on - rather than randomising everything
// that could be randomised: the standard message types for H1-H4, because
// header protection encrypts the type field itself and custom headers add
// nothing an observer can see, and the recommended 8/80 junk packet sizes. Jc
// and the four paddings are the numbers left to chance; Jc stays in 1-4 so a
// generated server's junk burst is short, and distinctPaddings asks for four
// separate padding values, which is what both callers of this function use by
// default.
//
// MTU and HeaderProtectionKey are left alone: the caller knows the first, and
// the key has to come from a cryptographic source rather than from here.
func GenerateObfuscation(mtu int, distinctPaddings bool) *ObfuscationParams {
	s1, s2, s3, s4 := RecommendedPaddings(mtu, distinctPaddings)

	return &ObfuscationParams{
		Jc:             randomBetween(1, MaxGeneratedJc),
		Jmin:           8,
		Jmax:           80,
		S1:             s1,
		S2:             s2,
		S3:             s3,
		S4:             s4,
		H1:             1,
		H2:             2,
		H3:             3,
		H4:             4,
		RandomTrailers: true,
		DisableCookies: true,
	}
}

// RecommendedPaddings rolls S1-S4, either as one value repeated or as four
// separate values that differ from each other.
//
// Four separate values are the default this app ships: field reports say a
// server whose paddings are all different survives longer. The shape is legal
// as long as every value is at least 12 and the padded message sizes stay
// distinguishable, and it hides the gaps between the four message types -
// 148/92/64/32 as long as the paddings are equal, which an observer recovers
// from the smallest packet of each type.
//
// One value is what the AmneziaWG docs recommend while RandomTrailers is on:
// packet sizes float, and equal paddings are what stops the receiver reading
// one message type as another. That shape is still reachable - type one number
// into all four fields - and this generator keeps to the four separate values
// this app ships, because that is what an empty create request produces.
//
// Every draw fits the same three ceilings - the recommended 15-150 window,
// S1's MTU-148 limit (the tightest of the four), and the room a transport
// packet leaves under the path MTU - so any of them is legal in any of the
// four slots. Above a tunnel MTU of about 1425 the last ceiling leaves nothing
// and the window collapses onto its floor.
func RecommendedPaddings(mtu int, distinct bool) (s1, s2, s3, s4 int) {
	lo := MinRecommendedPadding
	hi := min(MaxRecommendedPadding, mtu-148, AssumedPathMTU-TransportPacketBytes-mtu)
	// A collapsed window leaves one legal value; Validate reports the MTU on
	// its own when even that does not fit a 1500-byte path.
	if hi <= lo {
		return lo, lo, lo, lo
	}

	if !distinct {
		padding := randomBetween(lo, hi)
		return padding, padding, padding, padding
	}

	// Draw in order from a shuffled window rather than rolling four times:
	// that is what makes the four values different from each other whenever
	// the window is wide enough, instead of leaving it to chance.
	pool := make([]int, 0, hi-lo+1)
	for value := lo; value <= hi; value++ {
		pool = append(pool, value)
	}
	rand.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })

	drawn := 0
	next := func(accept func(value int) bool) int {
		for range len(pool) {
			value := pool[drawn%len(pool)]
			drawn++
			if accept == nil || accept(value) {
				return value
			}
		}
		// Every value was rejected, which only happens when the window is
		// narrower than the number of sizes that have to stay apart. Hand
		// out the next one anyway: the floor is the best a cramped MTU
		// allows, and Validate is what refuses it.
		value := pool[drawn%len(pool)]
		drawn++
		return value
	}

	s1 = next(nil)
	// The pairs whose padded sizes would land on each other: an initiation
	// plus S1 is 148+S1 bytes, a response plus S2 is 92+S2, and a cookie
	// reply plus S3 is 64+S3. S1+56 = S2 is the one the docs name; the
	// other two are the same arithmetic, and keeping the four sizes apart
	// is the whole point of rolling them separately.
	s2 = next(func(value int) bool { return s1+56 != value })
	s3 = next(func(value int) bool { return s1+84 != value && s2+28 != value })
	s4 = next(nil)
	return s1, s2, s3, s4
}

// randomBetween returns a value in [lo, hi], collapsing to lo when an MTU too
// small for the range has squeezed the window shut - the MTU check reports
// that on its own, and this must not panic in the meantime.
//
// math/rand rather than crypto/rand on purpose: these are packet shapes, not
// secrets, and the one value that is a secret - the header protection key -
// is generated by the backend from a cryptographic source.
func randomBetween(lo, hi int) int {
	if hi <= lo {
		return lo
	}
	return rand.Intn(hi-lo+1) + lo //nolint:gosec
}
