package dnsproxy

// The forwarder's memory: answers it can repeat without asking upstream again,
// and the queries already being asked. A tunnel of a dozen clients asking the
// same names - every page load is a burst of them - otherwise turns into the
// same number of upstream round trips, and each of those is a fresh UDP socket,
// a fresh id and a wait.
//
// What is cached is decided by the answer itself, never by a fixed guess: the
// smallest TTL in the message bounds it, a negative answer takes its lifetime
// from the SOA the authority put there (RFC 2308), and a truncated, refused or
// failed answer is not kept at all. TTLs are counted down as the entry ages, so
// a client never receives a lifetime longer than the one the authority granted.

import (
	"container/list"
	"errors"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	// defaultCacheSize is a safety ceiling, not the main expiry mechanism:
	// entries leave through their TTL (and the stale window) and a periodic
	// sweep of the map. The high ceiling gives a busy tunnel thousands of
	// distinct names room to live out their TTLs without LRU evicting hot
	// entries, while still bounding a resolver that answers for the whole
	// internet.
	defaultCacheSize = 16384

	// defaultCacheBytes is the approximate retained-memory budget of one
	// server's cache. 16384 typical A answers retain about 12.8 MiB in
	// measurements (820 B per entry including the map and LRU node), while a
	// cache filled with large TXT/DNSSEC answers could be much bigger; the
	// byte budget keeps that worst case bounded. entryOverhead approximates
	// the map/list/struct cost of one entry beyond its wire response.
	defaultCacheBytes = 16 << 20
	entryOverhead     = 768

	// sweepInterval is how often put/lookup runs the TTL sweep over the map.
	// Expired entries past their stale window are not waiting for a lookup or
	// LRU pressure to disappear.
	sweepInterval = time.Minute

	// prefetchFraction is where in an entry's lifetime a fresh hit starts a
	// background refresh: at 90% of the TTL, so a hot name is renewed before
	// it expires without refreshing every short-lived answer immediately. The
	// client still gets the current fresh answer; the next question gets the
	// renewed one.
	prefetchFraction = 10 // refresh at TTL - TTL/10
	prefetchLeadMax  = 10 * time.Second

	// maxCacheTTL is the longest an answer is served from memory, whatever
	// the authority granted. A day-old address handed out because its TTL
	// said so is worse than one more question.
	maxCacheTTL = time.Hour

	// minServedTTL is what a record's TTL is floored at while it is being
	// counted down: zero means "do not cache this" to many clients, and the
	// entry is dropped the moment it expires anyway.
	minServedTTL = 1
)

// cacheKey identifies one question. The name is case-folded: DNS names are
// case-insensitive, and the answer is rebuilt with the exact question the
// client asked (which keeps a client's 0x20-mixed-case validation working).
// The EDNS fields are part of the key because the answer's size and its DNSSEC
// records depend on them.
type cacheKey struct {
	name    string
	qtype   dnsmessage.Type
	qclass  dnsmessage.Class
	do      bool
	udpSize uint16
}

// cacheKeyFor reports the key a query's answer would be filed under, and
// whether this is a question the cache can answer at all. Anything but a
// single-question, recursion-desired standard query - a response, an update, a
// query carrying a TSIG or a second question - is left to the upstreams.
func cacheKeyFor(query []byte) (key cacheKey, question dnsmessage.Question, id uint16, ok bool) {
	if len(query) < 12 {
		return cacheKey{}, dnsmessage.Question{}, 0, false
	}
	id = uint16(query[0])<<8 | uint16(query[1])

	var parser dnsmessage.Parser
	header, err := parser.Start(query)
	// OpCode 0 is a standard query; dnsmessage names no constant for it.
	if err != nil || header.Response || header.OpCode != 0 || !header.RecursionDesired {
		return cacheKey{}, dnsmessage.Question{}, 0, false
	}
	questions, err := parser.AllQuestions()
	if err != nil || len(questions) != 1 {
		return cacheKey{}, dnsmessage.Question{}, 0, false
	}
	if err := parser.SkipAllAnswers(); err != nil {
		return cacheKey{}, dnsmessage.Question{}, 0, false
	}
	if err := parser.SkipAllAuthorities(); err != nil {
		return cacheKey{}, dnsmessage.Question{}, 0, false
	}

	key = cacheKey{
		name:   strings.ToLower(questions[0].Name.String()),
		qtype:  questions[0].Type,
		qclass: questions[0].Class,
	}

	opts := 0
	for {
		header, err := parser.AdditionalHeader()
		if errors.Is(err, dnsmessage.ErrSectionDone) {
			break
		}
		if err != nil || header.Type != dnsmessage.TypeOPT {
			// Cookies, TSIG, a second OPT: not a plain question, and an
			// answer cached under it could be wrong for the next client.
			return cacheKey{}, dnsmessage.Question{}, 0, false
		}
		if opts++; opts > 1 {
			return cacheKey{}, dnsmessage.Question{}, 0, false
		}
		// For an OPT record the class field carries the sender's UDP
		// payload size, and the top bit of the TTL field is DO.
		key.udpSize = uint16(header.Class)
		key.do = header.TTL&(1<<15) != 0
		if err := parser.SkipAdditional(); err != nil {
			return cacheKey{}, dnsmessage.Question{}, 0, false
		}
	}

	return key, questions[0], id, true
}

// cachedAnswer is one answer and the lifetime left to it. The message is kept
// unpacked: serving it is a copy with the client's id and its TTLs counted
// down, and unpacking on every hit would cost more than the copy.
type cachedAnswer struct {
	key       cacheKey
	message   dnsmessage.Message
	stored    time.Time
	expires   time.Time
	refreshAt time.Time
	size      int64
}

// answerCache is a TTL-first set of answers with an entry-count and a
// retained-bytes safety ceiling. Entries leave through TTL expiry/sweep; the
// ceilings only decide which entry to evict when the cache gets large.
type answerCache struct {
	size     int
	maxBytes int64
	bytes    int64
	now      func() time.Time

	mu        sync.Mutex
	order     *list.List
	entries   map[cacheKey]*list.Element
	lastSweep time.Time
}

func newAnswerCache(size int) *answerCache {
	return &answerCache{
		size:     size,
		maxBytes: defaultCacheBytes,
		now:      time.Now,
		order:    list.New(),
		entries:  make(map[cacheKey]*list.Element, size),
	}
}

// lookup answers a query from memory. It reports whether the entry is fresh,
// expired-but-servable while a refresh runs (stale, only when the caller
// passed a positive stale window), or absent. refresh is true when the fresh
// entry has reached its refresh-ahead point, so the caller can renew it in the
// background while still answering from cache. Anything that cannot be rebuilt
// is treated as a miss; the caller then asks upstream, which is always the
// correct fallback.
func (c *answerCache) lookup(key cacheKey, question dnsmessage.Question, id uint16, staleWindow time.Duration) (response []byte, stale, hit, refresh bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	c.sweepLocked(now, staleWindow)
	element, ok := c.entries[key]
	if !ok {
		return nil, false, false, false
	}
	answer := element.Value.(*cachedAnswer)

	if now.Before(answer.expires) {
		c.order.MoveToFront(element)
		response, ok := serve(answer, question, id, now.Sub(answer.stored))
		if !ok {
			c.removeLocked(element)
			return nil, false, false, false
		}
		return response, false, true, !now.Before(answer.refreshAt)
	}
	if staleWindow > 0 && now.Before(answer.expires.Add(staleWindow)) {
		c.order.MoveToFront(element)
		response, ok := serve(answer, question, id, now.Sub(answer.stored))
		if !ok {
			c.removeLocked(element)
			return nil, false, false, false
		}
		return response, true, true, false
	}
	c.removeLocked(element)
	return nil, false, false, false
}

// put stores an answer if its own records say it may be stored. The response is
// the upstream's, id and all; nothing is stored when its lifetime is not clear,
// so an unusual answer only ever costs the upstream round trip it already cost.
func (c *answerCache) put(key cacheKey, response []byte, staleWindow time.Duration) {
	var message dnsmessage.Message
	if err := message.Unpack(response); err != nil {
		return
	}
	ttl, ok := answerTTL(&message)
	if !ok {
		return
	}

	now := c.now()
	entrySize := int64(len(response)) + entryOverhead
	if c.maxBytes > 0 && entrySize > c.maxBytes {
		return
	}
	lead := ttl / prefetchFraction
	if lead > prefetchLeadMax {
		lead = prefetchLeadMax
	}
	answer := &cachedAnswer{
		key: key, message: message, stored: now,
		expires: now.Add(ttl), refreshAt: now.Add(ttl - lead), size: entrySize,
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked(now, staleWindow)
	if element, hit := c.entries[key]; hit {
		c.bytes += answer.size - element.Value.(*cachedAnswer).size
		element.Value = answer
		c.order.MoveToFront(element)
	} else {
		c.entries[key] = c.order.PushFront(answer)
		c.bytes += answer.size
	}
	for len(c.entries) > c.size || (c.maxBytes > 0 && c.bytes > c.maxBytes) {
		oldest := c.order.Back()
		if oldest == nil {
			return
		}
		c.removeLocked(oldest)
	}
}

func (c *answerCache) removeLocked(element *list.Element) {
	answer := element.Value.(*cachedAnswer)
	c.order.Remove(element)
	delete(c.entries, answer.key)
	c.bytes -= answer.size
	if c.bytes < 0 {
		c.bytes = 0
	}
}

// sweepLocked drops entries whose TTL and stale window have both passed. It
// runs at most once per sweepInterval, triggered from put/lookup, so an idle
// cache costs no goroutine and a busy one pays one map scan a minute.
func (c *answerCache) sweepLocked(now time.Time, staleWindow time.Duration) {
	if !c.lastSweep.IsZero() && now.Sub(c.lastSweep) < sweepInterval {
		return
	}
	c.lastSweep = now
	for _, element := range c.entries {
		answer := element.Value.(*cachedAnswer)
		if !now.Before(answer.expires.Add(staleWindow)) {
			c.removeLocked(element)
		}
	}
}

// answerTTL is how long an answer may be kept, taken from the records it
// carries. A positive answer is bounded by its smallest TTL; a negative one -
// no records of the asked type - by the SOA's minimum (RFC 2308 section 5),
// which is the one field that says how long "this name has nothing" holds.
func answerTTL(message *dnsmessage.Message) (time.Duration, bool) {
	if message.Header.Truncated {
		return 0, false
	}
	switch message.Header.RCode {
	case dnsmessage.RCodeSuccess, dnsmessage.RCodeNameError:
	default:
		return 0, false
	}

	shortest := uint32(0)
	found := false
	consider := func(ttl uint32) {
		if !found || ttl < shortest {
			shortest, found = ttl, true
		}
	}

	for _, record := range message.Answers {
		if _, opt := record.Body.(*dnsmessage.OPTResource); opt {
			continue
		}
		consider(record.Header.TTL)
	}
	for _, record := range message.Authorities {
		if soa, ok := record.Body.(*dnsmessage.SOAResource); ok {
			consider(min(record.Header.TTL, soa.MinTTL))
			continue
		}
		if _, opt := record.Body.(*dnsmessage.OPTResource); opt {
			continue
		}
		consider(record.Header.TTL)
	}

	if !found || shortest == 0 {
		return 0, false
	}
	ttl := time.Duration(shortest) * time.Second

	return min(ttl, maxCacheTTL), true
}

// serve rebuilds a stored answer for one client: its own id, its own question -
// a client that mixed the case of the name expects it back the way it sent it -
// and every TTL counted down by the time the entry has been waiting.
func serve(answer *cachedAnswer, question dnsmessage.Question, id uint16, age time.Duration) ([]byte, bool) {
	message := answer.message
	message.Header.ID = id
	message.Questions = []dnsmessage.Question{question}
	message.Answers = aged(message.Answers, age)
	message.Authorities = aged(message.Authorities, age)
	message.Additionals = aged(message.Additionals, age)

	response, err := message.Pack()
	if err != nil {
		return nil, false
	}

	return response, true
}

// aged copies a section with its TTLs reduced by age. The records' bodies are
// shared with the stored message, which is safe because nothing here writes to
// them; the OPT pseudo-record is left alone, because its TTL field carries the
// extended rcode and the DO bit rather than a lifetime.
func aged(records []dnsmessage.Resource, age time.Duration) []dnsmessage.Resource {
	if len(records) == 0 {
		return nil
	}
	seconds := uint32(age / time.Second)
	out := make([]dnsmessage.Resource, len(records))
	copy(out, records)
	for i := range out {
		if _, opt := out[i].Body.(*dnsmessage.OPTResource); opt {
			continue
		}
		if out[i].Header.TTL > seconds {
			out[i].Header.TTL -= seconds
			continue
		}
		out[i].Header.TTL = minServedTTL
	}

	return out
}
